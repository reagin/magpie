package gateway

import (
	"context"
	"encoding/json"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/platform/edit"
	"github.com/yetone/magpie/internal/platform/steady"
	"github.com/yetone/magpie/internal/provider"
)

// The idle runs and the shelf survive the gateway's end (#6292, recih on
// X): a magpie that stops (an update, a restart) keeps the saved session
// of each Claude Code waiting for its conversation's next turn, and the
// gateway that starts next resumes it (--resume), told the turn alone,
// where a new Claude Code told the whole conversation wrote ~100k tokens
// to the cache again.
//
// The file is claude-shelf.json beside the settings. It is written once,
// as the gateway ends (abortAll), and read by the next gateway the first
// time a turn finds nothing on its shelf (the magpie a restart hands over
// to may start before the old one has written it); a read takes the file
// away, so a session that went on in a run is not resumed from a record of
// where it stood. A record is a hint: the file is unknown to the shelf
// until it parses whole, each session must still be on disk (unshelve's
// start checks the folder and the file again), and one that waited longer
// than a run would have is let go. Anything else falls back to the whole
// conversation told to a new Claude Code, as before.

type shelfFile struct {
	Version int          `json:"version"`
	Saved   time.Time    `json:"saved"`
	Entries []shelfEntry `json:"entries"`
}

// shelfEntry is a claude.SavedSession as the file has it. Key is turnKey for a
// run waiting for its next turn. A run stopped in its turn uses
// run:<token>, as it is for branch or retry to find, not to resume. The
// folders are Claude Code's project folders under its config folder (HOME
// or CLAUDE_CONFIG_DIR) for the work folder, Owner the account.
type shelfEntry struct {
	Session    string                 `json:"session"`
	Sessions   []string               `json:"sessions"`
	Owner      string                 `json:"owner"`
	Conv       string                 `json:"conv"`
	Key        string                 `json:"key"`
	Behind     string                 `json:"behind,omitempty"`
	BehindTurn string                 `json:"behindTurn,omitempty"`
	BehindLine string                 `json:"behindLine,omitempty"`
	BehindMsg  string                 `json:"behindMsg,omitempty"`
	BackKey    string                 `json:"backKey,omitempty"`
	BackLine   string                 `json:"backLine,omitempty"`
	BackMsg    string                 `json:"backMsg,omitempty"`
	Told       string                 `json:"told,omitempty"`
	Started    time.Time              `json:"started,omitzero"`
	Tools      []string               `json:"tools,omitempty"`
	At         time.Time              `json:"at"`
	Until      time.Time              `json:"until,omitzero"` // set for a session kept till a limit resets (keepForReset)
	TUI        bool                   `json:"tui,omitempty"`
	Appended   bool                   `json:"appended,omitempty"`
	Cache      claude.ShelfEntryCache `json:"cache"`
	Lean       bool                   `json:"lean,omitempty"`
	OneOff     bool                   `json:"oneOff,omitempty"` // a one-off ask's (shelveOneOff)
	// the calls whose lines the session has (claude.SavedSession.lines), and its
	// run's count of them; none in a file a magpie before them wrote: such
	// a session is resumed for its next turn as before, and a request
	// answering a call made in it is told whole to a new Claude Code
	Lines   []claude.ShelfEntryLine `json:"lines,omitempty"`
	LineSeq int                     `json:"lineSeq,omitempty"`
}

// keepShelf shelves the runs waiting for their next turn, the runs that
// ended in a turn, and the runs parked on tool results, then writes the
// shelf to the file for the next gateway (b.mu not held). Called as the
// gateway ends, before its runs are ended: a shelved run's session is left
// on disk when it ends.
func (b *subscriptionBridge) keepShelf() {
	b.mu.Lock()
	b.waitCancelled(context.Background(), "")
	for key, run := range b.idle {
		if run.idleKey == key {
			b.shelve(run, false)
		}
	}
	for run, ended := range b.ended {
		b.shelveStopped(run, ended.At, false)
	}
	for _, run := range b.runs {
		b.shelveStopped(run, time.Now(), true)
	}
	b.trimShelf()
	var entries []shelfEntry
	for _, s := range b.shelf {
		s.Mu.Lock()
		gone := s.Gone
		s.Mu.Unlock()
		if gone || !s.Saved() || !time.Now().Before(s.Expires()) {
			continue
		}
		e := shelfEntry{Session: s.Session, Sessions: s.Sessions, Owner: s.Owner, Conv: s.Conv, Key: s.Key,
			Behind: s.Behind, BehindTurn: s.BehindTurn, BehindLine: s.BehindLine, BehindMsg: s.BehindMsg,
			BackKey: s.BackKey, BackLine: s.BackLine, BackMsg: s.BackMsg, Told: s.Told, Started: s.Started,
			At: s.At, Until: s.Until, TUI: s.TUI, Appended: s.Appended, Lean: s.Lean, OneOff: s.OneOff,
			Cache: claude.ShelfEntryCache{Count: s.CachePrefix.Count, Floor: s.CachePrefix.Floor, TTL: s.CachePrefix.Ttl}}
		lines, seq := s.SavedLines()
		for id, l := range claude.NewestLines(lines, claude.LinesMost) {
			if l.UUID != "" { // a call whose line wasn't read has no place to cut at
				e.Lines = append(e.Lines, claude.ShelfEntryLine{Call: id, UUID: l.UUID, Seq: l.Seq, Told: l.Told})
			}
		}
		if len(e.Lines) > 0 {
			e.LineSeq = seq
			slices.SortFunc(e.Lines, func(a, b claude.ShelfEntryLine) int { return a.Seq - b.Seq })
		}
		for name := range s.Tools {
			e.Tools = append(e.Tools, name)
		}
		entries = append(entries, e)
	}
	b.mu.Unlock()
	if len(entries) == 0 {
		return
	}
	path := claude.ShelfPath()
	data, err := json.Marshal(shelfFile{Version: claude.ShelfFileVersion, Saved: time.Now(), Entries: entries})
	if err != nil || os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	if path, err = edit.Target(path); err != nil {
		return
	}
	tmp := path + ".magpie-tmp"
	if os.WriteFile(tmp, data, 0o600) != nil {
		return
	}
	if steady.Rename(tmp, path) != nil {
		os.Remove(tmp)
		return
	}
	log.Printf("claude: %d saved session(s) kept for the next start", len(entries))
}

// loadShelf puts the saved sessions an earlier gateway left on the shelf,
// when the file changed since this one looked (b.mu not held: it is taken
// for the shelf only). A file that can't be read whole is unknown: nothing
// is taken from it.
func (b *subscriptionBridge) loadShelf() {
	// the file and the shelf change together for the sweep (keptSessions):
	// its entries are never in neither; b.mu is held only for the shelf,
	// not for the file's reads, as every Claude turn waits on it
	claude.ShelfFileMu.Lock()
	defer claude.ShelfFileMu.Unlock()
	path := claude.ShelfPath()
	fi, err := os.Stat(path)
	if err != nil {
		return
	}
	if last, ok := claude.ShelfRead.Load(path); ok && last.(time.Time).Equal(fi.ModTime()) {
		return
	}
	claude.ShelfRead.Store(path, fi.ModTime())
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var f shelfFile
	if json.Unmarshal(data, &f) != nil || f.Version != claude.ShelfFileVersion {
		return
	}
	var saved []*claude.SavedSession
	for _, e := range f.Entries {
		if s := e.saved(); s != nil {
			saved = append(saved, s)
		}
	}
	// taken away: what a run goes on with from here is not what it says
	if os.Remove(path) != nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range saved {
		if b.shelf[s.Key] != nil {
			continue
		}
		b.shelf[s.Key] = s
		b.shelfTimer(s)
	}
}

// saved is the entry as a claude.SavedSession, nil where it is not one to trust:
// a session that isn't a plain name, a folder that isn't a project folder
// of Claude Code's, no session file there, or one waiting longer than a run
// would have.
func (e shelfEntry) saved() *claude.SavedSession {
	// a limit's reset further off than quotaShelfLongest is a misreading
	if e.Session == "" || e.Key == "" || len(e.Sessions) == 0 || strings.ContainsAny(e.Session, `/\`) || strings.Contains(e.Session, "..") ||
		e.Until.After(e.At.Add(quotaShelfLongest)) {
		return nil
	}
	for _, dir := range e.Sessions {
		if !filepath.IsAbs(dir) || filepath.Base(filepath.Dir(dir)) != "projects" {
			return nil
		}
	}
	s := &claude.SavedSession{Session: e.Session, Sessions: e.Sessions, Owner: e.Owner, Conv: e.Conv, Key: e.Key,
		Behind: e.Behind, BehindTurn: e.BehindTurn, BehindLine: e.BehindLine, BehindMsg: e.BehindMsg,
		BackKey: e.BackKey, BackLine: e.BackLine, BackMsg: e.BackMsg, Told: e.Told, Started: e.Started,
		At: e.At, Until: e.Until, TUI: e.TUI, Appended: e.Appended, Lean: e.Lean, OneOff: e.OneOff, CachePrefix: claude.CachePrefix{Count: e.Cache.Count, Floor: e.Cache.Floor, Ttl: e.Cache.TTL}}
	// a line with no uuid has no place to cut at, and a count below its
	// lines' is a misreading: neither is taken
	for _, l := range e.Lines {
		if l.Call == "" || l.UUID == "" || l.Seq <= 0 || l.Seq > e.LineSeq || len(s.Lines) >= claude.LinesMost {
			continue
		}
		if s.Lines == nil {
			s.Lines = map[string]claude.CallLine{}
		}
		s.Lines[l.Call] = claude.CallLine{UUID: l.UUID, Seq: l.Seq, Told: l.Told}
	}
	if s.Lines != nil {
		s.LineSeq = e.LineSeq
	}
	if len(e.Tools) > 0 {
		s.Tools = map[string]bool{}
		for _, name := range e.Tools {
			s.Tools[name] = true
		}
	}
	if !time.Now().Before(s.Expires()) || !s.Saved() {
		return nil
	}
	return s
}

// A turn Anthropic refuses for the account's limit (a 429 before any of
// the reply: "You've hit your 5-hour limit · resets 9pm") ends its run,
// and the conversation's session went with it: the turn asked again once
// the limit reset, hours later, found no run and no saved session, and a
// new Claude Code was told the whole conversation, 354,900 tokens written
// to the cache again (#6292, recih). The session is kept on the shelf
// instead, as it stood before the refused turn, until the limit resets
// and quotaShelfMargin after, quotaShelfLongest at most.
const (
	// quotaShelfMargin is how long past the reset the session waits: a
	// client asks again when its user comes back, not on the minute
	quotaShelfMargin = time.Hour
	// quotaShelfUnsaid is the reset taken when neither the refusal nor
	// the account's kept limits say when: Claude's shortest window
	quotaShelfUnsaid = 5 * time.Hour
	// quotaShelfLongest bounds the wait: a week's window, and a day over,
	// as long as an account out of quota sits out (longestQuota)
	quotaShelfLongest = longestQuota
)

// quotaShelfFor is how long a session kept past a turn refused for the
// limit of owner's account waits, msg the refusal's words: until the
// reset msg names, else the latest reset of the account's windows that
// are used up, else quotaShelfUnsaid; quotaShelfMargin over, and never
// less than a run would have waited (claude.IdleLongest).
func quotaShelfFor(owner, msg string, now time.Time) time.Duration {
	d := failwords.ResetsAt([]byte(msg), now)
	if d <= 0 {
		if user, _ := claude.OwnerAccount(owner); user != "" {
			for _, l := range provider.KeptClaudeLimits(user) {
				if w := time.Unix(l.ResetsAt, 0).Sub(now); l.Used >= 1 && w > d {
					d = w
				}
			}
		}
	}
	if d <= 0 {
		d = quotaShelfUnsaid
	}
	return min(max(d+quotaShelfMargin, claude.IdleLongest), quotaShelfLongest)
}

func (b *subscriptionBridge) watchCancel(ctx context.Context, key string) (*claude.CancelTurn, error) {
	if key == "" {
		return nil, ctx.Err()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.waitCancelled(ctx, key); err != nil {
		return nil, err
	}
	c := &claude.CancelTurn{Ctx: ctx, Key: key, Done: make(chan struct{})}
	if b.cancelTurns == nil {
		b.cancelTurns = make(map[*claude.CancelTurn]struct{})
	}
	b.cancelTurns[c] = struct{}{}
	return c, nil
}

func (b *subscriptionBridge) finishCancel(c *claude.CancelTurn) {
	if c != nil {
		b.mu.Lock()
		delete(b.cancelTurns, c)
		close(c.Done)
		b.mu.Unlock()
	}
}

// waitCancelled is called with b.mu held and returns with it held.
func (b *subscriptionBridge) waitCancelled(ctx context.Context, key string) error {
	for ctx.Err() == nil {
		var wait chan struct{}
		for c := range b.cancelTurns {
			if (key == "" || c.Key == key) && c.Ctx.Err() != nil {
				wait = c.Done
				break
			}
		}
		if wait == nil {
			break
		}
		b.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
		}
		b.mu.Lock()
	}
	return ctx.Err()
}

// keepForReset shelves the session of run, whose turn of req was refused
// for the limit of owner's account before any of its reply (relay, msg
// the refusal's words), as the conversation stood before that turn: a
// copy cut where the turn began, so the refused turn, its user message
// and Claude Code's error line, is in none of it, and the turn asked
// again resumes it told the turn alone, as it would have been. Where
// that is the run knows when it was started from a saved session and
// has answered no turn since (fromLen, the file's length then), or by
// the line and the reply it had heard as the turn began (backLine,
// backMsg). Called before the run ends, which removes its own file.
// Nothing is kept for a run started for the turn (there is no
// conversation before it in its session), a conversation taken back
// (rewound) and not gone on with since, or one with the client's own
// cache marks, as no branch is cut of one.
func (b *subscriptionBridge) keepForReset(run *subscriptionRun, req *Request, owner, msg string) {
	b.keepBeforeTurn(run, req, owner, msg, "")
}

// keepBeforeTurn saves a separate transcript ending before the request.
// A cancellation needs the ordinary shelf lifetime and a verified cut.
func (b *subscriptionBridge) keepBeforeTurn(run *subscriptionRun, req *Request, owner, msg, cancelledKey string) {
	if key, _ := nextTurn(req, owner); key == "" || cancelledKey != "" && key != cancelledKey {
		return
	}
	run.mu.Lock()
	sid, sessions, tools := run.sessionID, slices.Clone(run.sessions), maps.Clone(run.tools)
	skip := run.closed || run.rewound && !run.replied || run.clientMarks || run.rewinding != nil
	skip = skip || cancelledKey != "" && cancelledKey != run.backKey
	fromLen, backLine, backMsg := run.fromLen, run.backLine, run.backMsg
	fromKey, backKey := run.fromKey, run.backKey
	tui, appended, prefix, lean := run.tui, run.appended, run.cachePrefix, run.lean
	run.mu.Unlock()
	if skip || sid == "" || len(sessions) == 0 {
		return
	}
	var cut, took string
	var err error
	switch {
	case fromLen > 0:
		// the lines it was started from, whole: what it wrote since is
		// the refused turn
		cut, err = claude.CutSessionWhere(sessions, sid, "the saved session's end", func(b []byte, _ bool) int {
			if int64(len(b)) < fromLen || b[fromLen-1] != '\n' {
				return -1
			}
			return int(fromLen)
		})
		took = fromKey
	case cancelledKey != "":
		// The TUI pastes the prompt, so its native user row doesn't carry
		// the bridge UUID. Only the completed preceding reply proves H.
		if backMsg == "" {
			return
		}
		cut, err = claude.CutSessionWhere(sessions, sid, "completed reply "+backMsg, func(b []byte, _ bool) int {
			return claude.CutAfterReply(b, backMsg, true)
		})
		took = backKey
	case backLine != "" || backMsg != "":
		cut, err = claude.CutReply(sessions, sid, backLine, backMsg)
		took = backKey
	default:
		return
	}
	if err != nil {
		log.Printf("claude: the session couldn't be cut before the interrupted turn (%v); the turn asked again is told the whole conversation", err)
		return
	}
	// the turn as the run took it: past Claude Code's local reply, a
	// cancelled user message is in it, and the turn asked again is told it
	// (#3808)
	key, since := turnFrom(req, owner, took)
	conv := ""
	if keys := claude.ConversationKeys(owner, req.Messages[:len(req.Messages)-len(since)]); len(keys) > 0 {
		conv = keys[len(keys)-1]
	}
	now := time.Now()
	s := &claude.SavedSession{Session: cut, Sessions: sessions, Owner: owner, Conv: conv, Key: key, Tools: tools,
		At: now, TUI: tui, Appended: appended, CachePrefix: prefix, Lean: lean}
	// the calls whose lines the copy has: the turn's own were cut off
	if lines, seq := run.keptLines(); len(lines) > 0 {
		s.Lines, s.LineSeq = claude.LinesIn(lines, sessions, cut), seq
	}
	if cancelledKey == "" {
		s.Until = onWall(now.Add(quotaShelfFor(owner, msg, now)))
	}
	b.mu.Lock()
	if cancelledKey != "" && (run.handed || b.stopping) {
		b.mu.Unlock()
		s.Discard()
		return
	}
	if old := b.shelf[key]; old != nil {
		go old.Discard()
	}
	b.shelf[key] = s
	b.shelfTimer(s)
	b.trimShelf()
	b.mu.Unlock()
	if cancelledKey != "" {
		log.Printf("claude: the cancelled turn left its session cut before the turn for a replacement request")
		return
	}
	log.Printf("claude: a turn refused for the account's limit leaves its conversation's session, cut before the turn, for the turn asked again until %s", failwords.HeldClock(s.Until, now))
}

// resumed ends the protection while a saved session changes owners.
func (b *subscriptionBridge) resumed(s *claude.SavedSession) {
	b.mu.Lock()
	delete(b.resuming, s)
	b.mu.Unlock()
}

// keptSessions includes sessions waiting for quota resets, even if their
// transcripts have not changed for hours. An unreadable shelf is unknown:
// leave the files alone rather than destroy the only resumable history.
func (b *subscriptionBridge) keptSessions() (map[string]bool, bool) {
	claude.ShelfFileMu.Lock() // loadShelf moves none from the file to the shelf meanwhile
	defer claude.ShelfFileMu.Unlock()
	kept := make(map[string]bool)
	add := func(dirs []string, session string) {
		for _, dir := range dirs {
			kept[filepath.Join(dir, session+".jsonl")] = true
		}
	}
	data, err := os.ReadFile(claude.ShelfPath())
	if err != nil && !os.IsNotExist(err) {
		return nil, false
	}
	if err == nil {
		var f shelfFile
		if json.Unmarshal(data, &f) != nil || f.Version != claude.ShelfFileVersion {
			return nil, false
		}
		for _, entry := range f.Entries {
			if s := entry.saved(); s != nil {
				add(s.Sessions, s.Session)
			}
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	save := func(s *claude.SavedSession) {
		s.Mu.Lock()
		defer s.Mu.Unlock()
		if !s.Gone {
			add(s.Sessions, s.Session)
		}
	}
	for _, s := range b.shelf {
		save(s)
	}
	for s := range b.resuming {
		// taken marks it gone just before the run publishes its session id.
		// The transfer owns the file until resumed releases this pin.
		s.Mu.Lock()
		add(s.Sessions, s.Session)
		s.Mu.Unlock()
	}
	for _, r := range b.runs {
		r.mu.Lock()
		add(r.sessions, r.sessionID)
		r.mu.Unlock()
	}
	return kept, true
}
