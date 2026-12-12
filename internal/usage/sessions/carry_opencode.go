package sessions

// Carrying a conversation over from and to OpenCode (@Crayon_CN on X).
//
// Read: OpenCode 2's session_message rows in their order, or OpenCode 1's
// messages and parts (the database's or the storage folder's). A prompt's
// words and its pasted images (a file whose mime is an image, kept inline
// as base64), an answer's text, and a tool part's call with its state: the
// output its content says, or the error. The shell tool (shell in
// OpenCode 2, bash in 1) is carried as a shell command, its workdir with
// it; a `!` command the user ran (a "shell" row) too. A completed
// compaction stands for what came before it: its summary, as OpenCode
// replays it. Reasoning, synthetic and system rows (OpenCode's own words)
// and a skill's text stay behind.
//
// Written: OpenCode keeps its sessions in its database, written by OpenCode
// alone, so the conversation is handed to OpenCode's own importer,
// `opencode session import --standalone --directory <cwd> <file>`
// (OpenCode 2, packages/cli/src/commands/handlers/session/import.ts), in
// the form its export makes (packages/schema/src/session-transfer.ts): the
// session, then each message in order. The ids are new ones minted as
// OpenCode mints them (packages/schema/src/identifier.ts), as the importer
// turns away an id it has. A shell command is its shell tool's call and
// result; any other call is the words the agent said. No tokens or cost are
// written, so nothing counts as spent, and no model is set on the session,
// so OpenCode picks its own when it goes on.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// ---- reading OpenCode

// openCodeCarryItems reads an OpenCode session from the store the listing
// chose, as openCodeTranscript does.
func openCodeCarryItems(s store.Session) ([]store.CarryItem, error) {
	store.ChangeMu.RLock()
	defer store.ChangeMu.RUnlock()
	store.Mu.Lock()
	release := store.UseDBs()
	files := openCodeFiles()
	store.Mu.Unlock()
	defer func() {
		store.Mu.Lock()
		release()
		store.Mu.Unlock()
	}()
	for _, f := range files {
		if f.M().SID != s.ID {
			continue
		}
		if v, ok := f.M().Oc.(ocV2DB); ok {
			return ocV2CarryItems(v.db, s.ID)
		}
		return ocV1CarryItems(f.M().Oc, s.ID), nil
	}
	return nil, store.ErrNoTranscript
}

// ocCarryCall is a tool part as a call and, once it ran, its result.
func ocCarryCall(p opencode.CarryTool, n int, at time.Time) []store.CarryItem {
	name, id := p.Name, p.ID
	if name == "" {
		name = p.Tool
	}
	if id == "" {
		id = p.CallID
	}
	if id == "" {
		id = fmt.Sprintf("oc-call-%d", n)
	}
	call := store.CarryItem{Kind: "call", Name: name, ID: id, Input: store.Pretty(p.State.Input), Time: at}
	if name == "shell" || name == "bash" {
		var in struct {
			Command string `json:"command"`
			Workdir string `json:"workdir"`
		}
		if json.Unmarshal(p.State.Input, &in) == nil {
			call.Shell, call.Workdir = in.Command, in.Workdir
		}
	}
	out := []store.CarryItem{call}
	switch p.State.Status {
	case "completed":
		out = append(out, store.CarryItem{Kind: "result", ID: id, Text: opencode.ToolOutput(p), Time: at})
	case "error":
		text := opencode.ErrorText(p.State.Error)
		if o := opencode.ToolOutput(p); o != "" {
			text = strings.TrimSpace(o + "\n" + text)
		}
		out = append(out, store.CarryItem{Kind: "result", ID: id, Text: text, IsError: true, Time: at})
	}
	return out
}

// ocV2CarryItems reads an OpenCode 2 session's rows in order.
func ocV2CarryItems(db *sql.DB, sid string) ([]store.CarryItem, error) {
	rows, err := db.Query(`SELECT type, data FROM session_message WHERE session_id = ? ORDER BY seq`, sid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []store.CarryItem
	n := 0
	for rows.Next() {
		var typ string
		var raw []byte
		if err := rows.Scan(&typ, &raw); err != nil {
			return nil, err
		}
		var m struct {
			Text  string `json:"text"`
			Files []struct {
				Data string `json:"data"`
				Mime string `json:"mime"`
			} `json:"files"`
			Content []json.RawMessage `json:"content"`
			Command string            `json:"command"`
			Output  struct {
				Output string `json:"output"`
			} `json:"output"`
			Status  string `json:"status"`
			Summary string `json:"summary"`
			Time    struct {
				Created int64 `json:"created"`
			} `json:"time"`
		}
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		at := store.UnixMilli(m.Time.Created)
		switch typ {
		case "user":
			it := store.CarryItem{Kind: "user", Text: m.Text, Time: at}
			for _, f := range m.Files {
				if strings.HasPrefix(f.Mime, "image/") && f.Data != "" {
					it.Images = append(it.Images, "data:"+f.Mime+";base64,"+f.Data)
				}
			}
			if strings.TrimSpace(it.Text) != "" || len(it.Images) > 0 {
				items = append(items, it)
			}
		case "assistant":
			for _, c := range m.Content {
				var p opencode.CarryTool
				if json.Unmarshal(c, &p) != nil {
					continue
				}
				switch p.Type {
				case "text":
					if strings.TrimSpace(p.Text) != "" {
						items = append(items, store.CarryItem{Kind: "assistant", Text: p.Text, Time: at})
					}
				case "tool":
					n++
					items = append(items, ocCarryCall(p, n, at)...)
				}
				// reasoning stays behind: see the top
			}
		case "shell": // a command the user ran with !
			if m.Command == "" {
				continue
			}
			n++
			id := fmt.Sprintf("oc-shell-%d", n)
			items = append(items, store.CarryItem{Kind: "call", Name: "shell", ID: id, Input: m.Command, Shell: m.Command, Time: at},
				store.CarryItem{Kind: "result", ID: id, Text: m.Output.Output, Time: at})
		case "compaction":
			if m.Status == "completed" && strings.TrimSpace(m.Summary) != "" {
				items = []store.CarryItem{{Kind: "user", Text: m.Summary, Time: at}}
			}
		}
	}
	return items, rows.Err()
}

// ocV1CarryItems reads an OpenCode 1 session's messages, each with its
// parts. A summary message is a compaction's, and stands for what came
// before it.
func ocV1CarryItems(oc store.OcStore, sid string) []store.CarryItem {
	type msg struct {
		ID      string `json:"id"`
		Role    string `json:"role"`
		Summary bool   `json:"summary"`
		Time    struct {
			Created int64 `json:"created"`
		} `json:"time"`
	}
	var messages []msg
	for _, b := range oc.Messages(sid) {
		var m msg
		if json.Unmarshal(b, &m) == nil && m.ID != "" {
			messages = append(messages, m)
		}
	}
	sort.SliceStable(messages, func(i, j int) bool {
		if messages[i].Time.Created != messages[j].Time.Created {
			return messages[i].Time.Created < messages[j].Time.Created
		}
		return messages[i].ID < messages[j].ID
	})
	var items []store.CarryItem
	n := 0
	for _, m := range messages {
		at := store.UnixMilli(m.Time.Created)
		user := store.CarryItem{Kind: "user", Time: at}
		var words []string
		var said []store.CarryItem
		for _, b := range oc.Parts(m.ID) {
			var p opencode.CarryTool
			if json.Unmarshal(b, &p) != nil || p.Synthetic || p.Ignored {
				continue
			}
			switch p.Type {
			case "text":
				if strings.TrimSpace(p.Text) == "" {
					continue
				}
				if m.Role == "user" || m.Summary {
					words = append(words, p.Text)
				} else {
					said = append(said, store.CarryItem{Kind: "assistant", Text: p.Text, Time: at})
				}
			case "file":
				if m.Role == "user" && strings.HasPrefix(p.Mime, "image/") && strings.HasPrefix(p.URL, "data:") {
					user.Images = append(user.Images, p.URL)
				}
			case "tool":
				n++
				said = append(said, ocCarryCall(p, n, at)...)
			}
		}
		user.Text = strings.Join(words, "\n\n")
		switch {
		case m.Summary:
			if user.Text != "" {
				items = []store.CarryItem{user}
			}
		case m.Role == "user":
			if user.Text != "" || len(user.Images) > 0 {
				items = append(items, user)
			}
		default:
			items = append(items, said...)
		}
	}
	return items
}

// ---- writing OpenCode

// importOpenCode hands a session export to OpenCode's own importer, in
// the folder cwd, and says the id of the session it made. A var so tests
// can say.
var importOpenCode = func(cwd, file string) (string, error) {
	bin := proc.FindTool("opencode")
	if bin == "" {
		return "", errors.New("OpenCode isn't installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := proc.CommandContext(ctx, bin, "session", "import", "--standalone", "--directory", cwd, file)
	if store.DirOK(cwd) {
		cmd.Dir = cwd
	}
	out, err := cmd.CombinedOutput()
	if m := opencode.Imported.FindSubmatch(out); m != nil {
		return string(m[1]), nil
	}
	said := strings.TrimSpace(opencode.AnsiCodes.ReplaceAllString(string(out), ""))
	if len(said) > 400 {
		said = said[len(said)-400:]
	}
	if err != nil {
		return "", fmt.Errorf("OpenCode couldn't import the session: %v: %s", err, said)
	}
	return "", fmt.Errorf("OpenCode couldn't import the session: %s", said)
}

// writeOpenCodeCarry makes items a new OpenCode session of the folder cwd,
// through OpenCode's importer.
func writeOpenCodeCarry(from, cwd, title string, items []store.CarryItem, now time.Time) (store.CarryResult, error) {
	export, id := openCodeExport(from, cwd, title, items, now)
	f, err := os.CreateTemp("", "magpie-carry-*.json")
	if err != nil {
		return store.CarryResult{}, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(export)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return store.CarryResult{}, err
	}
	got, err := importOpenCode(cwd, f.Name())
	if err != nil {
		return store.CarryResult{}, err
	}
	if got != id {
		return store.CarryResult{}, fmt.Errorf("OpenCode made session %s, not %s", got, id)
	}
	return store.CarryResult{Agent: "opencode", ID: id, Path: opencode.DB() + "#" + id}, nil
}

// openCodeExport is items as an OpenCode 2 session export, and its id.
func openCodeExport(from, cwd, title string, items []store.CarryItem, now time.Time) ([]byte, string) {
	var ids opencode.IDs
	stamp := func(at time.Time) time.Time {
		if at.IsZero() {
			return now
		}
		return at
	}
	first, last := now, now
	if len(items) > 0 {
		first = stamp(items[0].Time)
		last = stamp(items[len(items)-1].Time)
	}
	if last.Before(first) {
		last = first
	}
	sid := ids.Next("ses", first, true)
	if strings.TrimSpace(title) == "" {
		title = "Carried over"
	}
	// ms is each message's time, never before the one before it, so the
	// ids it makes sort in order
	var prev int64
	msAt := func(at time.Time) int64 {
		t := max(stamp(at).UnixMilli(), prev)
		prev = t
		return t
	}
	model := store.Obj("id", "carried", "providerID", from)
	answer := func(t int64, content []any, finish string) store.Ordered {
		return store.Obj("id", ids.Next("msg", time.UnixMilli(t), false), "time", store.Obj("created", t, "completed", t),
			"type", "assistant", "agent", "build", "model", model, "content", content, "finish", finish)
	}
	messages := []any{}
	for _, it := range items {
		t := msAt(it.Time)
		switch it.Kind {
		case "user":
			m := store.Obj("id", ids.Next("msg", time.UnixMilli(t), false), "time", store.Obj("created", t), "type", "user", "text", it.Text)
			var files []any
			for i, img := range it.Images {
				mt, data, ok := store.SplitDataURL(img)
				if !ok {
					continue
				}
				if r := len(data) % 4; r != 0 {
					data += strings.Repeat("=", 4-r)
				}
				name := fmt.Sprintf("image-%d.%s", i+1, strings.TrimPrefix(strings.SplitN(mt, "+", 2)[0], "image/"))
				files = append(files, store.Obj("data", data, "mime", mt, "source", store.Obj("type", "inline"), "name", name))
			}
			if len(files) > 0 {
				m = append(m, store.Obj("files", files)...)
			}
			messages = append(messages, m)
		case "assistant":
			messages = append(messages, answer(t, []any{store.Obj("type", "text", "text", it.Text)}, "stop"))
		case "call":
			if it.Shell == "" {
				messages = append(messages, answer(t, []any{store.Obj("type", "text", "text", it.Note())}, "stop"))
				continue
			}
			workdir := it.Workdir
			if workdir == "" {
				workdir = cwd
			}
			input := store.Obj("command", it.Shell, "workdir", workdir)
			out := it.Result
			if !it.Done {
				out = "[no output was recorded]"
			}
			state := store.Obj("status", "completed", "input", input, "content", []any{store.Obj("type", "text", "text", out)})
			if it.IsError {
				state = store.Obj("status", "error", "input", input, "error", store.Obj("type", "tool.execution", "message", out))
			}
			tool := store.Obj("type", "tool", "id", "call_"+store.RandHex(12), "name", "shell", "state", state, "time", store.Obj("created", t, "completed", t))
			messages = append(messages, answer(t, []any{tool}, "tool-calls"))
		}
	}
	created, updated := first.UnixMilli(), max(prev, first.UnixMilli())
	info := store.Obj("id", sid, "projectID", "global", "cost", 0,
		"tokens", store.Obj("input", 0, "output", 0, "reasoning", 0, "cache", store.Obj("read", 0, "write", 0)),
		"time", store.Obj("created", created, "updated", updated), "title", title, "location", store.Obj("directory", cwd))
	b, _ := store.MarshalPlain(store.Obj("info", info, "messages", messages))
	return b, sid
}
