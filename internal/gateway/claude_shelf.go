package gateway

import (
	"log"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
)

// shelveOneOff keeps the session of r, a one-off ask's run let go once
// answered, on the shelf for the turn that would follow it (key; conv
// its conversation whatever the model). A conversation whose client
// offers no tools has a first turn just like a one-off ask's: with the
// session let go too, its next turn's run was told the conversation anew,
// as one message or a transcript magpie wrote of it, a prefix the cache
// had never seen, and wrote it all to the cache again, where a turn after
// a tool call read it all. Resumed, Claude Code sends the lines the first
// run wrote, as that run would have sent them. Most one-off asks are never
// followed, so their sessions hold claude.OneOffShelfMost places at most
// and go first (trimShelf).
func (b *subscriptionBridge) shelveOneOff(r *subscriptionRun, key, conv string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r.mu.Lock()
	gone := r.closed || r.handed || r.rewound
	r.mu.Unlock()
	if gone || r.idleKey != "" {
		return
	}
	r.idleKey, r.idleAt = key, time.Now()
	if conv != "" {
		r.convKey = conv
	}
	b.shelve(r, true)
	r.idleKey = ""
}

// keepIdle leaves run waiting for the turn after the conversation key
// names, the longest waiting let go past claude.IdleMost; conv, when set, is that
// conversation whatever the model (convKey). A run that has ended isn't
// kept, and keepIdle says so: its 30-minute timer can end it during a
// reply that still reaches the client whole (#1667), and kept, it held one
// of claude.IdleMost places until pushed out, as removeRun, which takes it out,
// had already been. finish says it ended before removeRun takes b.mu, so a
// run kept here before then is taken out by it.
func (b *subscriptionBridge) keepIdle(r *subscriptionRun, key, conv string) bool {
	var drop []*subscriptionRun
	b.mu.Lock()
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		b.mu.Unlock()
		return false
	}
	if r.handed {
		b.mu.Unlock()
		r.abortFor("its account was handed over to Claude Code itself")
		return false
	}
	// a run waits at one point of its conversation: kept again, it leaves
	// the key it waited at, unless another run waits there now (#1596:
	// which caller kept one run twice isn't known; ended and letGo of one
	// request exclude each other through gone()). Left there, the same
	// run under two keys was the oldest again after each pass below, which
	// let go of one key only, so the loop never ended and drop grew with
	// b.mu held (X, Sma1lboy: magpie at 158 GB after two days).
	if r.idleKey != "" && r.idleKey != key && b.idle[r.idleKey] == r {
		delete(b.idle, r.idleKey)
	}
	if old := b.idle[key]; old != nil && old != r {
		drop = append(drop, old)
	}
	b.idle[key] = r
	r.idleKey, r.idleAt = key, time.Now()
	if conv != "" {
		r.convKey = conv
	}
	for len(b.idle) > claude.IdleMost {
		var oldKey string
		var oldest *subscriptionRun
		for k, run := range b.idle {
			if oldest == nil || run.idleAt.Before(oldest.idleAt) {
				oldKey, oldest = k, run
			}
		}
		b.shelve(oldest, false)
		// the key found, not the run's own: each pass takes one entry out
		delete(b.idle, oldKey)
		if oldest.idleKey == oldKey {
			oldest.idleKey = ""
		}
		if !slices.Contains(drop, oldest) {
			drop = append(drop, oldest)
		}
	}
	b.mu.Unlock()
	for _, run := range drop {
		run.abortFor("another run was kept in its place (" + strconv.Itoa(claude.IdleMost) + " wait at most)")
	}
	claudeRoom.nudge() // an ask waiting for room may let it go
	return true
}

// keptLines is the call lines of a run as a saved session of it keeps
// them, the newest claude.LinesMost at most (as a run keeps them): none for a
// run that was taken back (rewound, which the file may not say) or that
// the client marks its own cache in, as no branch is cut of one.
func (r *subscriptionRun) keptLines() (map[string]claude.CallLine, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rewound || r.clientMarks {
		return nil, 0
	}
	return claude.NewestLines(r.lines, claude.LinesMost), r.lineSeq
}

// inherit makes the call lines of the saved session r goes on from
// (seq its run's count of them) r's own, as older than any r noted
// itself: a request that answers a call the session's run made, a
// /compact after a restart, is cut off r's session at its line (branch)
// once r has answered a turn too. r.mu held.
func (r *subscriptionRun) inherit(lines map[string]claude.CallLine, seq int) {
	if len(lines) == 0 {
		return
	}
	own := r.lines
	r.lines = make(map[string]claude.CallLine, len(lines)+len(own))
	maps.Copy(r.lines, lines)
	for id, l := range own {
		l.Seq += seq
		r.lines[id] = l
	}
	r.lineSeq += seq
	r.parkedSeq += seq
}

// shelve keeps run's session, when it has one, for its conversation's
// next turn (b.mu held). The file is the shelf's from here: the run, let
// go, leaves it.
func (b *subscriptionBridge) shelve(run *subscriptionRun, oneOff bool) {
	run.mu.Lock()
	sid, sessions, rewound, replied, tools := run.sessionID, run.sessions, run.rewound, run.replied, maps.Clone(run.tools)
	run.mu.Unlock()
	if sid == "" || len(sessions) == 0 || rewound && !replied || run.idleKey == "" {
		return
	}
	key := run.idleKey
	s := &claude.SavedSession{Session: sid, Sessions: sessions, Owner: run.owned(), Conv: run.convKey, Key: key, Behind: run.behindKey, Loose: run.loose, Tools: tools, At: run.idleAt, CachePrefix: run.cachePrefix, Appended: run.appended, Lean: run.lean, OneOff: oneOff}
	s.Lines, s.LineSeq = run.keptLines()
	if run.tui {
		s.BehindLine, s.BehindMsg = run.behindLine, run.behindMsg
	} else {
		s.BehindTurn = run.behindTurn
	}
	if old := b.shelf[key]; old != nil {
		go old.Discard()
	}
	b.shelf[key] = s
	run.mu.Lock()
	run.shelved = true
	run.mu.Unlock()
	b.shelfTimer(s)
	b.trimShelf()
}

// shelveStopped keeps a run that ended in its turn, or is parked on the
// client's tool results, as the gateway stops. A normal turn is not one:
// the run remains live and its session goes when it ends.
func (b *subscriptionBridge) shelveStopped(run *subscriptionRun, at time.Time, parked bool) {
	run.mu.Lock()
	if run.shelved || run.clientMarks || run.rewound || run.handed ||
		(parked && (run.closed || run.parkedAt.IsZero() || run.idleKey != "")) {
		run.mu.Unlock()
		return
	}
	sid, sessions := run.sessionID, slices.Clone(run.sessions)
	conv, backKey, backLine, backMsg := run.convKey, run.backKey, run.backLine, run.backMsg
	told, started := run.told, run.started
	tui, appended, lean, prefix := run.tui, run.appended, run.lean, run.cachePrefix
	tools := maps.Clone(run.tools)
	lines, seq := claude.NewestLines(run.lines, claude.LinesMost), run.lineSeq
	run.mu.Unlock()
	if sid == "" || len(sessions) == 0 || (len(lines) == 0 && backLine == "" && backMsg == "") || run.token == "" {
		return
	}
	key := "run:" + run.token
	if old := b.shelf[key]; old != nil {
		go old.Discard()
	}
	s := &claude.SavedSession{Session: sid, Sessions: sessions, Owner: run.owned(), Conv: conv, Key: key,
		BackKey: backKey, BackLine: backLine, BackMsg: backMsg, Told: told, Started: started,
		Tools: tools, At: at, TUI: tui, Appended: appended, CachePrefix: prefix, Lean: lean}
	s.Lines, s.LineSeq = lines, seq
	b.shelf[key] = s
	run.mu.Lock()
	run.shelved = true
	run.mu.Unlock()
	b.shelfTimer(s)
}

// shelfTimer lets s go from the shelf once it has waited as long as it
// may (expires), b.mu held or not.
func (b *subscriptionBridge) shelfTimer(s *claude.SavedSession) {
	key := s.Key
	s.Timer = time.AfterFunc(max(time.Until(s.Expires()), 0), func() {
		b.mu.Lock()
		if b.shelf[key] == s {
			delete(b.shelf, key)
		}
		b.mu.Unlock()
		s.Discard()
	})
}

// trimShelf lets the longest waiting go while the shelf holds more than
// claude.ShelfMost, or more than claude.OneOffShelfMost one-off asks'
// sessions: theirs first (b.mu held).
func (b *subscriptionBridge) trimShelf() {
	for {
		oneOffs := 0
		for _, e := range b.shelf {
			if e.OneOff {
				oneOffs++
			}
		}
		if len(b.shelf) <= claude.ShelfMost && oneOffs <= claude.OneOffShelfMost {
			return
		}
		var oldKey string
		var oldest *claude.SavedSession
		for k, e := range b.shelf {
			if oneOffs > 0 && !e.OneOff {
				continue
			}
			if oldest == nil || e.At.Before(oldest.At) {
				oldKey, oldest = k, e
			}
		}
		delete(b.shelf, oldKey)
		go oldest.Discard()
	}
}

// unshelve takes the saved session a request's conversation goes on
// from, if there is one: its next turn, asked of the account, model and
// settings it had.
func (b *subscriptionBridge) unshelve(req *Request, owner string) *claude.SavedSession {
	key, since := nextTurn(req, owner)
	if key == "" {
		return nil
	}
	b.mu.Lock()
	s, behind := b.shelf[key], false
	if s == nil {
		b.mu.Unlock()
		b.loadShelf() // what a gateway that ended left (#6292)
		b.mu.Lock()
		s = b.shelf[key]
	}
	if s == nil {
		if k, messages := b.waitingPrefix(req, owner); k != "" {
			if saved := b.shelf[k]; saved != nil {
				key, since, s = k, messages, saved
			}
		}
	}
	if s == nil {
		// rewritten (resume); its Claude Code is told the tools the
		// client offers now, and the session keeps the calls made of
		// those it had
		if _, saved := b.rewritten(req, owner); saved != nil && claude.ToolsCover(req.Tools, saved.Tools) {
			s, key = saved, saved.Key
			log.Printf("claude: a conversation whose last turn the client rewrote goes on from its saved session")
		}
	}
	if s == nil {
		// the run went on with a side question after the conversation's
		// last turn — a prompt suggestion — and its session is shelved
		// where that turn put it, not where the conversation's own next
		// turn comes by (#4914)
		for _, e := range b.shelf {
			if e.Behind == key && (e.BehindTurn != "" || e.BehindLine != "" || e.BehindMsg != "") && (s == nil || e.At.After(s.At)) {
				s = e
			}
		}
		if s != nil {
			key, behind = s.Key, true
			log.Printf("claude: a conversation whose run answered a side question since goes on from its saved session, cut before the side question")
		}
	}
	delete(b.shelf, key)
	if s != nil {
		if b.resuming == nil {
			b.resuming = make(map[*claude.SavedSession]bool)
		}
		b.resuming[s] = true
	}
	b.mu.Unlock()
	if s == nil {
		return nil
	}
	s.Timer.Stop()
	if !s.CachePrefix.Accepts(req.cacheTail()) {
		b.resumed(s)
		s.Discard()
		return nil
	}
	if behind && !s.CutBehind() {
		b.resumed(s)
		s.Discard()
		return nil
	}
	s.Since = since
	return s
}

// noteLines keeps where in the run's session a line calling the client's
// tools ids was written: uuid, as Claude Code's output tells it. Claude
// Code's own lines (<synthetic>) are no reply's.
// msg is the line's message id, when it wasn't streamed (replyBegun says so).
func (r *subscriptionRun) noteLines(uuid, model, msg string, ids []string) {
	if uuid == "" || model == "<synthetic>" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastLine = uuid
	if msg != "" {
		r.lastMsg = msg
	}
	if len(ids) == 0 {
		return
	}
	if r.lines == nil {
		r.lines = map[string]claude.CallLine{}
	}
	r.lineSeq++
	for _, id := range ids {
		// the conversation its reply answered, kept as the run parked on
		// the call before its line was read (park)
		r.lines[id] = claude.CallLine{UUID: uuid, Seq: r.lineSeq, Told: r.lines[id].Told}
	}
	if len(r.lines) > claude.LinesMost {
		for id, l := range r.lines {
			if l.Seq <= r.lineSeq-claude.LinesMost/2 {
				delete(r.lines, id)
			}
		}
	}
}
