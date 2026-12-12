package codex

import (
	"bytes"
	"encoding/json"
	pathpkg "path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

type Line struct {
	Type    string `json:"type"`
	Payload struct {
		store.CxCompaction
		store.CxHistorySnapshot
		Type           string          `json:"type"`
		SessionID      string          `json:"session_id"`
		ThreadID       string          `json:"thread_id"`
		ParentThreadID string          `json:"parent_thread_id"`
		ForkedFrom     string          `json:"forked_from_id"`
		Source         json.RawMessage `json:"source"`
		TurnID         string          `json:"turn_id"`
		ResponseID     string          `json:"response_id"`
		Usage          *store.CxUsage  `json:"usage"`
		ThreadUsage    *store.CxUsage  `json:"thread_token_usage"`
		ID             string          `json:"id"`
		Cwd            string          `json:"cwd"`
		Model          string          `json:"model"`
		// session_meta's
		ModelProvider string `json:"model_provider"`
		Role          string `json:"role"`
		Message       string `json:"message"`
		AgentNickname string `json:"agent_nickname"`
		CallID        string `json:"call_id"`
		Name          string `json:"name"`
		Arguments     string `json:"arguments"`
		// a legacy rollout's sub_agent_activity event
		EventID       string `json:"event_id"`
		AgentThreadID string `json:"agent_thread_id"`
		Kind          string `json:"kind"`
		Item          struct {
			ID            string `json:"id"`
			Type          string `json:"type"`
			Kind          string `json:"kind"`
			AgentThreadID string `json:"agent_thread_id"`
		} `json:"item"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Settings struct {
			Model string `json:"model"`
			Cwd   string `json:"cwd"`
		} `json:"thread_settings"`
		Info *struct {
			Total *store.CxUsage `json:"total_token_usage"`
			Last  *store.CxUsage `json:"last_token_usage"`
		} `json:"info"`
	} `json:"payload"`
}

// SkillReads are the skills a tool call calls up. Codex has no tool for
// skills: its instructions list each skill's SKILL.md, and the model calls
// one up by reading that file, through a shell command (exec_command,
// shell, a local_shell_call) or a code-mode exec script's
// tools.exec_command. A skill is named by its SKILL.md's folder, once a
// call; a patch that writes a SKILL.md, a redirect into one and a bare
// SKILL.md with no folder (a find -name, a grep) call none up.
func SkillReads(b []byte, name string) []string {
	if !bytes.Contains(b, cxSkillFile) || name == "apply_patch" {
		return nil
	}
	call := gjson.GetBytes(b, "payload")
	text := call.Get("input").String() + "\n" + call.Get("arguments").String()
	for _, c := range call.Get("action.command").Array() {
		text += " " + c.String()
	}
	if strings.Contains(text, "*** Begin Patch") {
		return nil
	}
	return SkillReadsIn(text)
}

// SkillReadsIn are the skills a command or a path that reads files calls
// up: each SKILL.md read by its folder's name, once. A redirect into one
// and a bare SKILL.md with no folder (a find -name, a grep) call none up.
func SkillReadsIn(text string) []string {
	var out []string
	for rest := text; ; {
		i := strings.Index(rest, "SKILL.md")
		if i < 0 {
			return out
		}
		before, after := rest[:i], rest[i+len("SKILL.md"):]
		rest = after
		if after != "" && !cxPathEnd(after[0]) {
			continue // SKILL.md.bak, SKILL.mdx
		}
		start := strings.LastIndexFunc(before, func(r rune) bool { return r < 128 && cxPathEnd(byte(r)) }) + 1
		path := strings.ReplaceAll(before[start:], `\`, "/")
		if !strings.HasSuffix(path, "/") || cxWrites(before[:start]) {
			continue
		}
		skill := pathpkg.Base(strings.TrimSuffix(path, "/"))
		if skill == "" || skill == "." || skill == ".." || skill == "/" || strings.ContainsAny(skill, "*?$") || slices.Contains(out, skill) {
			continue
		}
		out = append(out, skill)
	}
}

var cxSkillFile = []byte("SKILL.md")

// cxPathEnd is a byte that ends a path in a command: a space, a quote, or
// what a shell or a script puts around one.
func cxPathEnd(c byte) bool {
	return strings.IndexByte(" \t\n\r'\"`()[]{}<>|;,=&:", c) >= 0
}

// cxWrites says whether the text before a path ends in a redirect into it
// (> or >>, a tee): a write, not a read.
func cxWrites(before string) bool {
	t := strings.TrimRight(before, " \t'\"")
	return strings.HasSuffix(t, ">") || strings.HasSuffix(t, "tee") || strings.HasSuffix(t, "tee -a")
}

// Calls are the kinds of response item that call a tool.
var Calls = map[string]bool{"function_call": true, "custom_tool_call": true, "local_shell_call": true, "web_search_call": true, "tool_search_call": true, "image_generation_call": true}

var Name = []byte(`"name":"`)

const (
	RoleMain     = "main"
	RoleSubagent = "subagent"
	RoleUnknown  = "unknown"
)

func IdentityFromMeta(id string, source json.RawMessage, topParent string) (store.CodexIdentity, bool) {
	identity := store.CodexIdentity{ID: id, Role: RoleUnknown}
	role, sourceParent := Source(source)
	if sourceParent != "" && topParent != "" && sourceParent != topParent || role == RoleMain && topParent != "" {
		return identity, true
	}
	if sourceParent == "" {
		sourceParent = topParent
	}
	if role == RoleUnknown && sourceParent != "" {
		role = RoleSubagent
	}
	identity.Role, identity.ParentSession = role, sourceParent
	return identity, false
}

func Source(source json.RawMessage) (string, string) {
	var name string
	if json.Unmarshal(source, &name) == nil {
		switch name {
		case "cli", "vscode", "exec", "mcp":
			return RoleMain, ""
		default:
			return RoleUnknown, ""
		}
	}
	var variants map[string]json.RawMessage
	if json.Unmarshal(source, &variants) != nil || len(variants) != 1 {
		return RoleUnknown, ""
	}
	if raw, ok := variants["custom"]; ok {
		var custom string
		if json.Unmarshal(raw, &custom) == nil && custom != "" {
			return RoleMain, ""
		}
		return RoleUnknown, ""
	}
	raw, ok := variants["subagent"]
	if !ok {
		return RoleUnknown, ""
	}
	var kind map[string]json.RawMessage
	if json.Unmarshal(raw, &kind) != nil || len(kind) != 1 {
		return RoleSubagent, ""
	}
	raw, ok = kind["thread_spawn"]
	if !ok {
		return RoleSubagent, ""
	}
	var thread struct {
		Parent string `json:"parent_thread_id"`
	}
	if json.Unmarshal(raw, &thread) != nil {
		return RoleSubagent, ""
	}
	return RoleSubagent, thread.Parent
}

func mergeIdentity(old, next store.CodexIdentity) (store.CodexIdentity, bool) {
	if old.ID != next.ID || old.Role != RoleUnknown && next.Role != RoleUnknown && old.Role != next.Role ||
		old.ParentSession != "" && next.ParentSession != "" && old.ParentSession != next.ParentSession {
		return store.CodexIdentity{ID: old.ID, Role: RoleUnknown}, true
	}
	if old.Role == RoleUnknown {
		old.Role = next.Role
	}
	if old.ParentSession == "" {
		old.ParentSession = next.ParentSession
	}
	return old, false
}

func NoteIdentity(s *store.State, identity store.CodexIdentity, conflict bool) {
	if s.CodexIdentity == nil {
		copy := identity
		s.CodexIdentity, s.Own().CodexIdentityConflict = &copy, conflict
		return
	}
	if s.More().CodexIdentityConflict {
		return
	}
	old := *s.CodexIdentity
	merged, conflictFound := mergeIdentity(old, identity)
	if conflict || conflictFound {
		s.CodexIdentity = &store.CodexIdentity{ID: old.ID, Role: RoleUnknown}
		s.Own().CodexIdentityConflict = true
		return
	}
	s.CodexIdentity = &merged
}

func SetSessionIdentity(s *store.Session, identities map[string]store.CodexIdentity) {
	if s.Agent != "codex" {
		return
	}
	if identity, ok := identities[s.ID]; ok {
		s.Role, s.ParentSession, s.RootSession = identity.Role, identity.ParentSession, identity.RootSession
	}
}

// TaskTitle names a child thread by the parent whose spawn_agent call
// started it: a forked child's file repeats its parent's history, spawns of
// its siblings included, and those claims never stand for the real parent's.
type TaskTitle struct {
	child  string
	parent string
}

func SubagentTaskTitles(files []store.File) map[TaskTitle]string {
	type parentCalls struct {
		names       map[string]string
		children    map[string]string
		badNames    map[string]bool
		badChildren map[string]bool
	}
	parents := map[string]*parentCalls{}
	for _, f := range files {
		if f.Agent != "codex" || store.Cache[f.Path] == nil {
			continue
		}
		st := store.Cache[f.Path]
		// most threads spawn no agent: four maps for each of them on every
		// poll were ~140 MB in 80s of polls over ~34k sessions (#2278)
		if len(st.More().CodexSpawnConflicts) == 0 && len(st.More().CodexAgentConflicts) == 0 && len(st.More().CodexSpawnNames) == 0 && len(st.More().CodexAgentIDs) == 0 {
			continue
		}
		calls := parents[f.Key]
		if calls == nil {
			calls = &parentCalls{names: map[string]string{}, children: map[string]string{}, badNames: map[string]bool{}, badChildren: map[string]bool{}}
			parents[f.Key] = calls
		}
		for id := range st.More().CodexSpawnConflicts {
			calls.badNames[id] = true
		}
		for id := range st.More().CodexAgentConflicts {
			calls.badChildren[id] = true
		}
		for id, name := range st.More().CodexSpawnNames {
			if old := calls.names[id]; old != "" && old != name {
				calls.badNames[id] = true
			}
			calls.names[id] = name
		}
		for id, child := range st.More().CodexAgentIDs {
			if old := calls.children[id]; old != "" && old != child {
				calls.badChildren[id] = true
			}
			calls.children[id] = child
		}
	}
	out, conflicts := map[TaskTitle]string{}, map[TaskTitle]bool{}
	for parentKey, calls := range parents {
		parent := strings.TrimPrefix(parentKey, "codex:")
		for id, name := range calls.names {
			child := calls.children[id]
			if calls.badNames[id] || calls.badChildren[id] || name == "" || child == "" {
				continue
			}
			link := TaskTitle{child: child, parent: parent}
			if old, ok := out[link]; ok && old != name {
				conflicts[link] = true
			} else {
				out[link] = name
			}
		}
	}
	for link := range conflicts {
		delete(out, link)
	}
	return out
}

func TaskParentFiles(children, all []store.File) []store.File {
	parents := map[string]bool{}
	for _, f := range children {
		if f.Agent != "codex" {
			continue
		}
		st := store.Cache[f.Path]
		if st != nil && !st.More().CodexIdentityConflict && st.CodexIdentity != nil && st.CodexIdentity.Role == RoleSubagent && st.CodexIdentity.ParentSession != "" {
			parents[st.CodexIdentity.ParentSession] = true
		}
	}
	var out []store.File
	for _, f := range all {
		if f.Agent == "codex" && parents[strings.TrimPrefix(f.Key, "codex:")] {
			out = append(out, f)
		}
	}
	return out
}

func SetSessionTaskTitle(s *store.Session, titles map[TaskTitle]string) {
	if s.Agent != "codex" || s.Title != "" || s.Role != RoleSubagent || s.ParentSession == "" {
		return
	}
	if name, ok := titles[TaskTitle{child: s.ID, parent: s.ParentSession}]; ok {
		s.Title = name
	}
}

// IdentityMemo is the identities IdentitySnapshot built last, with
// what each Codex rollout gave them from. Every Sessions and Requests poll
// asks for them over every rollout, and building them again while no
// rollout's identity had changed was ~277 MB of what 80 s of polls allocated
// while an agent worked (#2278). The maps it hands out are shared: they are
// only read.
var IdentityMemo struct {
	sync.Mutex
	Kept []keptIdentities // the last used first
}

// identityMemoSize is how many file lists' identities are kept: the
// whole history's, and a session's or an agent's own.
const identityMemoSize = 4

type keptIdentities struct {
	from       []identityFrom
	identities map[string]store.CodexIdentity
}

// identityFrom is what one Codex rollout gives the identities from.
type identityFrom struct {
	key      string
	identity store.CodexIdentity
	known    bool
	conflict bool
}

func identityFromOf(f store.File) identityFrom {
	from := identityFrom{key: f.Key}
	if s := store.Cache[f.Path]; s != nil && s.CodexIdentity != nil {
		from.identity, from.known, from.conflict = *s.CodexIdentity, true, s.More().CodexIdentityConflict
	}
	return from
}

// madeFrom reports whether files' Codex rollouts give what k was built from.
func (k *keptIdentities) madeFrom(files []store.File) bool {
	n := 0
	for _, f := range files {
		if f.Agent != "codex" {
			continue
		}
		if n == len(k.from) || identityFromOf(f) != k.from[n] {
			return false
		}
		n++
	}
	return n == len(k.from)
}

// IdentitySnapshot is the native thread identities of files' Codex
// rollouts, kept while none of them changes.
func IdentitySnapshot(files []store.File) map[string]store.CodexIdentity {
	m := &IdentityMemo
	m.Lock()
	defer m.Unlock()
	for i := range m.Kept {
		if m.Kept[i].madeFrom(files) {
			k := m.Kept[i]
			copy(m.Kept[1:i+1], m.Kept[:i])
			m.Kept[0] = k
			return k.identities
		}
	}
	k := keptIdentities{identities: IdentitiesBuilt(files)}
	for _, f := range files {
		if f.Agent == "codex" {
			k.from = append(k.from, identityFromOf(f))
		}
	}
	if len(m.Kept) < identityMemoSize {
		m.Kept = append(m.Kept, keptIdentities{})
	}
	copy(m.Kept[1:], m.Kept[:len(m.Kept)-1])
	m.Kept[0] = k
	return k.identities
}

func IdentitiesBuilt(files []store.File) map[string]store.CodexIdentity {
	identities := map[string]store.CodexIdentity{}
	conflicts := map[string]bool{}
	for _, f := range files {
		if f.Agent != "codex" {
			continue
		}
		id := strings.TrimPrefix(f.Key, "codex:")
		identity := store.CodexIdentity{ID: id, Role: RoleUnknown}
		conflict := false
		if s := store.Cache[f.Path]; s != nil && s.CodexIdentity != nil {
			identity = *s.CodexIdentity
			conflict = s.More().CodexIdentityConflict
			if identity.ID == "" {
				identity.ID = id
			}
			if identity.Role == "" {
				identity.Role = RoleUnknown
			}
		}
		if identity.ID == "" {
			continue
		}
		if conflict {
			conflicts[identity.ID] = true
		}
		old, ok := identities[identity.ID]
		if !ok {
			identities[identity.ID] = identity
			continue
		}
		merged, conflict := mergeIdentity(old, identity)
		if conflict {
			conflicts[identity.ID] = true
		} else {
			identities[identity.ID] = merged
		}
	}
	for id := range conflicts {
		identities[id] = store.CodexIdentity{ID: id, Role: RoleUnknown}
	}
	for id, identity := range identities {
		if identity.Role == RoleMain {
			identity.RootSession = id
			identities[id] = identity
		}
	}
	for id, identity := range identities {
		if identity.Role != RoleSubagent {
			continue
		}
		identity.RootSession = codexRoot(identity, identities)
		identities[id] = identity
	}
	return identities
}

func codexRoot(identity store.CodexIdentity, identities map[string]store.CodexIdentity) string {
	seen := map[string]bool{identity.ID: true}
	parent := identity.ParentSession
	for parent != "" {
		if seen[parent] {
			return ""
		}
		seen[parent] = true
		ancestor, ok := identities[parent]
		if !ok {
			return ""
		}
		switch ancestor.Role {
		case RoleMain:
			return ancestor.ID
		case RoleSubagent:
			parent = ancestor.ParentSession
		default:
			return ""
		}
	}
	return ""
}

// Read compaction identity/usage without decoding its potentially multi-MB
// replacement history. The parser needs none of that conversation content.
func CompactionIn(b []byte) store.CxCompaction {
	fields := gjson.GetManyBytes(b, "payload.compaction_response_id", "payload.latest_token_usage_record")
	p := store.CxCompaction{ResponseID: fields[0].String()}
	if fields[1].Exists() {
		_ = json.Unmarshal([]byte(fields[1].Raw), &p.Record)
	}
	return p
}

// FastPrompt reads a prompt's texts out of a user message without decoding
// the images it may carry: a content part's type and text are written in
// that order, and the key can't be in a string, where its quotes would be
// escaped. A message laid out otherwise is left to be read whole.
func FastPrompt(s *store.State, at time.Time, b []byte, main bool) bool {
	h := b[:min(len(b), 1024)]
	if string(store.TypeAfterBytes(h, store.CxType)) != "response_item" || string(store.TypeAfterBytes(h, store.CxPayload)) != "message" || string(store.TypeAfterBytes(h, store.CxRole)) != "user" {
		return false
	}
	found, typed := false, false
	for rest := b; ; {
		i := bytes.Index(rest, store.CxType)
		if i < 0 {
			if typed && main {
				s.Day(store.DateOf(at)).Prompts++
			}
			// no text at all (an image alone) is read as such too
			return found || !bytes.Contains(b, store.CxText[1:])
		}
		rest = rest[i+len(store.CxType):]
		t := ""
		if j := bytes.IndexByte(rest, '"'); j >= 0 {
			t, rest = string(rest[:j]), rest[j+1:]
		}
		if t != "input_text" && t != "text" {
			continue
		}
		if !bytes.HasPrefix(rest, store.CxText) {
			return false
		}
		found = true
		p := TextPrompt(rest[len(store.CxText)-1 : len(store.CxText)+StrEnd(rest[len(store.CxText):])])
		typed = typed || p != ""
		if s.Title == "" {
			s.Title = p
		}
	}
}

// StrEnd is the length of a JSON string's body and its closing quote.
func StrEnd(b []byte) int {
	for j := 0; j < len(b); j++ {
		switch b[j] {
		case '\\':
			j++
		case '"':
			return j + 1
		}
	}
	return len(b)
}

// Counted uses the same interval reconciliation as the per-call reader.
func Counted(s *store.State, at time.Time, tot, last *store.CxUsage) {
	Apply(s, State(s).Count(at, s.Model, tot, last))
}

// FastCount counts a token_count line from its usage objects alone; false
// when the line is laid out otherwise and wants decoding.
func FastCount(s *store.State, at time.Time, b []byte) bool {
	if h := b[:min(len(b), 1024)]; string(store.TypeAfterBytes(h, store.CxType)) != "event_msg" || string(store.TypeAfterBytes(h, store.CxPayload)) != "token_count" {
		return false
	}
	if bytes.Contains(b[:min(len(b), 1024)], store.CxInfo) {
		return true
	}
	tot, ok := store.CxUsageIn(b, store.CxTotal)
	if !ok {
		return false
	}
	last, _ := store.CxUsageIn(b, store.CxLast)
	Counted(s, at, tot, last)
	return true
}

// TextPrompt is Prompt of the JSON string q, its quotes included,
// without the whole of a long one decoded: a prompt's title is its first
// 160 runes, and decoding all of every pasted log or file made ~half a
// GB on a cold read of a year of Codex history. Only a head is decoded
// when that settles the title, the rest only checked to be what
// json.Unmarshal takes; whatever it doesn't settle is decoded whole.
func TextPrompt(q []byte) string {
	const head = 1024
	whole := func() string {
		if len(q) >= 2 && q[len(q)-1] == '"' && plainJSON(q[1:len(q)-1]) {
			// as json.Unmarshal reads it, and only read here: Prompt's
			// title is a string of its own
			return Prompt(unsafe.String(&q[1], len(q)-2))
		}
		var v string
		if json.Unmarshal(q, &v) != nil {
			return ""
		}
		return Prompt(v)
	}
	if len(q) <= 2*head || q[len(q)-1] != '"' {
		return whole()
	}
	k := jsonCut(q, head)
	if k < 0 || !jsonBodyValid(q[k:len(q)-1]) {
		return whole()
	}
	var v string
	if plainJSON(q[1:k]) {
		v = unsafe.String(&q[1], k-1)
	} else if json.Unmarshal(append(append(make([]byte, 0, k+1), q[:k]...), '"'), &v) != nil {
		return whole()
	}
	t := strings.TrimLeftFunc(v, unicode.IsSpace)
	p, cut := store.TitleCut(t)
	if !cut {
		return whole() // the head doesn't hold the whole title
	}
	if strings.HasPrefix(t, "<") || strings.HasPrefix(t, "# AGENTS.md") {
		return ""
	}
	return p
}

// plainJSON: b, a JSON string's body, is its own decoding: UTF-8 with no
// escape or control byte.
func plainJSON(b []byte) bool {
	for _, c := range b {
		if c < 0x20 || c == '\\' {
			return false
		}
	}
	return utf8.Valid(b)
}

// jsonCut is where the JSON string q can be cut at or after at with its
// head decoded as the whole decodes it: before an ASCII byte, which ends
// any UTF-8 sequence, outside an escape and not between a surrogate
// pair's halves; -1 for none.
func jsonCut(q []byte, at int) int {
	high := false
	for j := 1; j < len(q)-1; {
		if j >= at && q[j] < 0x80 && !high {
			return j
		}
		high = false
		if q[j] != '\\' {
			j++
			continue
		}
		if j+6 <= len(q) && q[j+1] == 'u' {
			r := 0
			for _, h := range q[j+2 : j+6] {
				r = r<<4 | hexVal(h)
			}
			high = r >= 0xD800 && r < 0xDC00
			j += 6
		} else {
			j += 2
		}
	}
	return -1
}

// jsonBodyValid: b, a JSON string's body without its quotes, is one
// json.Unmarshal takes: no control byte, and each escape one it knows.
func jsonBodyValid(b []byte) bool {
	for j := 0; j < len(b); j++ {
		c := b[j]
		if c < 0x20 {
			return false
		}
		if c != '\\' {
			continue
		}
		if j++; j >= len(b) {
			return false
		}
		switch b[j] {
		case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
		case 'u':
			if j+5 > len(b) {
				return false
			}
			for _, h := range b[j+1 : j+5] {
				if hexVal(h) < 0 {
					return false
				}
			}
			j += 4
		default:
			return false
		}
	}
	return true
}

// hexVal is a hex digit's value, or a large negative for another byte.
func hexVal(h byte) int {
	switch {
	case '0' <= h && h <= '9':
		return int(h - '0')
	case 'a' <= h && h <= 'f':
		return int(h-'a') + 10
	case 'A' <= h && h <= 'F':
		return int(h-'A') + 10
	}
	return -1 << 20
}

// Prompt is the words of a prompt, or "" for what Codex put in itself
// (the environment, AGENTS.md, instructions).
func Prompt(text string) string {
	t := strings.TrimSpace(text)
	if t == "" || strings.HasPrefix(t, "<") || strings.HasPrefix(t, "# AGENTS.md") {
		return ""
	}
	return store.Title(t)
}

// Head notes the time of a line, from its start, and says whether the
// rest of it is worth reading: from its type and its payload's, which a
// rollout writes first, so irrelevant tool output is never searched.
// Compactions carry usage metadata. A line laid out otherwise is read.
func Head(s *store.State, b []byte, main bool) bool {
	at := store.TSAt(b[:min(len(b), 256)], false)
	if at.IsZero() {
		at = store.TSAt(b, false)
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
	case Calls[string(p)]:
		// a tool call, named in its head
		nameB := store.TypeAfterBytes(h, Name)
		var name string
		if (string(p) != "function_call" && string(p) != "custom_tool_call") || len(nameB) == 0 {
			name = string(p)
		} else {
			name = string(nameB)
		}
		skills := SkillReads(b, name)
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
