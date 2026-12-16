package sessions

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// refresh parses those of want that changed since their parse was kept, a
// few files at a time, and keeps the parses of every file still on disk
// (all of them), read by List or by Stats. With no all-set it leaves other
// cached agents alone, for a Codex-only identity refresh.
func refresh(want, all []store.File) {
	defer func() { trimSummaryRevisions(time.Now()) }()
	var todo, waits []store.File
	named := false
	for _, f := range want {
		if f.Cold {
			continue // in a stopped WSL distro: what was read of it stands
		}
		if s := parsed(f.Path); s == nil || s.Size != f.Size || s.Mod != f.Mod.UnixNano() || ccStale(f, s) || (f.Agent == "hermes" && (f.M().Hermes == nil || f.M().Rev == "" || s.More().DBRevision != f.M().Rev)) || ((f.Agent == "alma" || f.Agent == "openmausbot" || f.Agent == "catpaw" || f.Agent == "dim" || f.Agent == "cursor" || f.Agent == "agy" || f.Agent == "antigravity") && s.More().DBRevision != f.M().Rev) {
			if store.Parsing[f.Path] != nil {
				// a refresh is reading it, another or this one (a path
				// listed twice): its last parse stands until that one is
				// in, and one never read is waited for
				if s == nil {
					waits = append(waits, f)
				}
				continue
			}
			// marked as it is taken, so a second listing of the path is
			// not a second job: two jobs shared one entry, and the second
			// publish closed a nil channel (#2932)
			store.Parsing[f.Path] = make(chan struct{})
			todo = append(todo, f)
		} else if (s.Agent != f.Agent || f.Agent == "claude" && !s.CdRead) && store.Parsing[f.Path] == nil {
			// kept by a magpie that didn't name the agent: named now, so
			// a raise of another agent's parseVersions keeps it. A Claude
			// Code parse whose folder is the file's (not ccStale) is as a
			// read of the relocated lines would make it, and is marked so,
			// so the folder isn't worked out again on every refresh
			n := *s
			n.Agent = f.Agent
			n.CdRead = n.CdRead || f.Agent == "claude"
			store.Cache[f.Path] = &n
			named = true
		}
	}
	if len(waits) > 0 {
		defer waitParsing(waits)
	}
	gone := false
	if len(store.Cache) > 0 && all != nil {
		on := pathSet()
		defer putPathSet(on)
		for _, f := range all {
			on[f.Path] = struct{}{}
		}
		for p := range store.Cache {
			if _, ok := on[p]; !ok {
				delete(store.Cache, p)
				gone = true
			}
		}
	}
	trimSummaryRevisions(time.Now())
	if len(todo) == 0 {
		if gone || named {
			saveCache()
		}
		return
	}
	// Limit cold-scan workers to the windows that can survive publication.
	// Otherwise a batch of historical files could retain every window until
	// the whole scan finishes.
	windows := summaryRevisionWindows(todo, time.Now())
	// the biggest first, so no long file is left to run on alone at the
	// end; with half the cores (scanReaders)
	sort.Slice(todo, func(i, j int) bool { return todo[i].Size-offOf(todo[i]) > todo[j].Size-offOf(todo[j]) })
	left := make(map[string]int64, len(todo))
	var total int64
	for _, f := range todo {
		left[f.Path] = f.Size - offOf(f)
		total += left[f.Path]
	}
	progress.start(len(todo), total)
	type job struct {
		f      store.File
		old    *store.State
		parsed *store.State
	}
	jobs := make([]job, len(todo))
	for i, f := range todo {
		jobs[i] = job{f: f, old: parsed(f.Path)}
	}
	generation := store.CacheGeneration
	store.Mu.Unlock()
	ch := make(chan int)
	finished := make(chan int, len(jobs))
	for i := 0; i < min(scanReaders(), len(todo)); i++ {
		go func() {
			for i := range ch {
				j := &jobs[i]
				// its file's calls lock is taken before a read slot, as
				// readCalls takes them
				// a rollout's window kept on disk: its calls are read on
				// too, by readCalls, rather than ride a read from the start
				old := codexWindowed(j.f, j.old)
				calls := callsAlong(j.f, old)
				release := readSlot()
				end := readBegin()
				if parseHook != nil {
					parseHook()
				}
				j.parsed = parseWith(j.f, old, calls)
				end()
				release()
				if j.parsed.Agent != j.f.Agent {
					n := *j.parsed // a parser may hand back old, which readers hold
					n.Agent = j.f.Agent
					j.parsed = &n
				}
				if (j.parsed.Claude != nil && !windows[j.f.Path]) || (j.parsed.Claude == nil && !recentRevision(j.parsed.Mod, j.parsed.RevisionWeight(), time.Now())) {
					j.parsed = j.parsed.WithoutRevisions()
				}
				progress.files.Add(1)
				progress.read.Add(left[j.f.Path])
				finished <- i
			}
		}()
	}
	go func() {
		for i := range jobs {
			ch <- i
		}
		close(ch)
	}()
	// publish puts a finished parse in the cache at once, for a reader
	// waiting on it, and lets the file be read again.
	publish := func(i int) {
		j := &jobs[i]
		// A concurrent read may already have published a newer parse.
		if generation == store.CacheGeneration && parsed(j.f.Path) == j.old {
			store.Cache[j.f.Path] = j.parsed
		}
		close(store.Parsing[j.f.Path])
		delete(store.Parsing, j.f.Path)
	}
	// What is read is kept on disk every checkpointEvery, not only at the
	// end: a first read of a long history on a slow disk runs for minutes,
	// and a magpie quit before the end (its CPU full, #1665) kept nothing
	// of it, so the next start read it all again.
	checkpointGap, endGap := saveGap, saveGap
	if len(jobs) >= scanFiles {
		checkpointGap, endGap = min(scanSaveGap, saveGap), 0
	}
	tick := time.NewTicker(checkpointEvery)
	defer tick.Stop()
	unsaved := false
	for n := 0; n < len(jobs); {
		select {
		case i := <-finished:
			store.Mu.Lock()
			publish(i)
			store.Mu.Unlock()
			unsaved = true
			n++
		case <-tick.C:
			if !unsaved {
				continue
			}
			flushCallPack()
			store.Mu.Lock()
			if generation == store.CacheGeneration {
				saveCacheWithin(checkpointGap)
			}
			store.Mu.Unlock()
			unsaved = false
		}
	}
	flushCallPack() // the calls read along, in one pack (call_pack.go)
	store.Mu.Lock()
	progress.finish()
	if generation == store.CacheGeneration {
		saveCacheWithin(endGap)
	}
}

// waitParsing waits, with mu let go, for the files other refreshes are
// reading, and reads itself any of them that came to nothing (a Reset
// dropped its parse).
func waitParsing(fs []store.File) {
	for {
		var chans []chan struct{}
		for _, f := range fs {
			if ch := store.Parsing[f.Path]; ch != nil {
				chans = append(chans, ch)
			}
		}
		if len(chans) == 0 {
			break
		}
		store.Mu.Unlock()
		for _, ch := range chans {
			<-ch
		}
		store.Mu.Lock()
	}
	var missing []store.File
	for _, f := range fs {
		if store.Cache[f.Path] == nil {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		refresh(missing, nil)
	}
}

// checkpointEvery is how often a long read of changed files keeps what it
// has read so far on disk.
var checkpointEvery = 5 * time.Second

// parseHook, when a test sets it, runs before each changed file is parsed.
var parseHook func()

// progress is how far the reading of changed files has got, for the page to
// show while it waits: files and bytes read of those to read.
var progress indexing

type indexing struct {
	guard       sync.Mutex
	active      int
	on          atomic.Bool
	files, read atomic.Int64
	todo, bytes atomic.Int64
}

func (p *indexing) start(n int, total int64) {
	p.guard.Lock()
	defer p.guard.Unlock()
	if p.active == 0 {
		p.files.Store(0)
		p.read.Store(0)
		p.todo.Store(int64(n))
		p.bytes.Store(total)
	} else {
		p.todo.Add(int64(n))
		p.bytes.Add(total)
	}
	p.active++
	p.on.Store(true)
}

func (p *indexing) finish() {
	p.guard.Lock()
	defer p.guard.Unlock()
	p.active--
	p.on.Store(p.active > 0)
}

// Progress is how far the sessions being read have got; Indexing is false
// when none are.
type Progress struct {
	Indexing bool  `json:"indexing"`
	Files    int64 `json:"files"`
	Done     int64 `json:"done"`
	Bytes    int64 `json:"bytes"`
	Read     int64 `json:"read"`
}

// Indexing is the reading's progress.
func Indexing() Progress {
	p := &progress
	return Progress{Indexing: p.on.Load(), Files: p.todo.Load(), Done: p.files.Load(), Bytes: p.bytes.Load(), Read: min(p.read.Load(), p.bytes.Load())}
}

// offOf is where the parse kept of f left off.
func offOf(f store.File) int64 {
	if s := store.Cache[f.Path]; s != nil && s.Off <= f.Size {
		return s.Off
	}
	return 0
}
