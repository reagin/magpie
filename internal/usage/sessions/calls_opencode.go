package sessions

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	opencodestore "github.com/yetone/magpie/internal/usage/sessions/store"
)

// OpenCode's own calls (#680): each assistant message is one, with its
// tokens, model and provider, read as the Sessions page reads OpenCode
// (opencode.go): its database — OpenCode 2's session_v2/session_message or
// the older session/message — else the JSON files under storage/. A
// session is a call source of its own, its size the count of its messages
// and its time the latest change to one, so only a session that changed is
// read again, and what it holds is kept in the call cache as a file's is.
//
// A reply through magpie's gateway (provider "magpie", or "dial" as magpie
// was once called) the gateway has logged already: it is left out, not
// matched afterwards.

// openCodeCallFiles are OpenCode's sessions as call sources.
func openCodeCallFiles() []store.File {
	if !Reads("opencode") {
		return nil
	}
	path := opencode.DB()
	if !opencodestore.FileExists(path) {
		return openCodeJSONFiles(filepath.Join(opencode.Dir(), "storage"))
	}
	stamp := opencode.Stamp(path)
	opencode.CallList.Lock()
	defer opencode.CallList.Unlock()
	if stamp != "" && stamp == opencode.CallList.Stamp {
		return append([]store.File(nil), opencode.CallList.Files...)
	}
	var out []store.File
	// the size is the sum of the messages' times as well as their count, so
	// an older message written again tells too, not only the latest
	opencode.WithCallDB(path, func(db *sql.DB) {
		out = openCodeDBFilesIn("opencode", path, db, "COUNT(m.id) + COALESCE(SUM(m.time_updated), 0)")
	})
	for i := range out {
		out[i].W().Oc = nil // the handle is not kept; a read opens it again
	}
	opencode.CallList.Stamp, opencode.CallList.Files = stamp, out
	return append([]store.File(nil), out...)
}

// readOpenCodeCalls reads a session's calls whole: a message's tokens are
// written in place as its reply goes on, so there is no reading on.
func readOpenCodeCalls(f store.File) (*callFile, bool) {
	st := &callFile{Agent: f.Agent, Path: f.Path, Session: strings.TrimPrefix(f.Key, f.Agent+":")}
	var info store.OcInfo
	var msgs [][]byte
	if strings.HasSuffix(f.Path, ".json") && opencodestore.FileExists(f.Path) {
		// storage/session/<project>/<id>.json
		src := opencode.Files{Root: filepath.Dir(filepath.Dir(filepath.Dir(f.Path)))}
		sid := strings.TrimSuffix(filepath.Base(f.Path), ".json")
		info, _ = src.Info(sid)
		msgs = src.Messages(sid)
	} else {
		i := strings.LastIndex(f.Path, "#")
		if i < 0 {
			return st, false
		}
		path, sid := f.Path[:i], f.Path[i+1:]
		if !opencode.WithCallDB(path, func(db *sql.DB) {
			var src store.OcStore = opencode.DBStore{DB: db}
			if opencode.HasTable(db, "session_v2") {
				var n int
				if db.QueryRow(`SELECT COUNT(*) FROM session_v2 WHERE id = ?`, sid).Scan(&n) == nil && n > 0 {
					src = ocV2DB{db}
				}
			}
			info, _ = src.Info(sid)
			msgs = src.Messages(sid)
		}) {
			return st, false
		}
	}
	if st.Session == "" {
		st.Session = info.ID
	}
	for _, b := range msgs {
		var m opencode.Message
		if json.Unmarshal(b, &m) != nil || m.Role != "assistant" || opencode.GatewayProvider(m.ProviderID) {
			continue
		}
		if c, ok := ocCall(st, m, info.Directory); ok {
			st.Calls = append(st.Calls, c)
		}
	}
	sort.SliceStable(st.Calls, func(i, j int) bool {
		if !st.Calls[i].Time.Equal(st.Calls[j].Time) {
			return st.Calls[i].Time.Before(st.Calls[j].Time)
		}
		return st.Calls[i].Msg < st.Calls[j].Msg
	})
	return st, true
}

// ocCall is an assistant message as a call: its tokens as Codex's are told,
// the output with the reasoning in it; one that ended in an error with no
// tokens is a failed call, unless it was only stopped.
func ocCall(st *callFile, m opencode.Message, dir string) (store.Call, bool) {
	created, done := opencodestore.UnixMilli(m.Time.Created), opencodestore.UnixMilli(m.Time.Completed)
	at := done
	if at.IsZero() {
		at = created
	}
	if at.IsZero() {
		return store.Call{}, false
	}
	c := store.Call{Time: at, Agent: "opencode", Session: st.Session, Model: st.str(m.ModelID), Upstream: st.str(m.ProviderID),
		Cwd: st.str(dir), File: st.Path, Msg: m.ID}
	if m.Path != nil && m.Path.Cwd != "" {
		c.Cwd = st.str(m.Path.Cwd)
	}
	// the effort picked for the prompt in OpenCode's model menu, which each
	// of its replies carries; "default" is none picked (#680)
	if m.Variant != "" && m.Variant != "default" {
		c.Effort = st.str(m.Variant)
	}
	if !done.IsZero() && !created.IsZero() && done.After(created) {
		c.Millis = done.Sub(created).Milliseconds()
	}
	if t := m.Tokens; t != nil {
		c.Tokens = store.Tokens{Input: t.Input, Output: t.Output + t.Reasoning, CacheRead: t.Cache.Read, CacheWrite: t.Cache.Write}
		if st.Agent == "zcode" {
			// the AI SDK's counts, as the session's summary reads them
			// (ocFile): input with the cache in it, output with the
			// reasoning. Taken as they were, the cache was counted twice,
			// and the Requests page's hit rate read half of what it was
			// (#1947, XcodeFish: 50.8% for 96.9%)
			c.Tokens.Input, c.Tokens.Output = max(0, t.Input-t.Cache.Read-t.Cache.Write), t.Output
		}
		c.Reasoning = t.Reasoning
	}
	if !c.Tokens.Zero() {
		return c, c.Model != ""
	}
	kind, text := opencode.ErrorOf(m.Error)
	if kind == "" || kind == "MessageAbortedError" || kind == "aborted" {
		return store.Call{}, false
	}
	c.Error, c.ErrorText = st.str(kind), firstChars(text, 400)
	return c, true
}
