package sessions

import (
	"cmp"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage/sessions/agy"
	"github.com/yetone/magpie/internal/usage/sessions/codex"
	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/pi"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/zcode"
)

// Find is a session by agent and id: a listed one, else one Get finds
// under agent:id. One nothing was said in is found too, as ListAgent lists
// it: the Sessions page shows it, and its conversation, Markdown and
// Terminal open from it as from any other (#2273).
func Find(agent, id string) (store.Session, bool) {
	alias := provider.UsageAlias()
	s, ok := findListed(agent, id)
	if ok && alias != nil {
		aliasSession(&s, alias)
	}
	return s, ok
}

func findListed(agent, id string) (store.Session, bool) {
	for _, s := range listSessions(0) {
		if s.Agent == agent && s.ID == id {
			return s, true
		}
	}
	if s, ok, found := get(agent + ":" + id); found && s.ID == id {
		if !ok {
			listed(&s)
		}
		return s, true
	}
	return store.Session{}, false
}

// Titles is the title of each session named by key (agent:id, as Get takes
// it) that has its files on this computer: the name it was given, else the
// agent's own title, else its first prompt. A key with no files, or a
// session with no title, is left out. Desktop's local metadata can name a
// session without its CLI transcript. The Routing page uses this too (#1293).
// A ZCode request names its session without the sess_ prefix its database
// gives it, so that id names the session too.
func Titles(keys []string) map[string]string {
	out := map[string]string{}
	if len(keys) == 0 {
		return out
	}
	// A ZCode session the CLI database has no row for (the app keeps its
	// tasks in an index of its own) is still named as the app names it.
	defer func() {
		for _, k := range keys {
			if out[k] != "" {
				continue
			}
			if agent, id, ok := strings.Cut(k, ":"); ok && agent == "zcode" {
				if t, ok := zcode.TaskOf("sess_" + zcodeBareID(id)); ok && store.Title(t.Title) != "" && !opencode.DefaultTitle(store.Title(t.Title)) {
					out[k] = t.Title
				}
			}
		}
	}()
	want := make(map[string]bool, len(keys))
	// alias maps the key a file is grouped under back to the key asked for:
	// ZCode's request id, without the prefix its database gives it.
	alias := map[string]string{}
	var desktopIDs, piDesktopIDs []string
	for _, k := range keys {
		want[k] = true
		if agent, id, ok := strings.Cut(k, ":"); ok && agent == "zcode" && !strings.HasPrefix(id, "sess_") {
			full := agent + ":sess_" + id
			want[full] = true
			alias[full] = k
		}
		if id, ok := strings.CutPrefix(k, "claude-desktop:"); ok {
			desktopIDs = append(desktopIDs, id)
			continue
		}
		// PI-Desktop names its chats in pi.sqlite, which none of their files
		// holds (#1967); a request it sent without a User-Agent of its own
		// was counted as Pi's, so both of its names are looked up
		if agent, id, ok := strings.Cut(k, ":"); ok && pi.IsDesktop(agent) {
			piDesktopIDs = append(piDesktopIDs, id)
		}
	}
	for id, name := range DesktopTitles(desktopIDs) {
		out["claude-desktop:"+id] = name
	}
	if len(piDesktopIDs) > 0 {
		names := PIDesktopTitles(piDesktopIDs)
		for _, k := range keys {
			if agent, id, ok := strings.Cut(k, ":"); ok && pi.IsDesktop(agent) {
				if name := names[id]; name != "" {
					out[k] = name
				}
			}
		}
	}
	store.Mu.Lock()
	defer store.Mu.Unlock()
	loadCache()
	defer store.UseDBs()()
	files := allFilesForTitles()
	// ZCode files a subagent as sess_subagent_agent_<id> and a fork as
	// sess_<id> with the parent's id in parent_id; ocRoots files both under
	// the parent session's key. A request names either by its own id, so its
	// title is read from its own file when no group carries the key asked
	// for.
	// A top-level session is named by its own group, so only child
	// sessions are indexed.
	subFiles := map[string]*store.File{} // a ZCode child session's own id → its file
	for i := range files {
		f := &files[i]
		if f.Agent != "zcode" || f.M().SID == "" || f.M().Parent == "" {
			continue
		}
		subFiles[f.M().SID] = f
		subFiles[zcodeBareID(f.M().SID)] = f
	}
	subAsked := map[string]string{} // the key asked for → the child's file
	for _, k := range keys {
		agent, id, ok := strings.Cut(k, ":")
		if !ok || agent != "zcode" {
			continue
		}
		if f := subFiles[zcodeBareID(id)]; f != nil {
			want[f.Key] = true
			subAsked[k] = f.Path
		}
	}
	files = zcode.TitleStamps(files, want)
	groups := byKey(files, func(f *store.File) bool { return want[f.Key] })
	var fs []store.File
	for _, f := range files {
		if want[f.Key] {
			fs = append(fs, f)
		}
	}
	if len(fs) == 0 {
		return out
	}
	refresh(fs, files)
	parents := codex.TaskParentFiles(fs, files)
	if len(parents) > 0 {
		refresh(parents, files)
	}
	titleFiles := append(append([]store.File(nil), fs...), parents...)
	taskTitles := codex.SubagentTaskTitles(titleFiles)
	identities := codex.IdentitySnapshot(fs)
	price, titles := pricer(), codexTitleOf()
	for k, g := range groups {
		if s, ok := assembleListed(g, price, titles); ok {
			codex.SetSessionIdentity(&s, identities)
			codex.SetSessionTaskTitle(&s, taskTitles)
			if s.Title == "" {
				continue
			}
			out[k] = s.Title
			if asked := alias[k]; asked != "" {
				out[asked] = s.Title
			}
		}
	}
	for k, path := range subAsked {
		if out[k] != "" {
			continue
		}
		if st := store.Cache[path]; st != nil {
			if name := cmp.Or(st.More().Named, st.Title, st.More().First); name != "" {
				out[k] = name
			}
		}
	}
	return out
}

// zcodeBareID is a ZCode session id without the prefix its database gives
// it: a subagent's sess_subagent_agent_, any other session's sess_. A
// request names a session by the bare id.
func zcodeBareID(id string) string {
	if bare, ok := strings.CutPrefix(id, "sess_subagent_agent_"); ok {
		return bare
	}
	return strings.TrimPrefix(id, "sess_")
}

// Get is the session whose files are grouped under key (a Summary's Key),
// however long ago it was at work.
func Get(key string) (store.Session, bool) {
	alias := provider.UsageAlias()
	s, ok, _ := get(key)
	if ok && alias != nil {
		aliasSession(&s, alias)
	}
	return s, ok
}

// get is Get, and whether key has files at all: ok is false for a session
// nothing was said in, which found still says is there.
func get(key string) (s store.Session, ok, found bool) {
	store.Mu.Lock()
	defer store.Mu.Unlock()
	loadCache()
	defer store.UseDBs()()
	files := allFiles()
	var fs []store.File
	for _, f := range files {
		if f.Key == key {
			fs = append(fs, f)
		}
	}
	if len(fs) == 0 {
		return store.Session{}, false, false
	}
	var identities map[string]store.CodexIdentity
	var taskTitles map[codex.TaskTitle]string
	if strings.HasPrefix(key, "codex:") {
		var codexFiles []store.File
		for _, f := range files {
			if f.Agent == "codex" {
				codexFiles = append(codexFiles, f)
			}
		}
		refresh(codexFiles, files)
		identities = codex.IdentitySnapshot(codexFiles)
		taskTitles = codex.SubagentTaskTitles(codexFiles)
	} else if fs[0].Agent == "antigravity" {
		var databases []store.File
		for _, f := range files {
			if f.Agent == "antigravity" {
				databases = append(databases, f)
			}
		}
		refresh(databases, files)
		fs = slices.DeleteFunc(agy.Usage(databases), func(f store.File) bool { return f.Key != key })
	} else {
		refresh(fs, files)
	}
	s, ok = assemble(fs, pricer(), codexTitleOf())
	codex.SetSessionIdentity(&s, identities)
	codex.SetSessionTaskTitle(&s, taskTitles)
	if parserFor(fs[0].Agent).claude {
		// judged with the files of its agent cache has read, as the
		// listing judges them
		var mine []store.File
		groups := map[string][]store.File{}
		for _, f := range files {
			if f.Agent == fs[0].Agent {
				mine = append(mine, f)
				groups[f.Key] = append(groups[f.Key], f)
			}
		}
		_, branches := ccFamily(mine)
		setBranch(&s, branches[key], groups)
	}
	return s, ok, true
}

// setBranch marks s a branch of the session by the key head (ccFamily):
// nested under it, and read from its start (TranscriptOf). "" leaves s.
func setBranch(s *store.Session, head string, groups map[string][]store.File) {
	g := groups[head]
	if head == "" || len(g) == 0 {
		return
	}
	s.Role, s.ParentSession = "branch", sessionID(g)
	for _, f := range g {
		if f.Main {
			s.BranchOf = f.Path
			break
		}
	}
}
