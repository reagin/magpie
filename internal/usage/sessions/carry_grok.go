package sessions

// Carrying a conversation over from and to Grok Build (@Crayon_CN on X).
//
// Read: chat_history.jsonl beside the session's updates, what Grok Build
// sends its model again when the session goes on. The user's words are
// what its <user_query> holds (the rest of such a line is Grok Build's own:
// the folder, its rules, the paths it saved pasted images under), with the
// images; a line with no prompt_index is its own context, as is a system or
// reasoning line. An answer's text, each tool call with its arguments and
// its tool_result. run_terminal_command is carried as a shell command. A
// tool's result says no error, so none is carried as one.
//
// Written: a new session folder, as Grok Build makes one
// (<grok dir>/sessions/<cwd, every byte but A-Z a-z 0-9 - . _ ~
// %-escaped>/<uuid v7>/), with the three files it and magpie need:
// summary.json (its id, cwd, title and current_model_id, without which
// `grok --resume` says the session doesn't exist), chat_history.jsonl,
// which it resumes from, and updates.jsonl, which its history view, and
// magpie's listing, read. No Grok system prompt or <user_info> is written:
// Grok Build puts its own in on resume. No turn_completed update is
// written, so nothing counts as spent. A shell command is its
// run_terminal_command call and result; any other call is the words the
// agent said. The model is the one Grok Build last went on with (the
// newest summary.json's current_model_id), else its config.toml's [models]
// default, else "default", which Grok Build takes as its own default.

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yetone/magpie/internal/usage/sessions/grok"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// ---- reading Grok Build

// grokCarryItems reads the chat history beside a Grok Build session's
// updates.jsonl.
func grokCarryItems(path string) ([]store.CarryItem, error) {
	var items []store.CarryItem
	err := store.EachLine(filepath.Join(filepath.Dir(path), "chat_history.jsonl"), func(b []byte) {
		var l grok.ChatLine
		if json.Unmarshal(b, &l) != nil || l.SyntheticReason != "" {
			return
		}
		switch l.Type {
		case "user":
			if it, ok := grokUserItem(l); ok {
				items = append(items, it)
			}
		case "assistant":
			if text := grok.Text(l.Content); strings.TrimSpace(text) != "" {
				items = append(items, store.CarryItem{Kind: "assistant", Text: text})
			}
			for _, c := range l.ToolCalls {
				it := store.CarryItem{Kind: "call", Name: c.Name, ID: c.ID, Input: store.Pretty(json.RawMessage(c.Arguments))}
				if c.Name == "run_terminal_command" {
					var a struct {
						Command string `json:"command"`
					}
					if json.Unmarshal([]byte(c.Arguments), &a) == nil {
						it.Shell = a.Command
					}
				}
				items = append(items, it)
			}
		case "tool_result":
			items = append(items, store.CarryItem{Kind: "result", ID: l.ToolCallID, Text: grok.Text(l.Content)})
		}
		// system and reasoning stay behind: see the top
	})
	return items, err
}

// grokUserItem is a user line's prompt: what its <user_query> holds, and
// its images.
func grokUserItem(l grok.ChatLine) (store.CarryItem, bool) {
	if l.PromptIndex == nil {
		return store.CarryItem{}, false
	}
	it := store.CarryItem{Kind: "user"}
	var parts []grok.ChatPart
	if json.Unmarshal(l.Content, &parts) != nil {
		var s string
		if json.Unmarshal(l.Content, &s) != nil {
			return store.CarryItem{}, false
		}
		parts = []grok.ChatPart{{Type: "text", Text: s}}
	}
	var words []string
	for _, p := range parts {
		switch p.Type {
		case "text":
			if q, ok := grok.Query(p.Text); ok {
				words = append(words, q)
			}
		case "image":
			if strings.HasPrefix(p.URL, "data:") {
				it.Images = append(it.Images, p.URL)
			}
		}
	}
	it.Text = strings.Join(words, "\n\n")
	return it, strings.TrimSpace(it.Text) != "" || len(it.Images) > 0
}

// ---- writing Grok Build

// writeGrokCarry writes items as a new Grok Build session of the folder
// cwd under dir.
func writeGrokCarry(dir, cwd, title string, items []store.CarryItem, now time.Time) (store.CarryResult, error) {
	u, err := uuid.NewV7()
	if err != nil {
		return store.CarryResult{}, err
	}
	id := u.String()
	folder := filepath.Join(dir, "sessions", grok.Folder(cwd), id)
	if strings.TrimSpace(title) == "" {
		title = "Carried over"
	}
	var chat, updates [][]byte
	event := 0
	update := func(at time.Time, upd store.Ordered) {
		if at.IsZero() {
			at = now
		}
		event++
		updates = append(updates, store.JSONLine(store.Obj("timestamp", at.Unix(), "method", "session/update", "params", store.Obj(
			"sessionId", id, "update", upd, "_meta", store.Obj("eventId", fmt.Sprintf("%s-%d", id, event), "agentTimestampMs", at.UnixMilli())))))
	}
	say := func(at time.Time, text string) {
		chat = append(chat, store.JSONLine(store.Obj("type", "assistant", "content", text)))
		update(at, store.Obj("sessionUpdate", "agent_message_chunk", "content", store.Obj("type", "text", "text", text)))
	}
	prompt := 0
	first := now
	for i, it := range items {
		if i == 0 && !it.Time.IsZero() {
			first = it.Time
		}
		switch it.Kind {
		case "user":
			content := []any{store.Obj("type", "text", "text", "<user_query>\n"+it.Text+"\n</user_query>")}
			update(it.Time, store.Obj("sessionUpdate", "user_message_chunk", "content", store.Obj("type", "text", "text", it.Text), "_meta", store.Obj("promptIndex", prompt)))
			for _, img := range it.Images {
				mt, data, ok := store.SplitDataURL(img)
				if !ok {
					continue
				}
				content = append(content, store.Obj("type", "image", "url", img))
				update(it.Time, store.Obj("sessionUpdate", "user_message_chunk", "content", store.Obj("type", "image", "data", data, "mimeType", mt), "_meta", store.Obj("promptIndex", prompt)))
			}
			chat = append(chat, store.JSONLine(store.Obj("type", "user", "content", content, "prompt_index", prompt)))
			prompt++
		case "assistant":
			say(it.Time, it.Text)
		case "call":
			if it.Shell == "" {
				say(it.Time, it.Note())
				continue
			}
			command := it.Shell
			if it.Workdir != "" && it.Workdir != cwd {
				command = "cd " + shellQuote(it.Workdir) + " && " + command
			}
			callID := "call_" + store.RandHex(12)
			args := store.Obj("command", command, "description", grok.Description(command))
			chat = append(chat, store.JSONLine(store.Obj("type", "assistant", "content", "", "tool_calls", []any{
				store.Obj("id", callID, "name", "run_terminal_command", "arguments", string(store.JSONLine(args)))})))
			update(it.Time, store.Obj("sessionUpdate", "tool_call", "toolCallId", callID, "title", "run_terminal_command", "rawInput", args,
				"_meta", store.Obj("x.ai/tool", store.Obj("version", 1, "name", "run_terminal_command", "kind", "execute", "namespace", "grok_build", "label", "Run Command", "read_only", false))))
			out := it.Result
			if !it.Done {
				out = "[no output was recorded]"
			}
			chat = append(chat, store.JSONLine(store.Obj("type", "tool_result", "tool_call_id", callID, "content", out)))
			status := "completed"
			if it.IsError {
				status = "failed"
			}
			update(it.Time, store.Obj("sessionUpdate", "tool_call_update", "toolCallId", callID, "status", status,
				"content", []any{store.Obj("type", "content", "content", store.Obj("type", "text", "text", out))}))
		}
	}
	stamp := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000Z") }
	summary := store.Obj("info", store.Obj("id", id, "cwd", cwd), "session_summary", title,
		"created_at", stamp(first), "updated_at", stamp(now), "last_active_at", stamp(now),
		"num_messages", len(updates), "num_chat_messages", len(chat),
		"current_model_id", grok.Model(dir), "chat_format_version", 1, "generated_title", title)
	// updates.jsonl last: magpie lists a session by it, so it is listed
	// once the rest is there
	for _, f := range []struct {
		name  string
		lines [][]byte
	}{{"chat_history.jsonl", chat}, {"summary.json", [][]byte{store.JSONLine(summary)}}, {"updates.jsonl", updates}} {
		if err := writeNew(filepath.Join(folder, f.name), f.lines); err != nil {
			return store.CarryResult{}, err
		}
	}
	return store.CarryResult{Agent: "grok", ID: id, Path: filepath.Join(folder, "updates.jsonl")}, nil
}
