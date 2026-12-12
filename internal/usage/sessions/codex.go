package sessions

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/usage/sessions/codex"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	opencodestore "github.com/yetone/magpie/internal/usage/sessions/store"
)

// Codex writes a rollout file per session (a session picked up again later
// may go on in another, named with the same thread id): a session_meta line,
// a turn_context per turn naming the model, and token_count events with the
// running total and the last call's usage. Its input counts include the
// cached tokens.

func codexLine(s *store.State, b []byte, main bool) {
	if codexHead(s, b, main) {
		codexBody(s, b, main)
	}
}

// codexHead notes the time of a line, from its start, and says whether the
// rest of it is worth reading: from its type and its payload's, which a
// rollout writes first, so irrelevant tool output is never searched.
// Compactions carry usage metadata. A line laid out otherwise is read.
func codexHead(s *store.State, b []byte, main bool) bool {
	at := tsAt(b[:min(len(b), 256)], false)
	if at.IsZero() {
		at = tsAt(b, false)
	}
	s.Saw(at, main)
	h := b[:min(len(b), 1024)]
	top := store.TypeAfterBytes(h, store.CxType)
	var payload []byte
	payloadRead := false
	getPayload := func() []byte {
		if !payloadRead {
			payload = store.TypeAfterBytes(h, store.CxPayload)
			payloadRead = true
		}
		return payload
	}
	if s.Codex != nil && string(top) == "response_item" {
		if string(getPayload()) == "message" && bytes.Contains(h, store.CxUserRole) {
			s.Codex.Pending = 0
		}
	}
	if s.Codex != nil && string(top) == "event_msg" && string(getPayload()) == "user_message" {
		s.Codex.Pending = 0
	}
	switch string(top) {
	case "":
		return true
	case "session_meta":
		return s.ID == ""
	case "turn_context", "token_usage_record", "compacted":
		return true
	case "event_msg", "response_item":
	default:
		return false
	}
	p := getPayload()
	switch {
	case len(p) == 0:
		return true
	case string(top) == "event_msg":
		switch string(p) {
		case "token_count", "task_started", "thread_settings_applied":
			return true
		case "user_message":
			return s.Title == ""
		case "sub_agent_activity":
			return bytes.Contains(h, store.CxStartedKind)
		}
		return bytes.Contains(h, store.CxSubAgentActivity) && bytes.Contains(h, store.CxStartedKind)
	case codex.Calls[string(p)]:
		// a tool call, named in its head
		nameB := store.TypeAfterBytes(h, codex.Name)
		var name string
		if (string(p) != "function_call" && string(p) != "custom_tool_call") || len(nameB) == 0 {
			name = string(p)
		} else {
			name = string(nameB)
		}
		skills := codex.SkillReads(b, name)
		s.Tool(at, name, "")
		for _, k := range skills {
			s.Tool(at, "", k)
		}
		return string(top) == "response_item" && string(p) == "function_call" && name == "spawn_agent"
	case string(p) == "message" && string(store.TypeAfterBytes(h, store.CxRole)) == "assistant":
		if main {
			s.Day(store.DateOf(at)).Replies++
		}
		return false
	default:
		return string(p) == "message" && (main || s.Title == "") && (!bytes.Contains(h, store.CxRole) || bytes.Contains(h, store.CxUserRole))
	}
}

// CodexIdentities returns a snapshot of the native thread identities. It is
// shared with every caller asking while no rollout changed: only read it.
func CodexIdentities() map[string]store.CodexIdentity { return codexIdentitiesOf(codexFiles()) }

// codexIdentitiesOf is CodexIdentities with codex the rollouts codexFiles
// found.
func codexIdentitiesOf(cx []store.File) map[string]store.CodexIdentity {
	store.ChangeMu.RLock()
	defer store.ChangeMu.RUnlock()
	store.Mu.Lock()
	defer store.Mu.Unlock()
	loadCache()
	defer opencodestore.UseDBs()()
	want := append(slices.Clip(cx), wslFiles("codex")...)
	refresh(want, nil)
	return codex.IdentitySnapshot(want)
}

// codexBody reads a line codexHead let through.
func codexBody(s *store.State, b []byte, main bool) {
	at := tsAt(b[:min(len(b), 256)], false)
	if at.IsZero() {
		at = tsAt(b, false)
	}
	if string(store.TypeAfterBytes(b[:min(len(b), 1024)], store.CxType)) == "compacted" {
		codex.Apply(s, codex.State(s).Compacted(at, s.Model, codex.CompactionIn(b)))
		return
	}
	// the two kinds of line most read, each told from its head
	if codex.FastCount(s, at, b) || codex.FastPrompt(s, at, b, main) {
		return
	}
	want := s.ID == "" && bytes.Contains(b, store.CxMeta) ||
		bytes.Contains(b, store.CxTurn) || bytes.Contains(b, store.CxCount) || bytes.Contains(b, store.CxRecord) || bytes.Contains(b, store.CxCompacted) || bytes.Contains(b, cxStarted) || bytes.Contains(b, store.CxSettings) ||
		s.Title == "" && bytes.Contains(b, store.CxUserMsg) || (main || s.Title == "") && bytes.Contains(b, store.CxUserRole) ||
		bytes.Contains(b, store.CxSpawnAgent) || (bytes.Contains(b, store.CxSubAgentActivity) || bytes.Contains(b, store.CxSubAgentEvent)) && bytes.Contains(b, store.CxStartedKind)
	if !want {
		return
	}
	var l codex.Line
	if json.Unmarshal(b, &l) != nil {
		return
	}
	p := &l.Payload
	switch {
	case l.Type == "compacted":
		codex.Apply(s, codex.State(s).Compacted(at, s.Model, p.CxCompaction))
	case l.Type == "token_usage_record":
		if p.Usage != nil {
			codex.Apply(s, codex.State(s).Record(store.CodexContribution{ResponseID: p.ResponseID, Session: p.SessionID, ThreadID: p.ThreadID, Turn: p.TurnID, Model: s.Model, At: at, Usage: *p.Usage, Total: p.ThreadUsage}))
		}
	case l.Type == "session_meta":
		identity, conflict := codex.IdentityFromMeta(p.ID, p.Source, p.ParentThreadID)
		if identity.ID != "" {
			codex.NoteIdentity(s, identity, conflict)
		}
		session := p.SessionID
		if session == "" {
			session = p.ID
		}
		codex.State(s).Context(session, "", "")
		codex.State(s).BeginSnapshot(at, p.ID, p.CxHistorySnapshot)
		if s.ID == "" {
			codex.State(s).ForkedFrom(s.ParsePath, p.ForkedFrom)
			s.ID = p.ID
			if s.Provider = p.ModelProvider; s.Provider == "" {
				s.Provider = "openai"
			}
		}
		if s.Cwd == "" {
			s.Cwd = p.Cwd
		}
		if p.AgentNickname != "" {
			s.Own().CodexNickname = p.AgentNickname
		}
	case l.Type == "response_item" && p.Type == "function_call" && p.Name == "spawn_agent":
		if p.CallID != "" {
			if name := store.Title(gjson.Get(p.Arguments, "task_name").String()); name != "" {
				if s.More().CodexSpawnNames == nil {
					s.Own().CodexSpawnNames = map[string]string{}
				}
				if old, ok := s.More().CodexSpawnNames[p.CallID]; ok && old != name {
					if s.More().CodexSpawnConflicts == nil {
						s.Own().CodexSpawnConflicts = map[string]bool{}
					}
					s.Own().CodexSpawnConflicts[p.CallID] = true
				} else {
					s.Own().CodexSpawnNames[p.CallID] = name
				}
			}
		}
	case l.Type == "event_msg" && p.Type == "item_completed" && p.Item.Type == "SubAgentActivity" && p.Item.Kind == "started":
		s.CodexAgentStarted(p.Item.ID, p.Item.AgentThreadID)
	case l.Type == "event_msg" && p.Type == "sub_agent_activity" && p.Kind == "started":
		// a legacy rollout (Codex's default history before paginated) keeps
		// the started activity as this event, its id the spawn call's
		s.CodexAgentStarted(p.EventID, p.AgentThreadID)
	case l.Type == "turn_context":
		codex.State(s).Context("", p.TurnID, p.Model)
		if p.Model != "" {
			s.Model = p.Model
		}
		if s.Cwd == "" {
			s.Cwd = p.Cwd
		}
	case l.Type == "event_msg" && p.Type == "task_started":
		codex.State(s).Context("", p.TurnID, "")
		codex.State(s).Pending = 0
	case l.Type == "event_msg" && p.Type == "thread_settings_applied":
		if p.Settings.Model != "" {
			s.Model = p.Settings.Model
			codex.State(s).Context("", "", p.Settings.Model)
		}
	case l.Type == "event_msg" && p.Type == "user_message":
		if s.Title == "" {
			s.Title = codex.Prompt(p.Message)
		}
		if s.Title == "" && s.More().First == "" {
			s.Own().First = untagged(p.Message)
		}
	case l.Type == "response_item" && p.Type == "message" && p.Role == "user":
		typed := false
		for _, c := range p.Content {
			if c.Type == "input_text" || c.Type == "text" {
				t := codex.Prompt(c.Text)
				typed = typed || t != ""
				if s.Title == "" {
					s.Title = t
				}
			}
		}
		if typed && main {
			s.Day(store.DateOf(at)).Prompts++
		}
	case l.Type == "response_item" && p.Type == "message" && p.Role == "assistant":
		if main {
			s.Day(store.DateOf(at)).Replies++
		}
	case l.Type == "event_msg" && p.Type == "token_count":
		if p.Info != nil {
			codex.Counted(s, at, p.Info.Total, p.Info.Last)
		}
	}
}
