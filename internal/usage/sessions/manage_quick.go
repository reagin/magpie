package sessions

import (
	"bytes"
	"maps"
	"runtime"
	"sync"

	"github.com/yetone/magpie/internal/usage/sessions/claude"
	"github.com/yetone/magpie/internal/usage/sessions/codex"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/workbuddy"
)

// The Sessions page answers before the files it has never read are read
// whole (hey_boyce on X: the page showed its placeholder rows for a long
// time on its first open). A first read of a long history (13 GB of Claude
// Code's and 52 GB of Codex's files on one computer) takes minutes, and
// Manage used to read all of it before it answered: the agent shown, and
// every agent with a gateway session for its ids, Codex's too while Claude
// Code was shown. It still reads at once what is cheap: a file it has a
// parse of that has only grown, read on from where the parse left off. A
// file it would read whole (none kept, an older magpie's index, a file
// written over, or a Claude Code or Codex file whose kept parse can't be
// read on after a restart) is read behind the answer, as Stats and List
// read it, and until then its row stands on what is known now: the parse
// kept of it, or a glance at its first lines (its id, folder, first prompt
// and start), with its last activity the file's time. Such a row says it
// is Pending, and the page asks again until none is.

// glanceBytes is how far into a file a glance reads at most.
const glanceBytes = 256 << 10

// quickBytes is how much reading whole the page still waits for: a store
// that small is read in well under a second, even on a slow disk, and its
// rows come complete the first time.
var quickBytes int64 = 32 << 20

var (
	// glances are the files glanced at, by path, while their whole read
	// is under way; each stands for the size and time it was read at
	glances = map[string]*store.State{}
	// overlaid are the glances put into the cache for one pass of
	// Manage, never saved with it
	overlaid = map[string]*store.State{}
	// behind are the paths a read behind an answer has taken, and
	// behindRuns the reads, waited for by Reset
	behind     = map[string]bool{}
	behindRuns sync.WaitGroup
)

// readsWhole says whether bringing f's parse up to date reads the file
// from its start: no parse of it is kept, or the one kept can't be read on.
// Only the agents read line by line can be glanced at; the others are read
// as before.
func readsWhole(f store.File, old *store.State) bool {
	p := parserFor(f.Agent)
	if p.line == nil {
		return false
	}
	if old == nil || f.Size < old.Size || old.Off > f.Size {
		return true
	}
	if f.Agent == "codex" && old.Codex == nil {
		return !codexWindowKept(f, old)
	}
	return p.claude && old.Claude == nil
}

func current(f store.File, s *store.State) bool {
	return s != nil && s.Size == f.Size && s.Mod == f.Mod.UnixNano()
}

// quickRead is refresh for the Sessions page, under mu: what is cheap is
// read now, and what would be read whole is read behind. pending are the
// paths not read yet, and done takes the glances back out of the cache;
// nothing may let mu go between the two.
func quickRead(want, all []store.File) (pending map[string]bool, done func()) {
	var now, later []store.File
	for _, f := range want {
		if f.Cold {
			continue
		}
		if old := store.Cache[f.Path]; !current(f, old) && readsWhole(f, old) {
			later = append(later, f)
			continue
		}
		now = append(now, f)
	}
	var whole int64
	for _, f := range later {
		whole += f.Size
	}
	if whole <= quickBytes {
		now, later = append(now, later...), nil
	}
	refresh(now, all)
	pending = map[string]bool{}
	var start, look []store.File
	for _, f := range later {
		old := store.Cache[f.Path]
		if current(f, old) {
			continue // read meanwhile
		}
		pending[f.Path] = true
		if !behind[f.Path] {
			start = append(start, f)
		}
		if old == nil && f.Main && !current(f, glances[f.Path]) {
			look = append(look, f)
		}
	}
	if len(start) > 0 {
		readBehind(start)
	}
	if len(look) > 0 {
		store.Mu.Unlock()
		seen := glanceAll(look)
		store.Mu.Lock()
		for i, f := range look {
			if seen[i] != nil {
				glances[f.Path] = seen[i]
			}
		}
	}
	put := map[string]*store.State{}
	for p := range pending {
		if store.Cache[p] == nil && glances[p] != nil {
			put[p] = glances[p]
		}
	}
	for p, g := range put {
		store.Cache[p], overlaid[p] = g, g
	}
	return pending, func() {
		for p, g := range put {
			if store.Cache[p] == g {
				delete(store.Cache, p)
			}
			delete(overlaid, p)
		}
	}
}

// readBehind reads fs whole after the answer, as refresh does, and lets
// their glances go once read.
func readBehind(fs []store.File) {
	for _, f := range fs {
		behind[f.Path] = true
	}
	behindRuns.Add(1)
	go func() {
		defer behindRuns.Done()
		store.ChangeMu.RLock()
		defer store.ChangeMu.RUnlock()
		store.Mu.Lock()
		defer store.Mu.Unlock()
		loadCache()
		refresh(fs, nil)
		for _, f := range fs {
			delete(behind, f.Path)
			delete(glances, f.Path)
		}
	}()
}

// glanceAll glances at each of fs, a few at a time.
func glanceAll(fs []store.File) []*store.State {
	out := make([]*store.State, len(fs))
	ch := make(chan int)
	var wg sync.WaitGroup
	for range min(max(runtime.NumCPU()/2, 1), len(fs)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range ch {
				out[i] = glance(fs[i])
			}
		}()
	}
	for i := range fs {
		ch <- i
	}
	close(ch)
	wg.Wait()
	return out
}

// glance is what f's first lines say of its session: its id, folder,
// title and start, read with its agent's own parser, and none of what it
// spent, which only a whole read can count. Its last activity is the
// file's time.
func glance(f store.File) *store.State {
	p := parserFor(f.Agent)
	s := &store.State{}
	var head func([]byte) bool
	var thin func([]byte) (store.Thinner, bool)
	switch {
	case p.claude:
		thin = thinClaude
	case f.Agent == "codex":
		head = func(b []byte) bool { return codex.Head(s, b, f.Main) }
		thin = thinCodex
	}
	idIn := idInFile(f.Agent)
	_, err := store.ScanThin(f.Path, 0, head, thin, func(b []byte, _, end int64) bool {
		p.line(s, b, f.Main)
		if s.Cwd != "" && s.Title != "" && (!idIn || s.ID != "") {
			return false
		}
		return end < glanceBytes
	})
	if err != nil {
		return nil
	}
	if p.claude && f.Main {
		claudeTail(s, f)
	}
	if workbuddy.IsBuddy(f.Agent) && s.Cwd == "" {
		workbuddy.Meta(s, f.Path)
	}
	g := &store.State{Size: f.Size, Mod: f.Mod.UnixNano(), ID: s.ID, Cwd: s.Cwd, Title: s.Title,
		Start: s.Start, Last: f.Mod.Time(), CodexIdentity: s.CodexIdentity, Provider: s.Provider,
		StateMore: store.MoreOf(store.StateMore{Named: s.More().Named, Custom: s.More().Custom, First: s.More().First,
			CodexNickname: s.More().CodexNickname})}
	if g.Start.IsZero() || g.Start.After(g.Last) {
		g.Start = g.Last
	}
	return g
}

// parsed is the parse kept of path: none for a glance put in the cache,
// which a refresh reads whole as though nothing were kept.
func parsed(path string) *store.State {
	s := store.Cache[path]
	if s != nil && overlaid[path] == s {
		return nil
	}
	return s
}

// tailBytes is how much of a Claude Code file's end a glance reads for its
// titles.
const tailBytes = 64 << 10

// claudeTail reads the titles at the end of a Claude Code file into s: the
// one Claude Code gives a session, and one the user gave it, are lines it
// adds as the session goes on, the last of each the one that stands. So is
// /cd's relocated line, naming the folder the session was moved to.
func claudeTail(s *store.State, f store.File) {
	from := max(f.Size-tailBytes, 0)
	p := parserFor(f.Agent)
	store.ScanThin(f.Path, from, nil, nil, func(b []byte, start, _ int64) bool {
		if start == from && from > 0 {
			return true // the end of a line begun before
		}
		if bytes.Contains(b, claude.Title) || bytes.Contains(b, claude.Custom) || bytes.Contains(b, claude.RelocatedCwd) {
			p.line(s, b, true)
		}
		return true
	})
}

// savable is the cache as it is saved: without the glances put in it.
func savable() map[string]*store.State {
	c := maps.Clone(store.Cache)
	for p, g := range overlaid {
		if c[p] == g {
			delete(c, p)
		}
	}
	return c
}

// forgetBehind waits for the reads behind answers, and forgets the glances
// (Reset).
func forgetBehind() {
	behindRuns.Wait()
	store.Mu.Lock()
	glances, overlaid, behind = map[string]*store.State{}, map[string]*store.State{}, map[string]bool{}
	store.Mu.Unlock()
}
