package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/ir"
)

// claimResume holds a tool-result handoff across its context update and reply.
func (r *subscriptionRun) claimResume() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.resuming || r.segment != nil {
		return false
	}
	r.resuming = true
	return true
}

// released gives up a claimed handoff whose request turned out to carry
// another conversation's rewrite of the run's: the run goes on waiting for
// the results of the client that has not rewritten anything, claude.ParkLongest
// more, as a run whose caller stopped does (#2933).
func (r *subscriptionRun) released() {
	r.mu.Lock()
	r.resuming = false
	r.mu.Unlock()
	if r.timer != nil {
		r.endIn(claude.ParkLongest)
	}
}

// resume hands a conversation's next turn to the run that had its last
// one, when one is waiting: the user's messages since, and nothing else.
func (b *subscriptionBridge) resume(req *Request, owner string) (*subscriptionRun, <-chan ir.Event) {
	key, since := nextTurn(req, owner)
	if key == "" {
		return nil, nil
	}
	b.mu.Lock()
	run := b.idle[key]
	back, at, atMsg := "", "", "" // the turn the run is taken back from first, the line before it and its reply
	if run == nil {
		// the run went on with a turn this one doesn't follow: Claude
		// Code's side question, asked as the conversation so far and a
		// message more (#1638). It goes back to before that turn.
		for _, r := range b.idle {
			if r.behindKey == key && r.behindTurn != "" {
				run, back, at, atMsg = r, r.behindTurn, r.behindLine, r.behindMsg
				break
			}
		}
	}
	if run == nil {
		if k, messages := b.waitingPrefix(req, owner); k != "" {
			if r := b.idle[k]; r != nil {
				key, since, run = k, messages, r
			}
		}
	}
	if run == nil {
		// the client sent the conversation back rewritten (#912): the
		// run is its own when nothing else could be, and its agent was
		// told every tool the client offers now
		if r, _ := b.rewritten(req, owner); r != nil && r.offers(req.Tools) && !r.asideOf(req) {
			run = r
			log.Printf("claude: a conversation whose last turn the client rewrote goes on in its run")
		}
	}
	if run != nil {
		delete(b.idle, run.idleKey)
		run.idleKey = ""
		run.behindKey, run.behindTurn, run.behindLine, run.behindMsg = "", "", "", ""
	}
	b.mu.Unlock()
	if run == nil {
		return nil, nil
	}
	if !run.tui && wantTUI(req) {
		if !run.keepsPrint() {
			// a -p run from before the interactive mode was turned on goes
			// on with no turn more
			run.abortFor("Claude Code's interactive mode is on, and this run is -p")
			return nil, nil
		}
		// a -p run started for a message the interactive mode didn't
		// take goes on with its conversation's turns, its cache read
		asUnpasted(req)
		log.Printf("claude: the conversation's next turn goes on in its claude -p run, started for a message the interactive mode didn't take")
	}
	req.clientCache.Selected(false)
	if run.tui && back != "" && claude.URLImages(since) == 0 {
		// the interactive mode can't be taken back: a run of its own goes
		// on from a copy of the session cut before the side question, as
		// a branch does, told only the turn. Let go, a new Claude Code was
		// told the whole conversation each turn Claude Code asked its
		// prompt suggestion after (bbfatx on X).
		req.branch = run.branchAt(at, atMsg, owner, since)
	}
	if run.tui && (back != "" || claude.URLImages(since) > 0 || req.unpasted && claude.CountImages(since) > 0) {
		// the interactive mode can't be taken back, nor pasted an image
		// it has no bytes of, nor one of a turn that runs as -p for
		// images (asUnpasted): this machine's didn't take one within
		// claude.UnpastedFor, and there the turn failed, never asked again as
		// -p, as it is marked unpasted (redoable) (#6814). A turn of
		// text alone goes on.
		run.abortFor("the interactive Claude Code can't go on with this turn")
		return nil, nil
	}
	if back != "" {
		if err := run.rewind(back); err != nil {
			log.Printf("claude: a run that went on with a side question could not be taken back to the conversation's turn, let go: %v", err)
			run.abortFor("it could not be taken back from a side question: " + err.Error())
			return nil, nil
		}
		// its session file may not say so: it isn't shelved until the run
		// answers a whole turn (shelve)
		run.mu.Lock()
		run.rewound, run.replied = true, false
		run.mu.Unlock()
		log.Printf("claude: the conversation's next turn goes on in its run, taken back from the side question it answered since")
	}
	if slices.ContainsFunc(since[len(since)-1].Parts, func(p ir.Part) bool { return p.Kind == ir.ToolResult }) {
		// said after the "no run waiting" line it follows: the run took
		// the turn back when the client went away (letGo), and is told it
		// again from its user message, not the whole conversation
		log.Printf("claude: a turn taken back goes on in its run, told again from its user message (%d messages)", len(since))
	}
	// a run still taking back the turn the client gave up on (letGo) is
	// waited for: it goes on from before that turn, or ended
	run.mu.Lock()
	rewinding := run.rewinding
	run.mu.Unlock()
	if rewinding != nil {
		<-rewinding
	}
	if err := run.setSafeguards(req); err != nil {
		run.abortFor("its safeguards could not be set for the next turn: " + err.Error())
		return nil, nil
	}
	// the message's id is the turn's, to rewind to if the client gives up
	// on it
	turn := newUUID()
	line, _ := json.Marshal(map[string]any{"type": "user", "uuid": turn, "message": map[string]any{"role": "user", "content": renderClaudeTurn(since, req.Tools)}})
	run.mu.Lock()
	if run.closed {
		run.mu.Unlock()
		return nil, nil
	}
	ch := make(chan ir.Event, 64)
	run.segment = ch
	run.active = time.Now()
	run.turnUUID, run.backKey, run.backLine, run.backMsg = turn, key, run.lastLine, run.lastMsg
	if back == "" && (run.lastLine != "" || run.lastMsg != "") {
		// kept past the turn: a fork of the conversation at its last
		// reply, or a turn sent in place of this one, comes after the run
		// went on, and branches off its session here (turnBranch). A run
		// taken back from a side question has lines past the turn's start
		// (back), and keeps none.
		run.turns = append(run.turns, turnStart{key: key, line: run.lastLine, msg: run.lastMsg})
		if len(run.turns) > turnsMost {
			run.turns = slices.Delete(run.turns, 0, len(run.turns)-turnsMost)
		}
	}
	run.fromLen, run.fromKey = 0, "" // it answered a turn since it started: its lines say where the conversation stood
	run.allowed = allowedTools(req)
	run.mu.Unlock()
	run.endIn(claude.RunTimeout)
	// a turn the router picked another effort for (#502) goes on in the
	// same Claude Code, told the level first: it asks the next turn at it
	// in output_config alone, the conversation it wrote to the cache
	// untouched, where a run started anew is told it in one message, a
	// prefix the cache has never seen
	if req.Effort != run.effort {
		if run.tui {
			if err := run.setTUIEffort(req.Effort); err != nil {
				run.abortFor(err.Error())
				return nil, nil
			}
		} else if err := run.setEffort(req.Effort); err != nil {
			run.abortFor("it could not be told the next turn's effort: " + err.Error())
			return nil, nil
		}
	}
	// told before the turn, as its rate_limit_event may come before
	// resume returns (#9148)
	if req.runTold != nil {
		req.runTold(run)
	}
	if err := run.tell(line); err != nil {
		run.abortFor("it could not be told the next turn: " + err.Error())
		return nil, nil
	}
	return run, ch
}

// nextTurn is the conversation a request goes on from, after its last
// reply (turnKey), and the messages since; "" when it isn't a new turn
// after a reply: a first one, or tool results for a call made before it.
// A reply that ends a turn calls no tool, so the calls after it, and their
// results, are the client's own: an agent's framework that ran a tool
// itself after the reply and put it in the conversation as a call and its
// result (Pi Team Bright's team_sync). They go to the run as the rest of
// what was said since, where a run started anew would be told the whole
// conversation in one message, a prefix the cache has never seen.
func nextTurn(req *Request, owner string) (string, []ir.Message) {
	msgs := req.Messages
	if len(msgs) == 0 || msgs[len(msgs)-1].Role == "assistant" {
		return "", nil
	}
	j := len(msgs) - 1
	for j >= 0 && (msgs[j].Role != "assistant" || claude.CallsTool(msgs[j])) {
		j--
	}
	if j < 0 {
		return "", nil
	}
	since := msgs[j+1:]
	if !claude.SelfContainedCalls(since) {
		return "", nil
	}
	return turnKey(owner, req, msgs[:j+1]), since
}

// pastLocalReply is nextTurn with Claude Code's local replies passed
// over: the conversation up to the last reply the upstream gave, and the
// messages since, Claude Code's own and any cancelled user message among
// them (#3808). "" when there is none to pass, or the turn isn't new.
func pastLocalReply(req *Request, owner string) (string, []ir.Message) {
	msgs := req.Messages
	if len(msgs) == 0 || msgs[len(msgs)-1].Role == "assistant" {
		return "", nil
	}
	j, passed := len(msgs)-1, false
	for j >= 0 && (msgs[j].Role != "assistant" || claude.CallsTool(msgs[j]) || claude.LocalResumeReply(msgs[j])) {
		passed = passed || claude.LocalResumeReply(msgs[j])
		j--
	}
	if j < 0 || !passed || !claude.SelfContainedCalls(msgs[j+1:]) {
		return "", nil
	}
	return turnKey(owner, req, msgs[:j+1]), msgs[j+1:]
}

// waitingPrefix is pastLocalReply when a run waits there, or a session is
// shelved there (b.mu held): a cancelled turn, or Claude Code's native
// resume, adds "No response requested." to the conversation as an
// assistant message the upstream never sent (<synthetic> in its
// transcript; Messages carries only its role and words), so nextTurn's
// key, taken after it, is no run's. The key is turnKey's still: the
// account, model, settings, system prompt, tools and every message up to
// the upstream's reply are the run's own.
func (b *subscriptionBridge) waitingPrefix(req *Request, owner string) (string, []ir.Message) {
	key, since := pastLocalReply(req, owner)
	if key == "" || b.idle[key] == nil && b.shelf[key] == nil {
		return "", nil
	}
	return key, since
}

// turnFrom is the turn of req a run took at key, the conversation it
// waited at: nextTurn's, or one past Claude Code's local reply
// (waitingPrefix). A run refused for the limit, or a turn sent again, is
// cut back to before the turn it took, the cancelled user message in it
// (keepForReset, retryBranch); nextTurn's would leave that message out.
func turnFrom(req *Request, owner, key string) (string, []ir.Message) {
	k, since := nextTurn(req, owner)
	if k == "" || key == "" || k == key {
		return k, since
	}
	if pk, psince := pastLocalReply(req, owner); pk == key {
		return pk, psince
	}
	return k, since
}

// newLooseTurn is msgs, which end with a reply, as claude.LooseTurn keeps them
// (sealed) or a request has them. The message count isn't in the key:
// rewrote compares the turn's, which a client that took the images out of
// it changed (lostMedia), and the earlier turns' are in their hash.
func newLooseTurn(owner string, req *Request, msgs []ir.Message, sealed bool) *claude.LooseTurn {
	if len(msgs) == 0 {
		return nil
	}
	start := 0 // the last turn's first message
	for i := len(msgs) - 2; i >= 0; i-- {
		if msgs[i].Role == "assistant" && !claude.CallsTool(msgs[i]) {
			start = i + 1
			break
		}
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%t\x00%t\x00%s\x00%s\x00%t\x00%s", owner, req.Model, req.Effort != "", req.ThinkOff, req.ToolChoice, claude.WithoutBillingHeader(req.System), req.WebSearch, req.Format.AnswerSchema())
	cacheIdentity(h, req)
	settings := hex.EncodeToString(h.Sum(nil))
	fmt.Fprintf(h, "\x00%d", start)
	claude.HashMessages(h, msgs[:start], nil)
	l := &claude.LooseTurn{Key: hex.EncodeToString(h.Sum(nil)), Settings: settings, All: claude.HeardRuns(msgs, sealed)}
	words := claude.MessageWords(msgs)
	for i := start; i < len(msgs); i++ {
		tools := false
		for _, p := range msgs[i].Parts {
			tools = tools || p.Kind == ir.ToolCall || p.Kind == ir.ToolResult
		}
		l.Turn = append(l.Turn, claude.TurnWords{Role: msgs[i].Role, Words: words[i], Tools: tools})
	}
	return l
}

// rewritten finds the run, or the saved session, waiting at the
// conversation a request goes on from as its client rewrote it
// (claude.LooseTurn), when there is just one (b.mu held). Two that could be it
// are two conversations alike as far as their words go, and neither is
// taken: a run handed another's would answer from what the other was told.
func (b *subscriptionBridge) rewritten(req *Request, owner string) (*subscriptionRun, *claude.SavedSession) {
	key, since := nextTurn(req, owner)
	if key == "" {
		return nil, nil
	}
	l := newLooseTurn(owner, req, req.Messages[:len(req.Messages)-len(since)], false)
	if l == nil {
		return nil, nil
	}
	var run *subscriptionRun
	var saved *claude.SavedSession
	found := 0
	for _, r := range b.idle {
		if r.owned() == owner && r.loose != nil && r.loose.Rewrote(l) {
			run, found = r, found+1
		}
	}
	for _, s := range b.shelf {
		if s.Owner == owner && s.Loose != nil && s.Loose.Rewrote(l) {
			saved, found = s, found+1
		}
	}
	if found != 1 {
		if found > 1 {
			log.Printf("claude: %d conversations could be the one a rewritten turn goes on from; none is taken", found)
		}
		return nil, nil
	}
	return run, saved
}

// retire lets go of the runs left waiting at an earlier point of this
// conversation, which a new run now carries on: its turns since went to
// another model (switched to and back), so none of them comes back to
// those runs, each a Claude Code process kept claude.IdleLongest for nothing.
// An aside carries a conversation of tools nothing on, and retires none
// of its runs (aside).
func (b *subscriptionBridge) retire(owner string, req *Request) {
	keys := claude.ConversationKeys(owner, req.Messages)
	var drop []*subscriptionRun
	b.mu.Lock()
	for key, run := range b.idle {
		if run.owned() == owner && run.convKey != "" && slices.Contains(keys, run.convKey) && !run.asideOf(req) {
			delete(b.idle, key)
			run.idleKey = ""
			drop = append(drop, run)
		}
	}
	var gone []*claude.SavedSession
	for key, s := range b.shelf {
		if s.Owner == owner && s.Conv != "" && slices.Contains(keys, s.Conv) && !(aside(req) && len(s.Tools) > 0) {
			delete(b.shelf, key)
			gone = append(gone, s)
		}
	}
	b.mu.Unlock()
	for _, s := range gone {
		s.Discard()
	}
	for _, run := range drop {
		run.abortFor("its conversation was told to a new one")
	}
}

// supersede ends, or bounds, the runs waiting on tool calls whose
// conversation req carries on in run, the one started or resumed for it
// (Kling__Lab on X). A run left waiting on calls no client will answer
// holds a Claude Code that, in the interactive mode, moves a call to the
// background after 120s and goes on working for no one, writing its
// session, until claude.RunTimeout ends it: 30 to 80 minutes, in which the next
// run's model read its session as another one at the same work.
//
//   - Its client compacted the conversation: req names calls the run made
//     (its pending calls, the ones last answered in it, or those its
//     session has lines for) but begins with another message than the
//     conversation the run heard (opensWith), the client's summary. Its
//     results, if they come, are in this conversation, and the run is
//     ended now. A fork or a resumed session of Claude Code (#2933)
//     begins with its lead's own first message, and the run is left to
//     its claude.ParkLongest (released).
//   - The very turn the run answers is sent again (a sub-agent's Task a
//     client sent twice): the client may have given up on the first
//     answer, or asked two sub-agents the same thing. The run is not
//     ended, but waits claude.ParkLongest at most on its calls (resent), as one
//     whose caller stopped does, and goes on as before if its results
//     come.
func (b *subscriptionBridge) supersede(req *Request, run *subscriptionRun) {
	owner := run.owned()
	named := map[string]bool{}
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			switch {
			case p.Kind == ir.ToolCall && p.ID != "":
				named[p.ID] = true
			case p.Kind == ir.ToolResult && p.CallID != "":
				named[p.CallID] = true
			}
		}
	}
	want := claude.HistoryKey(req.Messages)
	b.mu.Lock()
	var runs []*subscriptionRun
	for _, r := range b.runs {
		// one kept for its conversation's next turn waits on no call
		if r != run && r.idleKey == "" && r.owned() == owner {
			runs = append(runs, r)
		}
	}
	b.mu.Unlock()
	for _, r := range runs {
		r.mu.Lock()
		waiting := !r.closed && !r.resuming && r.segment == nil && len(r.pending) > 0
		mine := false
		for id := range r.pending {
			mine = mine || named[id]
		}
		for _, id := range r.results {
			mine = mine || named[id]
		}
		for id := range r.lines {
			mine = mine || named[id]
		}
		again := !r.closed && r.told != "" && r.told == want
		if again {
			r.resent = true
		}
		long := r.timer != nil && time.Until(r.ends) > claude.ParkLongest
		r.mu.Unlock()
		switch {
		case waiting && mine && !r.opensWith(req.Messages):
			log.Printf("claude: Claude Code pid %d (%s) is let go while it waits on tool calls: its client compacted the conversation, which goes on in a new run", r.pid(), r.model)
			r.abortFor("its client compacted the conversation, which went on in a new run")
		case again && waiting && long:
			log.Printf("claude: Claude Code pid %d (%s) waits %s more at most on its tool calls: its turn was sent again, and goes on in another run", r.pid(), r.model, claude.ParkLongest)
			r.endIn(claude.ParkLongest)
		}
	}
}

// aside says req may call none of the client's tools: a tool_choice of
// none, or no tools.
func aside(req *Request) bool {
	return req.ToolChoice == "none" || len(req.Tools) == 0
}

// asideOf says req asks something of r's conversation that doesn't go on
// with it: r was told tools, and req may call none, as a client asks a
// title or a summary between a conversation's turns. It is not the
// conversation's next turn. Retired, or taken as the conversation
// rewritten (claude.LooseTurn has no tools), the run the conversation waited in
// was gone or waited at the aside, so the next turn found no run, and a
// new Claude Code was told the whole conversation, writing it to the
// cache again (bbfatx on X).
func (r *subscriptionRun) asideOf(req *Request) bool {
	if !aside(req) {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.tools) > 0
}

// ended is told how a turn's reply went. A run whose reply was whole and
// asked for nothing more waits for the conversation's next turn; one that
// failed, was cut short or went unheard is let go, as is a one-off ask.
func (r *subscriptionRun) ended(req *Request, said, stop string, ok bool) {
	// the turn's reply is over: nothing after it is taken back to before
	// it (letGo). A reply that calls tools hasn't ended the turn: the
	// client's results go on with it, and a client that goes away during
	// what the run says to them takes back the whole turn, its user
	// message on, as it would before its first call (#1365). Ended there,
	// the client's next request, its results sent again or the next turn,
	// found no run and a new one was told the whole conversation.
	r.mu.Lock()
	turn, back, backLine, backMsg := r.turnUUID, r.backKey, r.backLine, r.backMsg
	if !ok || stop != "tool" {
		r.turnUUID, r.backKey, r.backLine, r.backMsg = "", "", "", ""
	}
	if ok && stop == "stop" {
		r.replied = true
	}
	r.mu.Unlock()
	switch {
	case !ok:
		// the caller has no whole reply, so no tool calls to answer
		r.abortFor("its reply failed or was cut short")
		return
	case stop == "tool":
		r.park()
		return // it waits on its tool calls
	case r.stdin == nil:
		return // it ends by itself
	case stop != "stop":
		r.abortFor("its reply ended as " + stop)
		return
	case len(req.Tools) == 0 && !hasReply(req.Messages):
		// a one-off ask — an agent's title or topic, the router's
		// classifier, Claude Code's auto mode classifier with its
		// transcript in several user messages (#250) — has no next turn:
		// kept, it would be a Claude Code process idle for claude.IdleLongest,
		// several at once, pushing out the conversations' own. Its
		// session is kept (shelveOneOff): a conversation whose client
		// offers no tools begins as one, and its next turn resumes it
		r.nameOwner()
		_, key, conv := r.turnAfter(req, said)
		if r.bridge != nil {
			r.bridge.shelveOneOff(r, key, conv)
		}
		r.abort()
		return
	}
	// kept under the name the next turn comes by: a run that began on
	// Claude Code's own sign-in before it had one has named it since
	r.nameOwner()
	msgs, key, conv := r.turnAfter(req, said)
	keys := claude.ConversationKeys(r.owned(), msgs)
	loose := newLooseTurn(r.owned(), req, msgs, true)
	r.bridge.mu.Lock()
	r.loose = loose
	// the conversation before this turn, when the run was resumed for
	// it: a side question Claude Code asked of it is taken back from
	// there when the conversation's own next turn comes (resume)
	r.behindKey, r.behindTurn, r.behindLine, r.behindMsg = back, turn, backLine, backMsg
	// the boundary before conv's: the conversation as the client has it,
	// when this turn was a side question of it, whose exchange the
	// client's own next turn leaves out
	if n := len(keys); n > 1 {
		r.convPrev = keys[n-2]
	}
	r.bridge.mu.Unlock()
	if !r.bridge.keepIdle(r, key, conv) {
		return // it ended during its reply (#1667)
	}
	r.endIn(claude.IdleLongest)
	r.sizeUp(2, func(why string) { r.bridge.letGoOversized(r, key, why) })
}

// turnAfter is the conversation as req and the reply said leave it, and
// where its next turn comes by: turnKey of it, and the conversation
// whatever the model (convKey), "" when it has no reply.
func (r *subscriptionRun) turnAfter(req *Request, said string) (msgs []ir.Message, key, conv string) {
	reply := ir.Message{Role: "assistant", Parts: []ir.Part{{Kind: ir.Text, Text: said}}}
	msgs = append(req.Messages[:len(req.Messages):len(req.Messages)], reply)
	key = turnKey(r.owned(), req, msgs)
	if keys := claude.ConversationKeys(r.owned(), msgs); len(keys) > 0 {
		conv = keys[len(keys)-1]
	}
	return msgs, key, conv
}

// turnKey is what a conversation has been so far, for the run that had it
// to be found again: whom it runs as, the model, its settings and tools,
// and the messages' words, tool calls and results. Whitespace, thinking and
// how a reply is split into messages or text blocks are left out, as
// clients keep those differently. Its effort is not in it, only whether it asked for one (or
// turned thinking off, which its Claude Code was started with): a
// run is told another level as its turn starts (setEffort), where one
// started anew would write the whole conversation to the cache again (#502).
// Nor is the client's billing line, which renderClaudePrompt leaves out of
// what a run is told: its Claude Code changes fields in it every turn (cch,
// cc_prompt_id, cc_prev_req…), and with them in the key no turn found the
// run it went on from, so each started one anew (#1638).
func turnKey(owner string, req *Request, msgs []ir.Message) string {
	h := sha256.New()
	tools, _ := json.Marshal(req.Tools)
	fmt.Fprintf(h, "%s\x00%s\x00%t\x00%t\x00%s\x00%s\x00%s\x00%t\x00%s", owner, req.Model, req.Effort != "", req.ThinkOff, req.ToolChoice, claude.WithoutBillingHeader(req.System), tools, req.WebSearch, req.Format.AnswerSchema())
	cacheIdentity(h, req)
	claude.HashMessages(h, msgs, nil)
	return hex.EncodeToString(h.Sum(nil))
}

// heard keeps the conversation of the request the run now answers.
func (r *subscriptionRun) heard(msgs []ir.Message) {
	key, runs := claude.HistoryKey(msgs), claude.HeardRuns(msgs, true)
	opening := ""
	if len(msgs) > 0 {
		opening = claude.HistoryKey(msgs[:1])
	}
	r.mu.Lock()
	r.told, r.toldRuns, r.opening = key, runs, opening
	r.mu.Unlock()
}

// opensWith says msgs begin with the message the conversation the run
// last heard began with, or that the run heard none.
func (r *subscriptionRun) opensWith(msgs []ir.Message) bool {
	r.mu.Lock()
	opening := r.opening
	r.mu.Unlock()
	return opening == "" || len(msgs) > 0 && claude.HistoryKey(msgs[:1]) == opening
}

// follows says msgs go on from the conversation the run last heard: that
// one whole, then the reply and what came since. A client that rewrote it
// meanwhile — Pi compacting between a tool call and its result, a rewind —
// sends another, while the run's agent still holds the one it was told.
// One whose client only took the images out of it (lostMedia, #1382), or
// put back those it took out before (claude.MediaMoved), goes on: the run's
// agent holds them, and nothing else changed.
func (r *subscriptionRun) follows(msgs []ir.Message) bool {
	r.mu.Lock()
	told, runs := r.told, r.toldRuns
	r.mu.Unlock()
	if told == "" {
		return true // a run made in a test may have heard none
	}
	h := sha256.New()
	found := false
	claude.HashMessages(h, msgs, func(int) {
		found = found || hex.EncodeToString(h.Sum(nil)) == told
	})
	if !found && runs != nil && claude.MediaMoved(runs, claude.HeardRuns(msgs, false)) {
		log.Printf("claude: tool results go on in their run, the images before them taken out or sent again by the client")
		return true
	}
	return found
}
