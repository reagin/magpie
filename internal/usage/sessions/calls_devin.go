package sessions

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	providerdevin "github.com/yetone/magpie/internal/provider/devin"
	"github.com/yetone/magpie/internal/usage/sessions/devin"
	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Devin CLI's calls (aohan0905 on X: Usage counted none of them). Devin's
// CLI (3000.11.234, tried in a sandbox HOME with a real account) keeps its
// sessions beside its sign-in, in <data>/devin/cli, where <data> is
// $XDG_DATA_HOME or ~/.local/share (%APPDATA% on Windows, as its
// credentials.toml), or $DEVIN_SESSIONS_DIR when set:
//
//   - sessions.db, SQLite: a sessions row each (id, working_directory, …,
//     last_activity_at in unix seconds), and message_nodes, the chat's
//     messages as a tree, each a chat_message JSON;
//   - with DEVIN_SESSION_STORE=files, sessions/<id>/log.jsonl and meta.json
//     instead, a {"kind":"node","node":{…,"message":{…}}} line a message.
//     On its first run that store copies sessions.db's sessions in and
//     leaves the database where it was, so a session can be in both.
//
// An assistant message carries its call in metadata: request_id,
// generation_model (the variant id, swe-2-high, effort and all), created_at,
// and metrics with input_tokens (less what was read from the cache),
// output_tokens, cache_read_tokens, cache_creation_tokens, ttft_ms and
// total_time_ms. Devin writes each reply as two nodes with one request_id,
// so a call is counted once by it, across both stores too (Msg). Devin
// talks to its own backend, never through magpie's gateway, so there is no
// gateway record to pair a call with.

// devinCallFiles are Devin's sessions as call sources: a folder store's
// log.jsonl, or a database's session as db#id. A session in both stores is
// listed once, from the one written to last.
func devinCallFiles() []store.File {
	if !store.Reads("devin") {
		return nil
	}
	var out []store.File
	at := map[string]int{} // a session's id → its file in out
	put := func(id string, f store.File) {
		if i, ok := at[id]; ok {
			if f.Mod > out[i].Mod {
				out[i] = f
			}
			return
		}
		at[id] = len(out)
		out = append(out, f)
	}
	for _, dir := range devin.CLIDirs() {
		ents, _ := os.ReadDir(filepath.Join(dir, "sessions"))
		for _, e := range ents {
			if !e.IsDir() {
				continue
			}
			p := filepath.Join(dir, "sessions", e.Name(), "log.jsonl")
			fi, err := os.Stat(p)
			if err != nil || fi.IsDir() {
				continue
			}
			put(e.Name(), store.File{Agent: "devin", Key: "devin:" + e.Name(), Path: p, Main: true, Size: fi.Size(), Mod: store.ModOf(fi.ModTime())})
		}
		for _, f := range devin.DBFiles(filepath.Join(dir, "sessions.db")) {
			put(strings.TrimPrefix(f.Key, "devin:"), f)
		}
	}
	return out
}

// readDevinCalls reads a session's calls whole, from its log.jsonl or its
// rows of sessions.db.
func readDevinCalls(f store.File) (*store.CallFile, bool) {
	st := &store.CallFile{Agent: "devin", Path: f.Path, Session: strings.TrimPrefix(f.Key, "devin:")}
	var cwd string
	var msgs [][]byte
	if i := strings.LastIndex(f.Path, "#"); i >= 0 && !strings.HasSuffix(f.Path, ".jsonl") {
		path, sid := f.Path[:i], f.Path[i+1:]
		if st.Session == "" {
			st.Session = sid
		}
		ok := opencode.WithCallDB(path, func(db *sql.DB) {
			_ = db.QueryRow(`SELECT COALESCE(working_directory, '') FROM sessions WHERE id = ?`, sid).Scan(&cwd)
			rows, err := db.Query(`SELECT chat_message FROM message_nodes
				WHERE session_id = ? AND json_extract(chat_message, '$.role') = 'assistant' ORDER BY row_id`, sid)
			if err != nil {
				return
			}
			defer rows.Close()
			for rows.Next() {
				var b []byte
				if rows.Scan(&b) == nil {
					msgs = append(msgs, b)
				}
			}
		})
		if !ok {
			return st, false
		}
	} else {
		var ok bool
		if msgs, ok = devinLogMessages(f.Path, devin.Request); !ok {
			return st, false
		}
		var meta struct {
			Cwd string `json:"working_directory"`
		}
		if b, err := os.ReadFile(filepath.Join(filepath.Dir(f.Path), "meta.json")); err == nil && json.Unmarshal(b, &meta) == nil {
			cwd = meta.Cwd
		}
		if st.Session == "" {
			st.Session = filepath.Base(filepath.Dir(f.Path))
		}
	}
	seen := map[string]bool{}
	for _, b := range msgs {
		var m devin.Message
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		c, ok := devinCall(st, m)
		if !ok || seen[c.Msg] {
			continue
		}
		seen[c.Msg] = true
		c.Cwd = st.Str(cwd)
		st.Calls = append(st.Calls, c)
	}
	sort.SliceStable(st.Calls, func(i, j int) bool { return st.Calls[i].Time.Before(st.Calls[j].Time) })
	return st, true
}

// devinLogMessages are the messages of a folder store's log.jsonl nodes:
// of the lines that hold need, or every line for none.
func devinLogMessages(path string, need []byte) ([][]byte, bool) {
	r, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer r.Close()
	var out [][]byte
	br := bufio.NewReaderSize(r, store.ScanBuffer(r, 0))
	for {
		b, err := br.ReadBytes('\n')
		if err != nil && (!errors.Is(err, io.EOF) || len(bytes.TrimSpace(b)) == 0) {
			break
		}
		b = bytes.TrimSpace(b)
		if len(b) > 0 && len(b) <= store.MaxLine && (need == nil || bytes.Contains(b, need)) {
			var line struct {
				Kind string `json:"kind"`
				Node struct {
					Message json.RawMessage `json:"message"`
				} `json:"node"`
			}
			if json.Unmarshal(b, &line) == nil && line.Kind == "node" && len(line.Node.Message) > 0 {
				out = append(out, line.Node.Message)
			}
		}
		if err != nil {
			break
		}
	}
	return out, true
}

// devinCall is an assistant message as a call; one with no metrics (a
// message Devin made itself) is none.
func devinCall(st *store.CallFile, m devin.Message) (store.Call, bool) {
	md := m.Metadata
	if m.Role != "assistant" || md.RequestID == "" || md.Metrics == nil || md.Metrics.Input == nil || md.Metrics.Output == nil {
		return store.Call{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, md.CreatedAt)
	if err != nil {
		return store.Call{}, false
	}
	model, effort := providerdevin.ModelEffort(md.Model)
	c := store.Call{Agent: "devin", Time: t, Session: st.Session, Model: st.Str(model), Effort: st.Str(effort),
		Tokens: store.Tokens{Input: *md.Metrics.Input, Output: *md.Metrics.Output}}
	if p := md.Metrics.CacheRead; p != nil {
		c.CacheRead = *p
	}
	if p := md.Metrics.CacheWrite; p != nil {
		c.CacheWrite = *p
	}
	if c.Tokens.Zero() {
		return store.Call{}, false
	}
	if p := md.Metrics.TTFT; p != nil {
		c.TTFT = *p
	}
	if p := md.Metrics.Total; p != nil {
		c.Millis = *p
	}
	c.Msg = "devin:" + md.RequestID
	return c, true
}
