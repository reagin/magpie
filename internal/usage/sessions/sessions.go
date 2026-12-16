// Package sessions lists the agents' recent sessions from their own session
// files — Claude Code's projects/*/<id>.jsonl (and Qoder's, the same kind),
// Codex's rollout files, OpenCode's database (or its older JSON files) and
// ZCode's, Pi's session files and omp's, DeepSeek Harness's, Cline's, Grok
// Build's, WorkBuddy's and CodeBuddy Code's, Droid's, Cursor CLI's, Alma's and OpenMausBot's chat stores — with the tokens each spent, what that cost at the
// effective price, and the command that resumes it. It only ever reads the
// agents' folders.
//
// The files grow long (hundreds of MB), so each one's parse is kept by path,
// size and time, and a file that only grew is read on from where it was left.
// The parses are kept on disk too, in magpie's cache folder.
package sessions

import (
	"cmp"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/usage/sessions/agy"
	"github.com/yetone/magpie/internal/usage/sessions/claude"
	"github.com/yetone/magpie/internal/usage/sessions/codex"
	"github.com/yetone/magpie/internal/usage/sessions/hermes"
	"github.com/yetone/magpie/internal/usage/sessions/pi"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// ccTokens is a Claude Code message's usage, its 1-hour cache writes apart.
func ccTokens(in, out, read, write int, c *store.CCCacheCreation) store.Tokens {
	t := store.Tokens{Input: in, Output: out, CacheRead: read, CacheWrite: write}
	if c != nil {
		t.CacheWrite = max(t.CacheWrite, c.Ephemeral5m+c.Ephemeral1h)
		t.CacheWrite1h = c.Ephemeral1h
	}
	return t
}

// Limit is how many sessions, the latest by last activity, List reads when
// the caller asks for no particular number. traceRecentFiles sizes the
// window gateway attribution is judged over by it too, so it is not raised
// to make a listing longer: a caller that wants more asks for more.
const Limit = 200

// All is what a listing that means every session asks List for: the count a
// page or a command shows beside the list is taken from every session, so
// the list has to be as long as the count, and this is long past any history
// a computer has. Limit stays what it is because traceRecentFiles sizes
// gateway attribution by it.
const All = 5000

var saving struct {
	sync.Mutex
	*sync.Cond
	running bool
	next    *save
	gap     time.Duration // the shortest gap the saves folded into next asked
	wrote   time.Time     // when the last save was written
	hurry   bool          // Saved is waiting: no save waits out saveGap
	// failed says the last write didn't reach the disk: the parses in
	// memory are then the only ones, and stay (dropIdleCache)
	failed bool
}

type save struct {
	cacheFile
	path string
}

func init() { saving.Cond = sync.NewCond(&saving.Mutex) }

// Reset forgets the kept parses, in memory only, and closes the index of
// what was said, so a test's HOME can go. It is a change to what the
// reads see, so it waits for the readings running and holds new ones off
// (store.ChangeMu): most of what it forgets has a lock of its own, not mu, and a
// Reset that came while a listing ran (gateway mode turned off, whose
// forget also runs late, from ownTurned) emptied the folders and kept
// reads under it, so that listing had none of this computer's sessions.
func Reset() {
	// these wait for reads that take store.ChangeMu themselves: the index's
	// refresh (saidSessions) and readBehind
	ForgetSaid()
	forgetBehind()
	store.ChangeMu.Lock()
	defer store.ChangeMu.Unlock()
	desktopTitles.Lock()
	desktopTitles.names, desktopTitles.last = nil, nil
	desktopTitles.Unlock()
	store.DirectoryCache.Lock()
	store.DirectoryCache.Entries = map[string]store.DirectoryEntry{}
	store.DirectoryCache.Unlock()
	resetCalls()
	forgetKeptReads()
	forgetGoneSeen()
	droidCallers.reset()
	grokKinds.reset()
	wslReset()
	hermes.ForgetPrints()
	agy.ForgetSummaries()
	forgetThere()
	pi.ForgetDesktopTitles()
	gatewayIdentityTitles.Clear()
	store.Mu.Lock()
	defer store.Mu.Unlock()
	saved()
	claude.FamiliesForget()
	store.Cache, store.Loaded = nil, false
	store.CacheGeneration++
	forgetKeptStats()
	forgetKeptList()
}

// List reads the latest sessions of every agent, the most recently active
// first, at most limit of them (Limit when 0).
func List(limit int) []store.Session {
	out, _, _ := ListUnless(limit, -1)
	return out
}

// ListUnless is List, and a number for its listing that changes whenever
// the listing is made again: at least once a listing has stood
// listKeptFor. When that number is made, the listing is still the one
// the caller had it with, and no copy of it is given (same). The Sessions
// page asks for every session each 15 s, and an unchanged list was
// copied, rowed, encoded and hashed again, only to answer X-Magpie-Same.
func ListUnless(limit, made int) (out []store.Session, now int, same bool) {
	// read before the locks: it reads settings.json
	alias := provider.UsageAlias()
	out, now, same = listing(limit, made)
	if alias != nil {
		for i := range out {
			aliasSession(&out[i], alias)
		}
	}
	// summed after the aliases, so the whole's models are named as the
	// sessions' are
	rollUpSessions(out)
	return out, now, same
}

func listSessions(limit int) []store.Session {
	out, _, _ := listing(limit, -1)
	return out
}

// listing is the listing at limit, kept or made now, and keptList.made
// for it: none when the kept one is made, the number the caller had.
func listing(limit, made int) ([]store.Session, int, bool) {
	store.ChangeMu.RLock()
	defer store.ChangeMu.RUnlock()
	if limit <= 0 {
		limit = Limit
	}
	store.Mu.Lock()
	defer store.Mu.Unlock()
	loadCache()

	defer store.UseDBs()()
	files := allFiles()
	// every changed file, not just the latest sessions': the first read
	// indexes them all in one run the page can show, and the stats read
	// after it has nothing left to do
	refresh(files, files)
	price, titles := pricer(), codexTitleOf()
	if out, ok := keptListing(files, limit, price, titles); ok {
		if keptList.made == made {
			return nil, made, true
		}
		return slices.Clone(out), keptList.made, false
	}
	price, titles = keepListing(files, limit, price, titles)
	files = agy.Usage(files)
	groups := byKey(files, nil)
	latest := make(map[string]time.Time, len(groups))
	for _, f := range files {
		if f.Mod.After(store.ModOf(latest[f.Key])) {
			latest[f.Key] = f.Mod.Time()
		}
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if !latest[keys[i]].Equal(latest[keys[j]]) {
			return latest[keys[i]].After(latest[keys[j]])
		}
		return keys[i] < keys[j]
	})
	// the keys are not truncated yet: assemble below drops an empty
	// session, and a nonempty one must take its place rather than the
	// page going short - an empty file is not a session (#1320)
	identities := codex.IdentitySnapshot(files)
	taskTitles := codex.SubagentTaskTitles(files)

	copies, branches := ccFamily(files)
	copyIDs := copiesByKeeper(copies, groups)

	// made for the page at once, not grown an append at a time (#2278)
	out := make([]store.Session, 0, min(limit, len(keys)))
	for _, k := range keys {
		if copies[k] != "" {
			continue
		}
		if s, ok := assemble(groups[k], price, titles); ok {
			s.Copies = copyIDs[k]
			setBranch(&s, branches[k], groups)
			codex.SetSessionIdentity(&s, identities)
			codex.SetSessionTaskTitle(&s, taskTitles)
			out = append(out, s)
			if len(out) == limit {
				break
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Last.After(out[j].Last) })
	keepList(out)
	return out, keptList.made, false
}

// sortSessionFiles puts a session's own file first; for Codex the earliest
// segment.
func sortSessionFiles(fs []store.File) {
	sort.SliceStable(fs, func(i, j int) bool {
		if fs[i].Main != fs[j].Main {
			return fs[i].Main
		}
		return filepath.Base(fs[i].Path) < filepath.Base(fs[j].Path)
	})
}

// sessionID is a session's id: its key's, or for an agent that writes it
// inside the file (idInFile), what its own file's parse read.
func sessionID(fs []store.File) string {
	sortSessionFiles(fs)
	id := strings.TrimPrefix(fs[0].Key, fs[0].Agent+":")
	if idInFile(fs[0].Agent) && fs[0].Main {
		if st := store.Cache[fs[0].Path]; st != nil && st.ID != "" {
			id = st.ID
		}
	}
	return id
}

// subIDs are the ids a session's other files (an omp subagent's or
// advisor's) give in their own header, other than its own id. Each of
// those files is an agent of its own to its vendor: omp sends its id as
// the request's session (x-session-affinity), so the gateway records the
// subagent's calls under that id, while this session counts the same
// calls from the file. GatewayKeys keeps the gateway from counting them
// a second time.
func subIDs(fs []store.File, id string) []string {
	var out []string
	for _, f := range fs {
		if f.Main || !idInFile(f.Agent) {
			continue
		}
		if st := store.Cache[f.Path]; st != nil && st.ID != "" && st.ID != id && !slices.Contains(out, st.ID) {
			out = append(out, st.ID)
		}
	}
	return out
}

// assemble puts a session together from its files' parses.
func assemble(fs []store.File, price func(string) *catalog.Price, codexTitle func(string) string) (store.Session, bool) {
	s, ok := assembleListed(fs, price, codexTitle)
	if !ok {
		return s, false
	}
	if !s.ReadOnly {
		s.Resume = resumeFor(s.WSL, s.Agent, s.ID, s.Cwd, s.Path)
	}
	s.Carry, s.Transcript = carries(s), readable(s)
	if s.Transcript {
		s.Subagents = subagentsOf(s, fs)
	}
	return s, true
}

// assembleListed is assemble without what only a listed session's row shows (how
// to resume it, its subagents): whether List lists the session, and its
// agent, id, title and usage. The stats ask it of every session on each
// poll, and building every session's subagents there read each Claude Code
// subagent's file again (3.5 GB of a live magpie's 6.3 GB of scans).
func assembleListed(fs []store.File, price func(string) *catalog.Price, codexTitle func(string) string) (store.Session, bool) {
	sortSessionFiles(fs)
	s := store.Session{Agent: fs[0].Agent, Path: fs[0].Path, Models: []store.Model{}, WSL: fs[0].M().Wsl}
	for _, f := range fs {
		s.ReadOnly = s.ReadOnly || f.ReadOnly
	}
	// a Codex or agy session Cindy ran is Cindy's, as its calls are
	if (s.Agent == "codex" || s.Agent == "agy") && cindyRan(cindyRoots(), s.Agent, s.Path) {
		s.App = "cindy"
	}
	s.ID = sessionID(fs)
	s.Subs = subIDs(fs, s.ID)
	var custom, named, first string
	var sharedUsage bool
	models := map[string]*store.Model{}
	var peaks map[string]store.Tokens
	for _, f := range fs {
		adjusted := f.M().AntigravityUsage
		sharedUsage = sharedUsage || adjusted != nil
		st := cmp.Or(adjusted, store.Cache[f.Path])
		if st == nil {
			continue
		}
		if f.Main {
			if s.Cwd == "" {
				s.Cwd = st.Cwd
			}
			if s.Title == "" {
				s.Title = st.Title
			}
			if st.More().Named != "" {
				named = st.More().Named
			}
			if st.More().Custom != "" {
				custom = st.More().Custom
			}
			if first == "" {
				first = st.More().First
			}
			if s.Agent == "claude" && s.App == "" && desktopEntrypoint(st.Entry) {
				s.App = "claude-desktop"
			}
			s.Convs = append(s.Convs, st.More().Convs...)
			s.ResponseIDs = append(s.ResponseIDs, st.More().ResponseIDs...)
			s.SeedConvs = append(s.SeedConvs, st.More().SeedConvs...)
			s.TurnConvs = append(s.TurnConvs, st.More().TurnConvs...)
			if d := st.More().Dsh; d != nil && d.Head.IsSeeded && d.Head.DelegationDepth == 0 {
				s.ForkOf = d.Head.ParentSession
			}
		}
		if s.Agent == "codex" && st.More().CodexNickname != "" {
			s.Nickname = st.More().CodexNickname
		}
		if !st.Start.IsZero() && (s.Start.IsZero() || st.Start.Before(s.Start)) {
			s.Start = st.Start
		}
		if st.Last.After(s.Last) {
			s.Last = st.Last
		}
		for name, t := range st.Models.All() {
			m := models[name]
			if m == nil {
				m = &store.Model{Model: name}
				models[name] = m
			}
			m.Add(t)
		}
		for _, d := range st.Days.All() {
			if d != nil && d.Peaks != nil {
				peaks = peaksOf(peaks, d)
			}
		}
	}
	// the name the session goes by in its agent: one the user gave it, else
	// Codex's thread name (session_index.jsonl), else the title the agent
	// made, else the first prompt, else the first message
	if s.Agent == "codex" && s.WSL == "" && custom == "" {
		custom = codexTitle(s.ID)
	}
	if s.Agent == "claude-desktop" && s.WSL == "" {
		custom = cmp.Or(DesktopTitles([]string{s.ID})[s.ID], custom)
	}
	s.Title = cmp.Or(custom, named, s.Title, first)
	// in the models' order: summed in the map's, the cost came out a last
	// digit apart from read to read, and the session's row read as changed
	for _, name := range slices.Sorted(maps.Keys(models)) {
		m := models[name]
		if p := price(m.Model); p != nil {
			// a sum of the session's calls of the model, at its base price:
			// which call went over a long-context tier isn't known here.
			// Those made in its peak hours at what those hours bill.
			m.Cost, m.Priced = costIn(*p, m.Model, m.Tokens, peaks), true
			s.Cost += m.Cost
		} else {
			s.Unpriced++
		}
		s.Tokens.Add(m.Tokens)
		s.Models = append(s.Models, *m)
	}
	sort.Slice(s.Models, func(i, j int) bool {
		a, b := s.Models[i], s.Models[j]
		if a.Input+a.Output != b.Input+b.Output {
			return a.Input+a.Output > b.Input+b.Output
		}
		return a.Model < b.Model
	})
	if s.Last.IsZero() {
		s.Last = fs[0].Mod.Time()
	}
	if s.Title == "" && s.Tokens.Zero() && !sharedUsage {
		return s, false // nothing was said in it
	}
	return s, true
}
