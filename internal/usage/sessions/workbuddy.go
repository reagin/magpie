package sessions

import (
	"bytes"
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage/sessions/grok"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/workbuddy"
)

// WorkBuddy (Tencent's desktop agent) keeps its sessions much as Claude
// Code does, under its folder's projects/: a session's <id>.jsonl in its
// project's folder, with <id>.meta.json beside it (the cwd, for the ones it
// brought over from its older history). Its lines are the OpenAI Agents
// SDK's items — "message", "reasoning", "function_call",
// "function_call_result" — and "ai-title" and "custom-title", each with its
// time (timestamp, in milliseconds), the session id and mostly the cwd. What
// a reply spent is in providerData.usage of one of its lines (the assistant
// message's, or its last function call's), named by the reply's
// providerData.messageId: input with what was read from the cache in it
// (inputTokensDetails[].cached_tokens), output with the reasoning. The
// sessions brought over from its older history have it as input_tokens and
// output_tokens instead, at times one line for the whole conversation.
// WorkBuddy is a desktop app: nothing resumes a session from a terminal.

// workbuddyFiles are the sessions under WorkBuddy's projects/, however deep:
// a session's own <id>.jsonl, and a subagent's under <id>/subagents/.
func workbuddyFiles() []store.File { return buddyFiles("workbuddy", workbuddy.Dir()) }

// workbuddyAIFiles are WorkBuddy AI's sessions, kept as the China build
// keeps its own, in its own folder: listed under its own agent, not
// WorkBuddy's, so someone signed in to both apps finds each one's
// (maxleebeta on Discord: the international build was missing from the
// Sessions page's agents). None when its folder is WorkBuddy's (a link),
// which workbuddyFiles reads already.
func workbuddyAIFiles() []store.File {
	if workbuddy.SameFolder(workbuddy.AIDir(), workbuddy.Dir()) {
		return nil
	}
	return buddyFiles("workbuddy-ai", workbuddy.AIDir())
}

// codebuddyFiles are the same under CodeBuddy Code's projects/: the CLI keeps
// them as its desktop sibling does, one agent's folder apart (#1779). None
// when its folder is WorkBuddy's, which workbuddyFiles reads already.
func codebuddyFiles() []store.File {
	if workbuddy.CodebuddyIn() {
		return nil
	}
	return buddyFiles("codebuddy", workbuddy.CodeBuddyDir())
}

// buddyFiles are the sessions under projects/ in dir, as agent's: WorkBuddy's,
// or CodeBuddy Code's, which keeps them the same way.
func buddyFiles(agent, dir string) []store.File {
	if !store.Reads(agent) {
		return nil
	}
	var out []store.File
	walkLinked(filepath.Join(dir, "projects"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		f := store.File{Agent: agent, Key: agent + ":" + strings.TrimSuffix(d.Name(), ".jsonl"), Path: p, Main: true}
		if dir := filepath.Dir(p); filepath.Base(dir) == "subagents" {
			f.Key, f.Main = agent+":"+filepath.Base(filepath.Dir(dir)), false
		}
		if store.Stat(&f) {
			out = append(out, f)
		}
		return nil
	})
	return out
}

func workbuddyLine(s *store.State, b []byte, main bool) {
	at := grok.NumTS(b)
	s.Saw(at, main)
	want := bytes.Contains(b, workbuddy.Usage) ||
		main && (bytes.Contains(b, workbuddy.Title) || s.More().First == "" && bytes.Contains(b, workbuddy.User)) ||
		s.Cwd == "" && bytes.Contains(b, workbuddy.Cwd)
	if !want {
		return
	}
	var l workbuddy.Line
	if json.Unmarshal(b, &l) != nil {
		return
	}
	if s.Cwd == "" && l.Cwd != "" {
		s.Cwd = l.Cwd
	}
	if s.ID == "" && l.SessionID != "" {
		s.ID = l.SessionID
	}
	p := l.ProviderData
	if m := cmp.Or(p.Model, p.RequestModel); m != "" {
		s.Model = m // the model in use, for a usage that names none
	}
	switch l.Type {
	case "custom-title":
		// named by the user: before the one WorkBuddy made
		if main && l.CustomTitle != "" {
			s.Own().Custom = store.Title(l.CustomTitle)
		}
	case "ai-title":
		if main && l.AITitle != "" {
			s.Own().Named = store.Title(l.AITitle)
		}
	case "message":
		if main && l.Role == "user" && s.More().First == "" {
			s.Own().First = workbuddy.Prompt(l.Content)
		}
	}
	u := p.Usage
	if u == nil {
		return
	}
	in, out := cmp.Or(u.Input, u.OldInput), cmp.Or(u.Output, u.OldOutput)
	read := u.InputDetails.Sum("cached_tokens") + u.OldDetails.Sum("cached_tokens")
	write := cmp.Or(u.CacheWrite, u.OldCacheWrite)
	t := store.Tokens{Input: max(0, in-read-write), Output: out, CacheRead: read, CacheWrite: write}
	model := cmp.Or(p.Model, p.RequestModel, s.Model, "auto")
	id := p.MessageID
	if id != "" && id == s.Msg {
		// another line of the reply counted: its usage stands for the whole
		if was := s.More().MsgAt; !was.IsZero() {
			s.UnuseAt(was, s.MsgModel, s.MsgUse)
		} else {
			s.Unuse(s.MsgDay, s.MsgModel, s.MsgUse)
		}
	}
	s.Msg, s.MsgModel, s.MsgUse, s.MsgDay = id, model, t, store.DateOf(at)
	// kept for a model billed by the hour alone, whose share in peak hours
	// it takes back
	if provider.HourBilled(model) {
		s.Own().MsgAt = at
	} else if s.StateMore != nil {
		s.StateMore.MsgAt = time.Time{}
	}
	s.UseAt(at, model, t)
}
