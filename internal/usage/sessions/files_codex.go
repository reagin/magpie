package sessions

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/dirent"
	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/usage/sessions/codex"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// codexFiles are the rollouts in every Codex folder of the user's
// (appdir.CodexHomes): one ChatGPT account is one CODEX_HOME, and a
// session is written into the folder of the account it ran under, so
// reading CodexDir alone left out every other account's sessions and
// calls (phantom3792 on X).
func codexFiles() []store.File {
	if !store.Reads("codex") {
		return nil
	}
	if !quiet() {
		return heldFiles("codex", listCodexFiles)
	}
	warmListing.Lock()
	defer warmListing.Unlock()
	if warmListing.files != nil && time.Since(warmListing.at) < warmListingFor {
		return warmListing.files // only read, as heldFiles' are
	}
	files := slices.Clip(listCodexFiles())
	warmListing.at, warmListing.files = time.Now(), files
	return files
}

// warmListing is codexFiles' listing kept through the warm-up: its reads
// (the stats of every day and of 30, the Requests page) each listed every
// rollout again within a few seconds, ~12k lstat()s and ~45 MB a time
// (#3493). It is kept only while nobody but the warm-up reads (quiet) and
// for warmListingFor at most, the age statsFor's memo already answers
// with; Warm lets it go when it ends.
var warmListing struct {
	sync.Mutex
	at    time.Time
	files []store.File
}

const warmListingFor = 10 * time.Second

func forgetWarmListing() {
	warmListing.Lock()
	warmListing.files = nil
	warmListing.Unlock()
}

// listCodexFiles is codexFiles listed now.
func listCodexFiles() []store.File {
	dirs := CodexDirs()
	lists := make([][]store.File, len(dirs))
	for i, dir := range dirs {
		lists[i] = codexFilesIn(dir)
	}
	// one folder's listing is the whole of it: copied, it was ~65 MB of
	// what eight Sessions polls allocated
	cindy := cindyCodexFiles()
	if len(cindy) == 0 {
		return distinctPaths(concatKept("codex", lists...))
	}
	// Cindy's after the user's own: a thread the user goes on with in
	// Cindy is copied from its Codex home into Cindy's, under the same
	// name (Cindy's copyExternalRolloutAtomically), and a copy that holds
	// no more than the user's own is the user's own; one Cindy went on
	// with holds the copied calls and is kept for them (codex.DistinctFiles)
	return codex.DistinctFiles(distinctPaths(concatKept("codex", append(lists, cindy...)...)))
}

// CodexDirs are every Codex folder of the user's, CodexDir first.
func CodexDirs() []string { return appdir.CodexHomes() }

// walkLinked is filepath.WalkDir over root, which can be a link to the
// folder: the Codex CLI keeps .codex on another drive by making
// ~/.codex/sessions a junction to it, and a symlink does the same
// elsewhere. WalkDir lstat()s the root it is handed, where a link is no
// folder at all, so it walked nothing behind it (#2233). It walks where
// the link leads (proc.RealPath, since filepath.EvalSymlinks leaves a
// junction as it is) and hands fn each path under root, not under the
// link's target: an agent's folder is read back out of a session's path
// (Codex's config.toml and state databases), and the target holds none
// of it. A root that is no link is walked as it is.
func walkLinked(root string, fn fs.WalkDirFunc) error {
	walk := root
	if fi, err := os.Lstat(root); err == nil && !fi.IsDir() {
		if real, err := proc.RealPath(root); err == nil {
			walk = real
		}
	}
	return filepath.WalkDir(walk, func(p string, d fs.DirEntry, err error) error {
		if walk != root {
			if rel, err := filepath.Rel(walk, p); err == nil {
				p = filepath.Join(root, rel)
			}
		}
		return fn(p, d, err)
	})
}

// codexFilesIn are the rollouts in a Codex folder.
func codexFilesIn(dir string) []store.File {
	if !store.Reads("codex") {
		return nil
	}
	// its unchanged day folders aren't read again; a change in dir itself
	// (history.jsonl, at each prompt) has them all read
	watch(dir)
	var lists [2][]store.File
	for i, folder := range []string{"sessions", "archived_sessions"} {
		root := filepath.Join(dir, folder)
		if listed, ok := listedRollouts(root); ok {
			lists[i] = listed
			continue
		}
		var found []store.File
		walkLinked(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			m := store.RolloutName.FindStringSubmatch(d.Name())
			if m == nil {
				return nil
			}
			found = append(found, store.File{Agent: "codex", Key: "codex:" + m[1], Path: p, Main: true})
			return nil
		})
		lists[i] = statFiles(found, false)
	}
	out := concatKept("codex\x00"+dir, lists[:]...)
	// During compression, prefer the readable plain twin in the same
	// directory: the new compressed file may not have its trailer yet.
	// (a set kept from poll to poll: made new, it was ~0.4 MB of each, #2278)
	plain := pathSet()
	defer putPathSet(plain)
	for _, f := range out {
		if !strings.HasSuffix(f.Path, store.ZstSuffix) {
			plain[f.Path] = struct{}{}
		}
	}
	twin := func(f store.File) bool {
		q, ok := strings.CutSuffix(f.Path, store.ZstSuffix)
		_, plainToo := plain[q]
		return ok && plainToo
	}
	// out may be a list kept and read elsewhere: a twin left out is left
	// out of a copy
	if slices.ContainsFunc(out, twin) {
		out = slices.DeleteFunc(slices.Clone(out), twin)
	}
	return codex.DistinctFiles(out)
}

// rolloutsListed is how many rollouts each root's last listing found.
var rolloutsListed sync.Map

// rolloutsSeen are each folder's rollouts as its last listing found them,
// in name order: their paths and keys, made again for each of ~20k
// rollouts on every listing, were ~50 MB of a minute of the page's polls
// (#2278).
var rolloutsSeen sync.Map // shown folder → []file

// listedRollouts are the rollouts under root, in walkLinked's order and
// with their sizes and times, read with one listing a folder
// (dirent.Stats) rather than a listing and an lstat() a file: Codex's day
// folders were listed twice and every rollout lstat()ed on each 15 s
// Sessions poll. ok is false when a folder couldn't be read so, and
// walkLinked and statFiles read root instead.
func listedRollouts(root string) ([]store.File, bool) {
	// made against the last listing of root, and that listing itself when
	// nothing in it changed
	key := "rollouts\x00" + root
	out := sameFiles{last: keptFiles(key)}
	if n, ok := rolloutsListed.Load(root); ok {
		out.hint = n.(int) + n.(int)/16
	}
	walk := root
	if fi, err := os.Lstat(root); err != nil {
		return nil, false
	} else if !fi.IsDir() {
		real, err := proc.RealPath(root)
		if err != nil {
			return nil, false
		}
		walk = real
	}
	type span struct {
		shown      string
		start, end int
	}
	var leaves []span
	var in func(real, shown string) bool
	in = func(real, shown string) bool {
		entries, ok := dirent.Stats(real)
		if !ok {
			return false
		}
		defer entries.Done(real)
		prev, _ := rolloutsSeen.Load(shown)
		seen, _ := prev.([]store.File)
		start, leaf := out.n(), true
		for _, e := range entries {
			name := e.Name
			switch e.Mode {
			case fs.ModeDir:
				leaf = false
				if !in(filepath.Join(real, name), filepath.Join(shown, name)) {
					return false
				}
			case 0:
				// both in name order: a rollout listed before keeps its
				// path and key, and only its size and time are new
				for len(seen) > 0 && filepath.Base(seen[0].Path) < name {
					seen = seen[1:]
				}
				if len(seen) > 0 && filepath.Base(seen[0].Path) == name {
					f := seen[0]
					f.Size, f.Mod = e.Size, store.ModOf(e.ModTime())
					out.add(f)
					continue
				}
				if m := store.RolloutName.FindStringSubmatch(name); m != nil {
					out.add(store.File{Agent: "codex", Key: "codex:" + m[1], Path: filepath.Join(shown, name), Main: true, Size: e.Size, Mod: store.ModOf(e.ModTime())})
				}
			}
		}
		// a day folder's only: in a folder with folders in it, out has
		// their rollouts among its own
		if leaf {
			leaves = append(leaves, span{shown, start, out.n()})
		}
		return true
	}
	if !in(walk, root) {
		return nil, false
	}
	l, changed := out.list()
	rolloutsListed.Store(root, len(l))
	if changed {
		listsKept.Store(key, l)
		// each day folder's rollouts are its part of the list: a copy of
		// each was the list again (#2278)
		for _, sp := range leaves {
			rolloutsSeen.Store(sp.shown, l[sp.start:sp.end:sp.end])
		}
	}
	return l, true
}
