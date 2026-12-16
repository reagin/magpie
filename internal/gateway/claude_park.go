package gateway

import (
	"log"
	"slices"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
)

// letGo is told the client went away mid-reply (#780). A turn resumed in
// a run kept for it is taken back: Claude Code is told to rewind to the
// turn's message, which stops the reply and leaves its conversation as it
// was before the turn, and the run waits there again, for the client's
// resend to go on from the prefix it cached. That holds in the reply to
// the turn's tool results too (#1365): the turn is taken back whole, its
// tool rounds with it, and the client's next request is told the turn
// since its user message, not the whole conversation. Any other run — one
// started for the turn, one with a tool call in the client's hands, one
// whose Claude Code refuses or doesn't answer — is ended, as before.
func (r *subscriptionRun) letGo() {
	r.mu.Lock()
	turn, back := r.turnUUID, r.backKey
	// the interactive mode (claudeTUI) can't be taken back
	can := !r.closed && !r.tui && r.stdin != nil && r.bridge != nil && r.timer != nil &&
		turn != "" && back != "" && len(r.pending) == 0 && r.rewinding == nil
	done := make(chan struct{})
	if can {
		r.rewinding = done
		r.turnUUID, r.backKey = "", "" // once a turn
		r.rewound, r.replied = true, false
	}
	r.mu.Unlock()
	if !can {
		r.abortFor("the client went away during a turn it can't take back")
		return
	}
	// what the turn asked of magpie itself is for no one now
	r.endSideCalls()
	defer func() {
		r.mu.Lock()
		r.rewinding = nil
		r.mu.Unlock()
		close(done)
	}()
	// the reply goes to no one from here: what Claude Code says as it
	// stops (an interrupted result) is read past
	r.endSegment()
	// found at once by a resend, which waits for the rewind (resume)
	if !r.bridge.keepIdle(r, back, "") {
		return // it ended since (#1667): there is nothing to take back
	}
	if err := r.rewind(turn); err != nil {
		log.Printf("claude: a turn the client gave up on could not be taken back, its run let go: %v", err)
		r.abortFor("a turn the client gave up on could not be taken back: " + err.Error())
		return
	}
	r.mu.Lock()
	r.asked, r.shown, r.parkedAt = nil, nil, time.Time{}
	clear(r.early)
	r.mu.Unlock()
	r.endIn(claude.IdleLongest)
	log.Printf("claude: the turn the client gave up on was taken back; its run waits for the conversation's next turn")
}

// park leaves the run waiting on its reply's tool calls: claude.ParkLongest for
// a run started anew for each turn, claude.FinalGrace when they end the caller's
// turn, and among the claude.ParkedMost longest waiting otherwise.
func (r *subscriptionRun) park() {
	r.mu.Lock()
	final := len(r.asked) > 0
	for _, name := range r.asked {
		final = final && claude.FinalTools[name]
	}
	now := time.Now()
	r.parkedAt = now
	// the calls just made answer the conversation the run last heard
	for id, l := range r.lines {
		if l.Seq > r.parkedSeq && l.Told == "" {
			l.Told = r.told
			r.lines[id] = l
		}
	}
	// The interactive mode streams a reply first and its session lines
	// come after, read from the file Claude Code writes (118 to 162ms
	// after the call), so the run parks before it has the line of a call
	// it made. The calls the client was shown are this reply's: they
	// answer the conversation heard now, whenever their line comes
	// (noteLines keeps it). Before, the line came with no conversation
	// and the next park gave it the next request's, so no request that
	// answered those calls after another did matched it (branch): Claude
	// Code's AgentSummary, asking its sub-agent's progress with the
	// results the sub-agent's own next turn had taken, and a fork's
	// directive were told the whole conversation by a new Claude Code,
	// pasted as one text, and read only the tools and system prompt from
	// the cache, 6% of 169k twice in 35s (kay20475 on X).
	if r.lines == nil {
		r.lines = map[string]claude.CallLine{}
	}
	for _, c := range r.shown {
		if l := r.lines[c.ID]; l.Told == "" {
			if l.UUID == "" {
				l.Seq = r.lineSeq // aged as a line noted now (claude.LinesMost)
			}
			l.Told = r.told
			r.lines[c.ID] = l
		}
	}
	r.parkedSeq = r.lineSeq
	resent := r.resent
	r.mu.Unlock()
	switch {
	case r.timer == nil:
		return
	case final:
		r.endIn(claude.FinalGrace)
		return
	case r.stdin == nil:
		r.endIn(claude.ParkLongest)
		return
	case resent:
		// its turn was sent again: its client may have given up on it
		r.endIn(claude.ParkLongest)
	}
	r.sizeUp(3, func(why string) {
		// let go only where it waits still: results that came meanwhile
		// have it under way again, and it is read once that turn is over
		r.mu.Lock()
		still := !r.closed && r.parkedAt.Equal(now)
		r.mu.Unlock()
		if !still {
			return
		}
		log.Printf("claude: Claude Code pid %d (%s) is let go while it waits on tool calls: %s; their results go to a new one told the whole conversation", r.pid(), r.model, why)
		r.abortFor(why)
	})
	b := r.bridge
	if b == nil {
		return
	}
	type waiting struct {
		run *subscriptionRun
		at  time.Time
	}
	var parked []waiting
	b.mu.Lock()
	for _, run := range b.runs {
		run.mu.Lock()
		at, closed := run.parkedAt, run.closed
		run.mu.Unlock()
		if !closed && !at.IsZero() && now.Sub(at) >= claude.ParkLongest {
			parked = append(parked, waiting{run, at})
		}
	}
	b.mu.Unlock()
	if len(parked) <= claude.ParkedMost {
		return
	}
	slices.SortFunc(parked, func(a, b waiting) int { return a.at.Compare(b.at) })
	for _, w := range parked[:len(parked)-claude.ParkedMost] {
		w.run.abort()
	}
}

// runTTLFor is how long a bridge run started for req keeps its prompt
// cache:
//   - five minutes when FORCE_PROMPT_CACHING_5M says so, as Claude Code
//     itself would;
//   - an hour when the request's marks name it: its client picked it;
//   - the pick of the user of the computer the request's Claude Code runs
//     on (pickedTTL: this one's, or what the magpie it came through
//     named), and with none picked this computer's or an hour, as Claude
//     Code keeps it on a subscription. Claude Code marks five minutes with
//     no ttl, picked or as its default off a subscription, so its marks
//     can't say which (linkaww: a 5m pick, relayed side calls an hour's;
//     nothing picked, every relayed write five minutes');
//   - else what the marks ask for, five minutes for a mark with no ttl (a
//     remote magpie's relay was given the hour of its own setting, never
//     the Mac's, Linka); only Claude Code's: another client's marks that
//     name no ttl pick nothing (bareMarksNoPick, #8260);
//   - else, for a request with no marks, this computer's pick, else five
//     minutes when Claude Code last said the account is spending overage,
//     else an hour (claude.RunTTLFor).
func runTTLFor(req *Request, env []string) string {
	return runTTLForAccount(req, env, "")
}

// runTTLForAccount is runTTLFor where user is the account the run uses, ""
// when unknown.
func runTTLForAccount(req *Request, env []string, user string) string {
	if claude.Forced5m(env) {
		return "5m"
	}
	if req != nil {
		if req.askedTTL == "1h" {
			return "1h"
		}
		switch req.pickedTTL {
		case "5m", "1h":
			return req.pickedTTL
		case "default":
			return claude.RunTTLFor(user, env)
		}
		if req.askedTTL != "" {
			return req.askedTTL
		}
	}
	return claude.RunTTLFor(user, env)
}

// endIn has the run let go in d unless something comes for it first.
func (r *subscriptionRun) endIn(d time.Duration) {
	r.mu.Lock()
	r.ends = time.Now().Add(d)
	r.mu.Unlock()
	r.timer.Reset(d)
}
