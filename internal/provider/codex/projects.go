package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/maphash"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// RendererKey is the file's key for the per-identity state.
const RendererKey = "electron-account-renderer-state-v1"

// ProjectKeys are the account-scoped globals that make up the
// projects the sidebar shows and what hangs off them, copied to an
// identity that has none. Accounts' own things (remote hosts, pins of
// ChatGPT projects, follow-ups) are not.
var ProjectKeys = []string{
	"local-projects",
	"project-order",
	"selected-project",
	"project-appearances",
	"project-writable-roots",
	"project-files",
	"pinned-project-ids",
	"pinned-thread-ids",
	"sidebar-project-thread-orders",
	"sidebar-thread-metadata",
	"thread-project-assignments",
	"thread-project-membership-host-ids",
	"thread-writable-roots",
	"thread-workspace-root-hints",
	"thread-projectless-output-directories",
	"projectless-thread-ids",
	"active-workspace-roots",
	"electron-saved-workspace-roots",
	"electron-workspace-root-labels",
	"app-server-project-id-by-legacy-project-id-by-host",
	"app-server-projects-migration-by-host",
	"app-server-pending-project-deletions-by-host",
	"app-server-migrated-pinned-thread-ids-by-host",
}

// codexChatGPTProject is the id prefix of a project the app mirrors from
// a ChatGPT account's own projects: that account's, never carried.
const codexChatGPTProject = "g-p-"

// Identity is what a backing in a project names.
type Identity struct{ User, Account string }

// GlobalStatePath is the Codex app's state file in home.
func GlobalStatePath(home string) string {
	return filepath.Join(home, ".codex-global-state.json")
}

// ErrCodexStateUnknown is a state file that isn't the shape this reads:
// nothing is written to it.
var ErrCodexStateUnknown = errors.New("the Codex app's state file isn't the shape magpie knows")

// ProjectsRecord is that file: per identity hash, each of its local
// projects' id and the folders it is (RootKey).
type ProjectsRecord struct {
	Identities map[string]map[string]string `json:"identities"`
}

// ReadCodexProjectsRecord is the record at p; none yet is an empty one,
// and one that can't be read or parsed is an error: what was removed is
// unknown then, so nothing is written.
func ReadCodexProjectsRecord(p string) (map[string]map[string]string, []byte, error) {
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]map[string]string{}, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var r ProjectsRecord
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", p, err)
	}
	if r.Identities == nil {
		r.Identities = map[string]map[string]string{}
	}
	return r.Identities, b, nil
}

// RootKey is the folders a local project is, "" for none: two
// projects of one folder are one project to the user, whatever their ids
// (the app gives a new project a random id on each account).
func RootKey(p json.RawMessage) string {
	var v struct {
		RootPaths []string `json:"rootPaths"`
	}
	if json.Unmarshal(p, &v) != nil || len(v.RootPaths) == 0 {
		return ""
	}
	rs := slices.Clone(v.RootPaths)
	for i, r := range rs {
		rs[i] = filepath.Clean(r)
	}
	slices.Sort(rs)
	return strings.Join(rs, "\x00")
}

// LocalProjects is the local projects of globals g by id, the
// ChatGPT projects' mirrors left out; has is whether g has a list at all.
func LocalProjects(g map[string]json.RawMessage) (lp map[string]json.RawMessage, has bool, err error) {
	v, ok := g["local-projects"]
	if !ok {
		return nil, false, nil
	}
	var all map[string]json.RawMessage
	if json.Unmarshal(v, &all) != nil {
		return nil, true, ErrCodexStateUnknown
	}
	lp = map[string]json.RawMessage{}
	for id, p := range all {
		if !strings.HasPrefix(id, codexChatGPTProject) {
			lp[id] = p
		}
	}
	return lp, true, nil
}

// SharedGlobals is globals g of identity h (who: its ChatGPT identity,
// zero when magpie has no login for it) with the shared list: its own
// projects that are gone dropped with every tie to them, and each project
// of union it hasn't got added with the ties the other identities have
// to it. A project of a folder it has already is that one. did is whether
// anything changed; g itself is not.
func SharedGlobals(g map[string]json.RawMessage, h string, who Identity, union map[string]json.RawMessage, seq []string, gone func(string, json.RawMessage) bool, order []string, snaps map[string]map[string]json.RawMessage) (map[string]json.RawMessage, bool, error) {
	var all map[string]json.RawMessage // its own, ChatGPT mirrors too
	if v, ok := g["local-projects"]; ok && json.Unmarshal(v, &all) != nil {
		return nil, false, ErrCodexStateUnknown
	}
	if all == nil {
		all = map[string]json.RawMessage{}
	}
	removed := map[string]bool{}
	roots := map[string]string{} // folders → its project
	for id, p := range all {
		if strings.HasPrefix(id, codexChatGPTProject) {
			continue
		}
		if gone(id, p) {
			removed[id] = true
			delete(all, id)
			continue
		}
		if k := RootKey(p); k != "" {
			roots[k] = id
		}
	}
	as := map[string]string{} // another identity's project id → its own here
	for _, id := range seq {
		if _, ok := all[id]; ok {
			continue
		}
		p := union[id]
		if k := RootKey(p); k != "" {
			if mine, ok := roots[k]; ok {
				as[id] = mine
				continue
			}
			roots[k] = id
		}
		all[id] = projectFor(p, who)
		as[id] = id
	}
	added := 0
	for id, to := range as {
		if id == to {
			added++
		}
	}
	if len(removed) == 0 && added == 0 {
		return g, false, nil
	}
	out := maps.Clone(g)
	if out == nil {
		out = map[string]json.RawMessage{}
	}
	lb, err := json.Marshal(all)
	if err != nil {
		return nil, false, err
	}
	out["local-projects"] = lb
	for _, k := range ProjectKeys {
		if k == "local-projects" {
			continue
		}
		var v any
		if raw, ok := g[k]; ok && json.Unmarshal(raw, &v) != nil {
			continue // a value this doesn't read stays as it is
		}
		had := v != nil
		v = codexPrune(v, removed, 0)
		for _, s := range order {
			if s == h {
				continue
			}
			raw, ok := snaps[s][k]
			if !ok {
				continue
			}
			var sv any
			if json.Unmarshal(withoutChatGPTProjects(raw), &sv) != nil {
				continue
			}
			v = codexGraft(v, sv, as, 0)
		}
		switch {
		case v == nil && had:
			delete(out, k)
		case v != nil:
			b, err := json.Marshal(v)
			if err != nil {
				return nil, false, err
			}
			out[k] = b
		}
	}
	return out, true, nil
}

// codexBackings are a local project's ties to a ChatGPT account's project.
var codexBackings = []string{"chatGptBacking", "retiredChatGptBacking", "chatGptBackingCreation"}

// projectFor is project p as identity id gets it: a tie to another
// ChatGPT account's own project dropped (the app refuses one: "belongs to
// a different ChatGPT account").
func projectFor(p json.RawMessage, id Identity) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(p, &m) != nil {
		return p
	}
	dropped := false
	for _, b := range codexBackings {
		var who struct {
			AccountID string `json:"accountId"`
			UserID    string `json:"userId"`
		}
		if bv, ok := m[b]; ok && (json.Unmarshal(bv, &who) != nil || who.AccountID == "" || who.AccountID != id.Account || who.UserID != id.User) {
			delete(m, b)
			dropped = true
		}
	}
	if !dropped {
		return p
	}
	delete(m, "chatGptBackingRecoveryPending")
	b, err := json.Marshal(m)
	if err != nil {
		return p
	}
	return b
}

// codexPrune drops every mention of a removed project from v: an id in a
// list, an entry keyed by one or naming one, one level down too, and v
// itself when it names one.
func codexPrune(v any, removed map[string]bool, depth int) any {
	if len(removed) == 0 {
		return v
	}
	switch t := v.(type) {
	case string:
		if removed[t] {
			return nil
		}
	case []any:
		out := []any{}
		for _, e := range t {
			if s, ok := e.(string); ok && removed[s] {
				continue
			}
			out = append(out, e)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for k, e := range t {
			if s, ok := e.(string); removed[k] || (ok && removed[s]) {
				continue
			}
			if depth == 0 {
				if m, ok := e.(map[string]any); ok {
					e = codexPrune(m, removed, 1)
				}
			}
			out[k] = e
		}
		return out
	}
	return v
}

// codexGraft adds to v what src says of the projects in as (another
// identity's id → this one's): an id in a list, an entry keyed by one or
// naming one, one level down too. What v says already stays.
func codexGraft(v, src any, as map[string]string, depth int) any {
	switch s := src.(type) {
	case []any:
		d, ok := v.([]any)
		if v != nil && !ok {
			return v
		}
		for _, e := range s {
			id, ok := e.(string)
			to, mapped := as[id]
			if !ok || !mapped || slices.Contains(d, any(to)) {
				continue
			}
			d = append(d, to)
		}
		if d == nil {
			return v
		}
		return d
	case map[string]any:
		d, ok := v.(map[string]any)
		if v != nil && !ok {
			return v
		}
		out := maps.Clone(d)
		if out == nil {
			out = map[string]any{}
		}
		for k, e := range s {
			if to, ok := as[k]; ok {
				if _, has := out[to]; !has {
					out[to] = codexRename(e, as)
				}
				continue
			}
			if id, ok := e.(string); ok {
				if to, ok := as[id]; ok {
					if _, has := out[k]; !has {
						out[k] = to
					}
				}
				continue
			}
			if m, ok := e.(map[string]any); ok && depth == 0 {
				sub, _ := out[k].(map[string]any)
				if _, has := out[k]; has && sub == nil {
					continue
				}
				if g, _ := codexGraft(sub, m, as, 1).(map[string]any); len(g) > 0 {
					out[k] = g
				}
			}
		}
		if v == nil && len(out) == 0 {
			return nil
		}
		return out
	}
	return v
}

// codexRename is e with a project id in as, or a list of them, named as
// this identity names it.
func codexRename(e any, as map[string]string) any {
	switch t := e.(type) {
	case string:
		if to, ok := as[t]; ok {
			return to
		}
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = codexRename(x, as)
		}
		return out
	}
	return e
}

// withoutChatGPTProjects drops a ChatGPT project's id from a list, and an
// entry keyed by one or naming one from a record, one level down.
func withoutChatGPTProjects(v json.RawMessage) json.RawMessage {
	isGP := func(r json.RawMessage) bool {
		var s string
		return json.Unmarshal(r, &s) == nil && strings.HasPrefix(s, codexChatGPTProject)
	}
	var list []json.RawMessage
	if json.Unmarshal(v, &list) == nil {
		out := list[:0]
		for _, e := range list {
			if !isGP(e) {
				out = append(out, e)
			}
		}
		b, _ := json.Marshal(out)
		return b
	}
	var rec map[string]json.RawMessage
	if json.Unmarshal(v, &rec) == nil && rec != nil {
		for k, e := range rec {
			if strings.HasPrefix(k, codexChatGPTProject) || isGP(e) {
				delete(rec, k)
			}
		}
		b, _ := json.Marshal(rec)
		return b
	}
	if isGP(v) {
		return nil
	}
	return v
}

// Projects is what codexProjectsStep last carried at: the state
// file's and the logins' change times and sizes, so an unchanged pair
// isn't read again nor the app's processes listed every look.
var Projects struct {
	sync.Mutex
	Last  string
	Tried time.Time
}

// ProjectsEvery is how often a change is looked at while the app may
// be open: whether it is lists processes.
var ProjectsEvery = 30 * time.Second

// ProjectsSeen is codexProjectsShort's last answer and the length
// and hash of the state file it was read from.
var ProjectsSeen struct {
	sync.Mutex
	Known     bool
	Path      string
	N         int64
	Sum       uint64
	Owner     string
	Short, Ok bool
}

var FileSumSeed = maphash.MakeSeed()

// ProjectsShortOf is codexProjectsShort of the state file's bytes.
func ProjectsShortOf(raw []byte) (owner string, short, ok bool) {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil || top == nil {
		return "", false, false
	}
	var r struct {
		Owner    *string                    `json:"owner"`
		Inactive map[string]json.RawMessage `json:"inactive"`
	}
	if rs, has := top[RendererKey]; !has || json.Unmarshal(rs, &r) != nil || r.Owner == nil || *r.Owner == "" {
		return "", false, false
	}
	folders := func(g map[string]json.RawMessage) (map[string]bool, bool) {
		lp, _, err := LocalProjects(g)
		if err != nil {
			return nil, false
		}
		out := map[string]bool{}
		for _, p := range lp {
			if k := RootKey(p); k != "" {
				out[k] = true
			}
		}
		return out, true
	}
	mine, good := folders(top)
	if !good {
		return "", false, false
	}
	for h, v := range r.Inactive {
		if h == *r.Owner {
			continue
		}
		var s struct {
			Globals map[string]json.RawMessage `json:"globals"`
		}
		if json.Unmarshal(v, &s) != nil {
			return "", false, false
		}
		theirs, good := folders(s.Globals)
		if !good {
			return "", false, false
		}
		for k := range theirs {
			if !mine[k] {
				short = true
			}
		}
	}
	return *r.Owner, short, true
}

// ProjectsHint is whether the open Codex app has been left showing
// fewer projects than its identities have, after the account it is on
// changed (a switch while it ran: it loads the new identity's list from
// memory, and a file written under it is lost). A project the user
// removed on the account they are on is no switch, and says nothing.
var ProjectsHint struct {
	sync.Mutex
	Owner  string
	Short  bool
	Hushed bool
}

// ProjectsClosed forgets the hint: a closed app is shared and loads
// every identity's projects as it opens.
func ProjectsClosed() {
	ProjectsHint.Lock()
	ProjectsHint.Owner, ProjectsHint.Short, ProjectsHint.Hushed = "", false, false
	ProjectsHint.Unlock()
}

// CodexAppProjectsShort says the open Codex app shows fewer projects than
// its accounts have, until it is quit and opened again.
func CodexAppProjectsShort() bool {
	ProjectsHint.Lock()
	defer ProjectsHint.Unlock()
	return ProjectsHint.Short && !ProjectsHint.Hushed
}

// DismissCodexAppProjects stops saying so.
func DismissCodexAppProjects() {
	ProjectsHint.Lock()
	ProjectsHint.Hushed = true
	ProjectsHint.Unlock()
}
