package sessions

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/claude"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// cacheVersion changes when a parse would come out differently, so the
// parses kept by an older magpie are read again.
// 2: each file's usage by day, and its active time
// 3: the active time by hour of the day
// 4: the tool calls and skills a day
// 5: again, for the prompts and replies a day, which an early 4 left out
// 6: per-call metadata and continuation share the session file scan
// 7: Codex's recorded provider and creator identity
// 8: keep only summaries here; request metadata has per-file shards.
// 9: validate the previous full prefix before treating growth as an append.
// 10: Pi's and omp's prompts, replies, tool calls and skills.
// 11: Codex's input without what it wrote to the cache (#589).
// 16: count Codex response records and compaction usage.
// 17: reconcile recent Claude message revisions.
// 18: Claude Code's 1-hour cache writes apart from its 5-minute ones.
// 19: the names the user gave Claude Code's and WorkBuddy's (custom-title).
// 20: Codex's source and direct parent thread identity.
// 21: Codex subagent nicknames and parent spawn task names.
// 22: dsh's gateway conversation ids (Convs).
// 23: Claude Code's first and last message uuids (Root, Leaf).
// 24: Claude Code's compact summaries' uuids (Compacts).
// 25: the skills Codex calls up by reading their SKILL.md.
// 26: Grok Build's tool calls and skills.
// 27: Factory Droid's skills (its Skill tool and /<name> prompts).
// 28: OpenCode 2's, Cline's and dsh's tool calls and skills.
// 29: Claude Code's entrypoint (Entry), Desktop's Code tab apart.
// 30: a day's share of a DeepSeek model's tokens spent in peak hours
// (day.Peaks, #8256). A file kept at 29 is read again only when it holds
// such a model (cacheBeforePeaks).
//
// A change to how one agent's files are read raises that agent's
// parseVersions instead: a raise of cacheVersion reads every file of every
// agent again, minutes of CPU for a long history after each update (#2278).
const cacheVersion = 30

// cacheBeforePeaks is the cacheVersion before day.Peaks. Its parses hold
// the same as 30's but for those shares, which only a model billed by the
// hour has, so a file of its holding none stands (keepCurrent) and the
// update reads again only the sessions of DeepSeek's models, not every
// file of every agent.
const cacheBeforePeaks = 29

// readsVersion is whether a kept file of cacheVersion v is read.
func readsVersion(v int) bool { return v == cacheVersion || v == cacheBeforePeaks }

// parseVersions is cacheVersion for one agent's parses, 0 when not listed:
// raised, the parses of that agent's files kept by an older magpie are read
// again, and the rest stand.
//
// codex 1, zcode 1: a fork's copies of its parent's usage are the
// parent's (store/codex_fork.go, zcode.DBStore.copied).
//
// codex 2: only a fork's copies are; its own calls after them are its own,
// whatever their numbers.
//
// dsh 1: the ids of the replies its own requests got (ResponseIDs), for
// the routes that carry no session id and an opening a fork copies.
//
// dsh 2: the openings a fork's seed opened (SeedConvs), which its end
// takes off Convs: a fork dsh writes today names no parentSession, so its
// own replies are told from its source's by them.
//
// antigravity 1: a Gemini deployment's name with any one letter after it
// (gemini-4-argon-d) is its model's (GeminiDeployment), not -n alone.
// antigravity 2: a conversation's folder is its summary row's workspace
// (a parse kept from before has none, under the same row revision).
// dsh 3: the ids of its newest turn's messages (TurnConvs), which a
// request still answering carried and has no reply id for yet.
// agy 1: a step's tokens are counted under the model its conversation's
// database names (agyStepModels), not "agy".
// agy 2, antigravity 3: the skills a prompt calls up (/<name>) and a
// model's read of a SKILL.md calls up (agy.AskedSkills, agyTools); the
// app's tool calls, from its transcript.
// pi 1, raft 1, cindy 1: a pi-subagents tool result's model work is its
// subagents', counted from their own files (pi.SubagentsRead).
// workbuddy 1, workbuddy-ai 1, codebuddy 1: a session's first prompt is
// its <user_query> when WorkBuddy wrote it in one block with its context
// (wbTyped).
// claude 1: a fork subagent's copy of its parent's reply (ForkHead).
// dim 1: the id the gateway keys its requests by, from its first prompt
// (Convs, DimConv).
// antigravity 4: the calls named by a response id, for listing-wide de-duplication.
var parseVersions = map[string]int{"codex": 3, "zcode": 1, "dsh": 3, "antigravity": 4, "agy": 2, "pi": 1, "raft": 1, "cindy": 1, "workbuddy": 1, "workbuddy-ai": 1, "codebuddy": 1, "claude": 1, "dim": 1}

type cacheFile struct {
	Version int    `json:"version"`
	Zone    string `json:"zone"` // the time zone its days are dates in
	// Parsers is parseVersions as the parses were made
	Parsers map[string]int          `json:"parsers,omitempty"`
	Files   map[string]*store.State `json:"files"`
}

// zone tells time zones apart well enough for the days kept by date: their
// offsets in winter and in summer. Moved to another, the files are read
// again. The zone is Local, read again here.
func zone() string {
	loc := store.ZoneNow()
	y := time.Now().Year()
	_, w := time.Date(y, 1, 1, 0, 0, 0, 0, loc).Zone()
	_, s := time.Date(y, 7, 1, 0, 0, 0, 0, loc).Zone()
	return strconv.Itoa(w) + "/" + strconv.Itoa(s)
}

func loadCache() {
	cacheUsed()
	z := zone()
	if store.Loaded && z == store.CacheZone {
		return
	}
	store.Loaded, store.CacheZone = true, z
	store.CacheGeneration++
	store.Cache = map[string]*store.State{}
	saved() // the kept file as the last save left it
	if b, done, err := readCacheFile(store.CachePath()); err == nil {
		files, ok := decodeCache(b, z)
		old := !isBinaryCache(b)
		done()
		if ok {
			store.Cache = files
			if old {
				// an older magpie's JSON: written again in the binary
				// form, or it stays JSON until a file changes
				saveCache()
			}
		}
	}
}

// saveCache keeps the parses on disk. Writing the whole index (tens of MB
// for a long history) takes a second or more, so it is done behind the
// request: the parses in the cache are never changed once put there (a new
// parse starts from a clone), so a copy of the map is a snapshot; saves in a
// row are folded into the latest, and one is written saveGap after the
// last at the soonest.
func saveCache() { saveCacheWithin(saveGap) }

// saveCacheWithin is saveCache written gap after the last save at the
// soonest; saves folded into one wait the shortest gap any of them asked.
func saveCacheWithin(gap time.Duration) {
	snap := save{cacheFile{Version: cacheVersion, Zone: zone(), Parsers: parseVersions, Files: savable()}, store.CachePath()}
	saving.Lock()
	defer saving.Unlock()
	if saving.next == nil || gap < saving.gap {
		saving.gap = gap
	}
	saving.next = &snap
	if saving.running {
		if gap < saveGap {
			select { // a save waiting out a longer gap looks again
			case saveNow <- struct{}{}:
			default:
			}
		}
		return
	}
	saving.running = true
	go func() {
		for {
			saving.Lock()
			wait := saving.gap - time.Since(saving.wrote)
			if saving.hurry {
				wait = 0
			}
			saving.Unlock()
			if wait > 0 {
				select {
				case <-time.After(wait):
				case <-saveNow:
					continue // hurried, or a shorter gap asked: look again
				}
			}
			saving.Lock()
			f := saving.next
			saving.next = nil
			if f == nil {
				saving.running, saving.hurry = false, false
				select { // a Saved's wake-up, unused, cuts no later gap
				case <-saveNow:
				default:
				}
				saving.Broadcast()
				saving.Unlock()
				return
			}
			saving.Unlock()
			writeCache(f)
			saving.Lock()
			saving.wrote = time.Now()
			saving.Unlock()
		}
	}()
}

// saveGap is how long a save waits after the last one written. A Sessions
// or Usage page polls every 15 s, and a live session changes its file
// between any two, so each poll wrote the whole index again: tens of MB
// for a long history, ~20 MB allocated to encode it each time. The index
// only spares the next start a read; what a save not yet written misses is
// read again then. Saved does not wait it out.
var saveGap = time.Minute

// A refresh that reads scanFiles files or more is a scan (a first start, a
// lost or outdated index), not a poll catching up with a live session. Its
// checkpoints wait scanSaveGap, not saveGap, and its last save waits for
// nothing: under saveGap a scan's later checkpoints and its end waited a
// minute after its first checkpoint, and a magpie quit or updated within
// it kept a few hundred of 17,000 files, so each start read 22 GB of
// rollouts again (15 to 28 s before Sessions showed, 70 to 94 s of CPU).
var (
	scanFiles   = 32
	scanSaveGap = 15 * time.Second
)

// saveNow wakes a save waiting out saveGap once saving.hurry is set.
var saveNow = make(chan struct{}, 1)

// Saved waits for the index being saved, so a process about to end leaves
// it on disk.
func Saved() { saved() }

// saved waits for the saves under way, written without their saveGap.
func saved() {
	saving.Lock()
	if saving.running {
		saving.hurry = true
		select {
		case saveNow <- struct{}{}:
		default:
		}
	}
	for saving.running {
		saving.Wait()
	}
	saving.Unlock()
	claude.FamilyWrites.Wait()
	claude.RestWrites.Wait()
	claude.RestIDWrites.Wait()
	claude.UUIDWait()
	flushCallPack()
}

// saveHook, when a test sets it, runs before each save is written.
var saveHook func()

func writeCache(c *save) {
	if saveHook != nil {
		saveHook()
	}
	ok := false
	defer func() {
		saving.Lock()
		saving.failed = !ok
		saving.Unlock()
	}()
	dir := filepath.Dir(c.path)
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, "sessions-*.json")
	if err != nil {
		return
	}
	w := bufio.NewWriterSize(tmp, 1<<20)
	if err = encodeCache(w, c.cacheFile); err == nil {
		err = w.Flush()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil || os.Rename(tmp.Name(), c.path) != nil {
		os.Remove(tmp.Name())
		return
	}
	ok = true
	writeCodexWindows(c.Files)
}
