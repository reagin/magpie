package sessions

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/dirent"
	"github.com/yetone/magpie/internal/usage/sessions/agy"
	"github.com/yetone/magpie/internal/usage/sessions/cursor"
	"github.com/yetone/magpie/internal/usage/sessions/devin"
	"github.com/yetone/magpie/internal/usage/sessions/droid"
	"github.com/yetone/magpie/internal/usage/sessions/dsh"
	"github.com/yetone/magpie/internal/usage/sessions/grok"
	"github.com/yetone/magpie/internal/usage/sessions/hermes"
	"github.com/yetone/magpie/internal/usage/sessions/kimi"
	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/pi"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/workbuddy"
	"github.com/yetone/magpie/internal/usage/sessions/zcode"
)

// byKey groups the files keep takes by session, each group in the files'
// order. The groups are cut from one copy of the kept files rather than
// grown an append at a time: a file is a few hundred bytes, and a Sessions
// poll grouped every one of ~16k files three times, ~150 MB in eight polls.
// A nil keep takes every file.
func byKey(files []store.File, keep func(*store.File) bool) map[string][]store.File {
	count := map[string]int{}
	n := 0
	for i := range files {
		if keep == nil || keep(&files[i]) {
			count[files[i].Key]++
			n++
		}
	}
	kept := make([]store.File, n)
	groups := make(map[string][]store.File, len(count))
	at := 0
	for k, c := range count {
		groups[k] = kept[at : at : at+c]
		at += c
	}
	for i := range files {
		if f := &files[i]; keep == nil || keep(f) {
			groups[f.Key] = append(groups[f.Key], *f)
		}
	}
	return groups
}

// ClaudeDir is Claude Code's folder: $CLAUDE_CONFIG_DIR, else ~/.claude.
func ClaudeDir() string { return appdir.ClaudeDir() }

// ClaudeDirs are every Claude Code folder of the user's, ClaudeDir first:
// one Claude account is one CLAUDE_CONFIG_DIR (appdir.ClaudeHomes).
func ClaudeDirs() []string { return appdir.ClaudeHomes() }

// claudeFiles are the Claude Code session files of every folder
// (ClaudeDirs), a session once: the same id kept in two folders (one
// copied to the other) is counted under the first.
func claudeFiles() []store.File {
	dirs := ClaudeDirs()
	switch len(dirs) {
	case 0:
		return nil
	case 1:
		return ccFiles("claude", dirs[0])
	}
	// listed first, so the answer is made at its size: grown file by file
	// it was ~1 MB a pass with a few folders, a pass every 10 s while the
	// Sessions page is open
	lists, n := make([][]store.File, len(dirs)), 0
	for i, d := range dirs {
		lists[i] = ccFiles("claude", d)
		n += len(lists[i])
	}
	// and the answer is the last one when it is the same
	out := sameFiles{last: keptFiles("claude"), hint: n}
	owner := takeClaudeOwners()
	defer putClaudeOwners(owner)
	for i, d := range dirs {
		for _, f := range lists[i] {
			// a subagent's key is its session's: it goes where its session is
			if o, ok := owner[f.Key]; ok && o != d {
				continue
			}
			owner[f.Key] = d
			out.add(f)
		}
	}
	return sameAsKept("claude", &out)
}

// claudeOwners is claudeFiles' map of each key's folder, kept from pass
// to pass: made new, ~15k keys were ~1 MB of each.
var claudeOwners store.Shelf[map[string]string]

func takeClaudeOwners() map[string]string {
	if m, ok := claudeOwners.Take(nil); ok {
		return m
	}
	return map[string]string{}
}

func putClaudeOwners(m map[string]string) {
	clear(m)
	claudeOwners.Give(m, nil)
}

// CodexDir is Codex's folder: $CODEX_HOME, else ~/.codex.
func CodexDir() string { return appdir.CodexHome() }

// statFiles fills in each file's size and modification time, as os.Stat
// gives them when follow is set and os.Lstat when it isn't, or leaves the
// file out when it is gone or no regular file. Every Requests page and
// every 15 s Sessions poll walks every session folder again, and stat()ing
// ~21k files one after another was most of that walk (#3493): each folder
// is read in one listing where the system has one (dirent.Stats), and the
// rest are stat()ed on a few goroutines.
func statFiles(files []store.File, follow bool) []store.File {
	dirs := map[string]dirent.Listing{}
	var order []string
	for _, f := range files {
		d := filepath.Dir(f.Path)
		if _, seen := dirs[d]; !seen {
			dirs[d] = nil
			order = append(order, d)
		}
	}
	listed := make([]dirent.Listing, len(order))
	parallel(len(order), 8, func(i int) {
		if s, ok := dirent.Stats(order[i]); ok {
			listed[i] = s
		}
	})
	for i, d := range order {
		dirs[d] = listed[i]
	}
	ok := make([]bool, len(files))
	parallel(len(files), 256, func(i int) {
		f := &files[i]
		if in := dirs[filepath.Dir(f.Path)]; in != nil {
			s, there := in.Get(filepath.Base(f.Path))
			if !there || s.Mode != 0 && (s.Mode != fs.ModeSymlink || !follow) {
				return
			}
			if s.Mode == 0 {
				f.Size, f.Mod, ok[i] = s.Size, store.ModOf(s.ModTime()), true
				return
			}
		}
		fi, err := statOne(f.Path, follow)
		switch {
		case err == nil && fi.Mode().IsRegular():
			f.Size, f.Mod, ok[i] = fi.Size(), store.ModOf(fi.ModTime()), true
			if last, seen := statMemo.Load(f.Path); !seen || last != (statGood{f.Size, f.Mod}) {
				statMemo.Store(f.Path, statGood{f.Size, f.Mod})
			}
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			// A stat that failed for any reason but the file's absence says
			// nothing about it (a busy disk, a share that blinked): keep what
			// it last was, or the session vanishes until the next good poll.
			if last, seen := statMemo.Load(f.Path); seen {
				g := last.(statGood)
				f.Size, f.Mod, ok[i] = g.size, g.mod, true
			}
		default:
			statMemo.Delete(f.Path)
		}
	})
	for i, l := range listed {
		l.Done(order[i])
	}
	kept := files[:0]
	for i, f := range files {
		if ok[i] {
			kept = append(kept, f)
		}
	}
	return kept
}

// statGood is a file's size and time as statFiles last read them; statMemo
// holds them by path for a stat that fails and says nothing of the file.
type statGood struct {
	size int64
	mod  store.ModTime
}

var statMemo sync.Map

// statOne is a file statFiles asks after alone: where no listing said, or
// a link it follows.
var statOne = func(path string, follow bool) (os.FileInfo, error) {
	if follow {
		return os.Stat(path)
	}
	return os.Lstat(path)
}

// parallel runs one(i) for each i below n, on a few goroutines when there
// are more than per for each.
func parallel(n, per int, one func(i int)) {
	workers := min(runtime.GOMAXPROCS(0), 8, n/per)
	if workers < 2 {
		for i := range n {
			one(i)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for {
				i := int(next.Add(64)) - 64
				if i >= n {
					return
				}
				for j := i; j < min(i+64, n); j++ {
					one(j)
				}
			}
		})
	}
	wg.Wait()
}

// ccScratch is each folder's list listCCFiles lists into, taken while it
// does: two listing one folder at once each have their own.
var ccScratch sync.Map // lister key → []file

// allFiles are every agent's session files.
// filesHook, when a test sets it, runs on each pass over every agent's
// files.
var filesHook func()

func allFiles() []store.File { return allFilesWith(&allKept[0], zcodeFiles) }

var fullPasses atomic.Int64

// FullPasses is how many times this process has listed every agent's
// session files. The CLI's tests hold `magpie sessions show agent:id` to
// none (FindOne).
func FullPasses() int64 { return fullPasses.Load() }

// allFilesForTitles is allFiles with ZCode's sessions listed from their own
// rows alone: a name poll needs titles, not every message counted
// (zcodeFiles joins them for a session's size and last activity).
func allFilesForTitles() []store.File { return allFilesWith(&allKept[1], zcode.TitleFiles) }

func allFilesWith(kept *filesKept, zcode func() []store.File) []store.File {
	if filesHook != nil {
		filesHook()
	}
	fullPasses.Add(1)
	lists := callFileLists(codexFiles())
	lists = append(lists, openCodeFiles(), pi.Files(), raftFiles(), cindyFiles(), stepcodeFiles(), agy.Fold(wslFiles("pi", "raft", "omp", "stepcode", "kimi", "antigravity", "agy")), zcode())
	lists = append(lists, dsh.Files(), clineFiles(), ccFiles("qoder", QoderDir("qoder")), ccFiles("qoder-cn", QoderDir("qoder-cn")),
		grokFiles(), workbuddyFiles(), workbuddyAIFiles(), codebuddyFiles(), droidFiles(), ompFiles(), cursorFiles(), hermes.Files(), almaFiles(), openmausbotFiles(), catpawFiles(), dimFiles(), liveagentFiles(), kimiFiles(), agyFiles(),
		antigravityFiles(), // #2190
		devin.Files())      // cryingLiu on X
	// each lister asked Reads already; a file listed under another
	// agent's name is held to that agent too
	return allowed(kept.distinct(lists...))
}

// distinctOf is lists one after another with each path kept once, the
// first time it is listed (distinctPaths), in one slice and one set made
// at their size: a file is ~200 bytes, and the call files were copied and
// a set of them made once, then copied and a set made again with the
// other agents' (allFiles, callSources), ~10 MB on each of a poll's
// several passes over ~34k sessions (#2278).
func distinctOf(lists ...[]store.File) []store.File {
	n := 0
	for _, fs := range lists {
		n += len(fs)
	}
	return distinctInto(make([]store.File, 0, n), lists...)
}

// distinctInto is distinctOf appended to out.
func distinctInto(out []store.File, lists ...[]store.File) []store.File {
	seen := pathSet()
	defer putPathSet(seen)
	for _, fs := range lists {
		for _, f := range fs {
			if _, ok := seen[f.Path]; !ok {
				seen[f.Path] = struct{}{}
				out = append(out, f)
			}
		}
	}
	return out
}

// pathSets are sets of paths made for one pass over a listing and given
// back after it: a set of every session file's path, made new on each of
// a poll's several passes (distinctOf, refresh, pruneCalls), was ~100 MB
// of what a minute of polls allocated over ~34k files (#2278). A set
// keeps its room when cleared. They are kept on a shelf: a poll collects
// garbage about twice a second, which emptied a sync.Pool of them before
// the next pass.
var pathSets store.Shelf[map[string]struct{}]

func pathSet() map[string]struct{} {
	if m, ok := pathSets.Take(nil); ok {
		return m
	}
	return map[string]struct{}{}
}

func putPathSet(m map[string]struct{}) {
	clear(m)
	pathSets.Give(m, nil)
}

// distinctPaths is fs with each path kept once, the first time it is
// listed. A path is one file to read and count: a session a database
// holds twice under one id (a TEXT and a BLOB row, #2932), or a folder
// two agents are told to share, would otherwise be counted twice.
// fs is given back as it is when every path in it is once: it may be a
// list kept and read elsewhere, so it is never written.
func distinctPaths(fs []store.File) []store.File {
	seen := pathSet()
	defer putPathSet(seen)
	var out []store.File // made at the first path listed again
	for i, f := range fs {
		if _, ok := seen[f.Path]; ok {
			if out == nil {
				out = append(make([]store.File, 0, len(fs)-1), fs[:i]...)
			}
			continue
		}
		seen[f.Path] = struct{}{}
		if out != nil {
			out = append(out, f)
		}
	}
	if out == nil {
		return fs
	}
	return out
}

// Dirs are the folders the sessions are read from: Claude Code's and
// Codex's, and the other agents' where they keep sessions on this computer.
func Dirs() []string {
	// gateway mode reads no folder here (OwnOff)
	if store.IsOwnOff() {
		return nil
	}
	out := ClaudeDirs()
	out = append(out, CodexDirs()...)
	var named []os.FileInfo
	dirs := []struct{ dir, sessions string }{
		{opencode.Dir(), opencode.Dir()},
		{pi.Dir(), pi.Dir()},
		{SlockDir(), filepath.Join(SlockDir(), "agents")},
		{zcode.Dir(), zcode.DB()},
		{dsh.Dir(), filepath.Join(dsh.Dir(), "sessions")},
		{ClineSessionDir(), ClineSessionDir()},
		{QoderDir("qoder"), filepath.Join(QoderDir("qoder"), "projects")},
		{QoderDir("qoder-cn"), filepath.Join(QoderDir("qoder-cn"), "projects")},
		{grok.Dir(), filepath.Join(grok.Dir(), "sessions")},
		{workbuddy.Dir(), filepath.Join(workbuddy.Dir(), "projects")},
		{workbuddy.AIDir(), filepath.Join(workbuddy.AIDir(), "projects")},
		{workbuddy.CodeBuddyDir(), filepath.Join(workbuddy.CodeBuddyDir(), "projects")},
		{OmpDir(), filepath.Join(OmpDir(), "sessions")},
		{StepCodeDir(), filepath.Join(StepCodeDir(), "sessions")},
		{droid.FactoryDir(), filepath.Join(droid.FactoryDir(), "sessions")},
		{cursor.Dir(), filepath.Join(cursor.Dir(), "chats")},
		{cursor.DataDir(), filepath.Join(cursor.DataDir(), "projects")},
		{filepath.Dir(cursor.EditorDB()), cursor.EditorDB()},
		{AlmaDir(), almaDB()},
		{OpenMausBotDir(), ombDB()},
		{CatPawDir(), catpawDB()},
		{DimDir(), dimDB()},
		{LiveAgentDir(), liveagentSessions()},
		{MiniMaxDir(), minimaxSessions()},
		{kimi.CodeDir(), kimi.Sessions()},
		{agy.AppDir(), agy.Conversations()},
		{agy.InsidersDir(), filepath.Join(agy.InsidersDir(), "conversations")},
	}
	for _, d := range agySessionDirs() {
		dirs = append(dirs, struct{ dir, sessions string }{d, filepath.Join(d, "brain")})
	}
	for _, d := range dirs {
		if _, err := os.Stat(d.sessions); err != nil {
			continue
		}
		// a folder two agents share is named once
		// (CODEBUDDY_CONFIG_DIR set to ~/.workbuddy, #2932)
		if fi, err := os.Stat(d.dir); err == nil {
			if slices.ContainsFunc(named, func(o os.FileInfo) bool { return os.SameFile(o, fi) }) {
				continue
			}
			named = append(named, fi)
		}
		out = append(out, d.dir)
	}
	// Devin CLI's, where either of its stores is
	for _, d := range devin.CLIDirs() {
		if store.FileExists(filepath.Join(d, "sessions.db")) || store.DirOK(filepath.Join(d, "sessions")) {
			out = append(out, d)
		}
	}
	// Cindy's Pi sessions, by their own folder: Cindy's is the app's
	// whole data
	for _, d := range cindySessionDirs() {
		for _, p := range []string{d, cindyRunsDir(d)} {
			if _, err := os.Stat(p); err == nil {
				out = append(out, p)
			}
		}
	}
	// and the Codex homes it runs Codex in
	for _, d := range cindyCodexDirs() {
		if store.DirOK(filepath.Join(d, "sessions")) || store.DirOK(filepath.Join(d, "archived_sessions")) {
			out = append(out, d)
		}
	}
	out = append(out, hermes.Dirs()...)
	out = append(out, wslDirs()...)
	return out
}
