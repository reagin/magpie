package gateway

import (
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/ir"
)

func (r *subscriptionRun) finish() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	r.resuming = false
	if r.timer != nil {
		r.timer.Stop()
	}
	pending := r.pending
	r.pending = map[string]chan claude.MCPToolResult{}
	controls := r.controls
	r.controls = nil
	ch := r.segment
	r.segment = nil
	r.mu.Unlock()
	for _, waiter := range pending {
		close(waiter)
	}
	for _, waiter := range controls {
		close(waiter)
	}
	r.endSideCalls()
	if ch != nil {
		r.closeSegment(ch)
	}
	if r.bridge != nil { // a run made in a test may have none
		r.bridge.removeRun(r)
	}
}

// whyEnded says how the run's Claude Code ended, or that magpie ended it,
// and the last it wrote to stderr.
func (r *subscriptionRun) whyEnded() error {
	return r.endedBefore("read its input")
}

// saidOnEnd is whether the run, ended, wrote words on its stderr, read to
// its end: its output may end before its stderr is read.
func (r *subscriptionRun) saidOnEnd(words string) bool {
	read := make(chan struct{})
	go func() {
		r.reading.Wait()
		close(read)
	}()
	select {
	case <-read:
	case <-time.After(2 * time.Second):
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Contains(r.stderr.String(), words)
}

// endedBefore is whyEnded for a run that ended before it did what: its
// exit status (once Wait has it) and its stderr's tail.
func (r *subscriptionRun) endedBefore(what string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	why := "exited before it " + what
	if r.killed {
		why = "was ended by magpie before it " + what
	} else if r.exit != nil {
		why += " (" + r.exit.Error() + ")"
	}
	said := strings.TrimSpace(claude.Unscreened(r.stderr.String()))
	if at := claude.CLISchemaWords.FindStringIndex(said); at != nil {
		// its words from the flag on, which a long list of Ajv's
		// errors after them would push out of the tail
		said = said[at[0]:]
		if len(said) > 300 {
			said = strings.ToValidUTF8(said[:300], "") + "…"
		}
		return &claude.CLISchemaRefused{Msg: why + ": " + said}
	}
	if said != "" {
		why += ": " + claude.ClipTail(said, 300)
	}
	return errors.New(why)
}

// schemaEnded is the error of a run whose Claude Code took its input and
// then ended over its --json-schema, nil for any other end: it checks the
// schema while it starts, and its input may be taken before it gets to
// it, so the turn told it heard no answer, and was "ended without an
// answer", a 502 asked again.
func (r *subscriptionRun) schemaEnded() error {
	r.mu.Lock()
	killed, said := r.killed, r.stderr.String()
	r.mu.Unlock()
	if killed || !claude.CLISchemaWords.MatchString(said) {
		return nil
	}
	return r.endedBefore("answered")
}

// drain waits for what Claude Code wrote to be read, so its last lines
// reach the client before the run ends, then closes its pipes.
func (r *subscriptionRun) drain() {
	read := make(chan struct{})
	go func() {
		r.reading.Wait()
		close(read)
	}()
	select {
	case <-read:
	case <-time.After(claude.OutputDrain):
	}
	for _, f := range r.outputs {
		_ = f.Close()
	}
}

// abort ends the run: Claude Code is asked to end (proc.Tree.Stop) and its
// tree killed if it hasn't within claude.StopGrace. The run counts as ended at
// once. The channel closes once the tree is.
func (r *subscriptionRun) abort() <-chan struct{} {
	r.mu.Lock()
	t := r.tree
	if t != nil && r.exited != nil {
		select {
		case <-r.exited:
		default:
			if !r.killed && r.room != nil {
				// asks waiting for room count it as ending
				r.roomLeft = true
				claudeRoom.leave()
			}
			r.killed = true
		}
	}
	r.mu.Unlock()
	var stopped <-chan struct{} = claude.ClosedChan
	if t != nil {
		stopped = t.Stop(claude.StopGrace)
	}
	r.finish()
	return stopped
}

// abortFor is abort, why kept for the log of a turn that finds the run
// gone (whyNoRun); the first reason given is the one kept.
func (r *subscriptionRun) abortFor(why string) {
	r.mu.Lock()
	if r.endWhy == "" && !r.closed {
		r.endWhy = why
	}
	r.mu.Unlock()
	r.abort()
}

// abortAll ends every run, as the gateway stops: they are no terminal's
// to be interrupted with it.
func (b *subscriptionBridge) abortAll() {
	b.keepShelf() // the next gateway resumes what waits for a next turn (#6292)
	// the sessions of runs that ended go unless keepShelf wrote them to
	// the shelf (#8522), and those ending now aren't kept
	b.dropAllEnded()
	b.mu.Lock()
	runs := make([]*subscriptionRun, 0, len(b.runs))
	for _, run := range b.runs {
		runs = append(runs, run)
	}
	b.mu.Unlock()
	// each asked at once, then waited for: a Claude Code magpie exits
	// under is not left to be killed by no one
	stops := make([]<-chan struct{}, 0, len(runs))
	for _, run := range runs {
		stops = append(stops, run.abort())
	}
	for _, s := range stops {
		<-s
	}
}

// whyLost is why the run ended, for the log of its conversation's next
// turn: the reason magpie gave (abortFor), or how its Claude Code exited.
func (r *subscriptionRun) whyLost() string {
	r.mu.Lock()
	why, killed, exit := r.endWhy, r.killed, r.exit
	r.mu.Unlock()
	switch {
	case why != "":
		return why
	case killed:
		return "magpie ended it"
	case exit != nil:
		return "its Claude Code exited (" + exit.Error() + ")"
	}
	return "its Claude Code exited"
}

func (b *subscriptionBridge) removeRun(run *subscriptionRun) {
	dropCallback(run.token)
	why := run.whyLost()
	run.mu.Lock()
	results := slices.Clone(run.results)
	run.mu.Unlock()
	lost := claude.LostRun{At: time.Now(), Why: why}
	keep := run.keepable()
	b.mu.Lock()
	if b.lost == nil {
		b.lost, b.lostCalls = map[string]claude.LostRun{}, map[string]claude.LostRun{}
	}
	if run.convKey != "" {
		claude.KeepLost(b.lost, run.convKey, lost, claude.LostMost)
	}
	if run.convPrev != "" && run.convPrev != run.convKey {
		claude.KeepLost(b.lost, run.convPrev, lost, claude.LostMost)
	}
	for _, id := range results {
		claude.KeepLost(b.lostCalls, id, lost, 4*claude.LostMost)
	}
	delete(b.runs, run.token)
	if run.idleKey != "" && b.idle[run.idleKey] == run {
		delete(b.idle, run.idleKey)
	}
	for id, owner := range b.calls {
		if owner == run {
			delete(b.calls, id)
			claude.KeepLost(b.lostCalls, id, lost, 4*claude.LostMost)
		}
	}
	// kept as it leaves the runs, so a request between finds it in one
	var drop []*subscriptionRun
	if keep {
		keep, drop = b.keepEnded(run)
	}
	b.mu.Unlock()
	for _, r := range drop {
		r.removeFiles()
	}
	_ = os.RemoveAll(run.tmp)
	run.mu.Lock()
	sid, sessions, shelved := run.sessionID, run.sessions, run.shelved
	run.mu.Unlock()
	if !shelved && !keep {
		claude.RemoveSession(sessions, sid)
	}
}

// owned is the account the run runs as (serveClaudeSubscription's owner).
func (r *subscriptionRun) owned() string {
	if o := r.owner.Load(); o != nil {
		return *o
	}
	return ""
}

// takeNamedOwner has a run started on Claude Code's own sign-in while it
// was known by no name (claude.UnnamedOwner) go on as owner, that sign-in named
// since: a run in Claude Code's own home runs as whatever it is signed in
// to, as a new run there would. It says whether the run took it.
func (r *subscriptionRun) takeNamedOwner(owner string) bool {
	o := r.owner.Load()
	if o == nil {
		return false
	}
	w, n := strings.Split(*o, "\x00"), strings.Split(owner, "\x00")
	if len(w) != 4 || w[2] != claude.OwnHome || w[3] != claude.UnnamedOwner || len(n) < 3 || n[0] != w[0] || n[2] != claude.OwnHome {
		return false
	}
	if !r.owner.CompareAndSwap(o, &owner) {
		return false
	}
	log.Printf("claude: the run on Claude Code's own sign-in, %q until it was named, goes on as %q", w[1], n[1])
	return true
}

// nameOwner has a run begun on Claude Code's own sign-in while it had no
// name take the name that sign-in has now, when it has one: the turn the
// run waits for comes by it (takeNamedOwner).
func (r *subscriptionRun) nameOwner() {
	o := r.owner.Load()
	if o == nil {
		return
	}
	f := strings.Split(*o, "\x00")
	if len(f) != 4 || f[2] != claude.OwnHome || f[3] != claude.UnnamedOwner {
		return
	}
	if user, ok := claude.OwnName(); ok {
		r.takeNamedOwner(f[0] + "\x00" + user + "\x00" + claude.OwnHome)
	}
}

// whyNoRun says why a turn that goes on from a reply found no run waiting
// for it, "" when it isn't such a turn, for the log line before a new run
// is told the whole conversation (#1638): a run of the conversation waits
// under another key or at an earlier turn, or is busy, or it ended and
// why, or none had it.
//
// A run whose conversation the client sent back rewritten (Alma, #912)
// and whose Claude Code wasn't told a tool the client offers now is named
// by those tools (#2375): its conversation is no longer the one the run
// had, so none of the conversation's keys is the run's, and the line said
// no run had ever had it.
func (b *subscriptionBridge) whyNoRun(req *Request, owner string) string {
	key, _ := nextTurn(req, owner)
	if key == "" {
		return ""
	}
	keys := claude.ConversationKeys(owner, req.Messages)
	b.mu.Lock()
	defer b.mu.Unlock()
	if r, _ := b.rewritten(req, owner); r != nil {
		if n, names := r.untold(req.Tools); n > 0 {
			return fmt.Sprintf("its run waits under another key: the client offers %d tool(s) its Claude Code wasn't told of (%s), and a run is told its tools when it starts", n, names)
		}
	}
	for _, r := range b.idle {
		if r.behindKey == key {
			return "its run went on with a turn this one doesn't follow, and wasn't taken back"
		}
		if r.owned() != owner || r.convKey == "" || !slices.Contains(keys, r.convKey) {
			continue
		}
		if r.convKey == keys[len(keys)-1] {
			return "its run waits under another key: the model, settings, system prompt or tools differ from the turn before"
		}
		return "its run waits at an earlier turn of the conversation"
	}
	for _, r := range b.runs {
		if r.owned() == owner && r.idleKey == "" && r.convKey != "" && slices.Contains(keys, r.convKey) {
			return "its run is busy with another request"
		}
	}
	for i := len(keys) - 1; i >= 0; i-- {
		if l, ok := b.lost[keys[i]]; ok {
			return "its run ended " + time.Since(l.At).Round(time.Second).String() + " ago: " + l.Why
		}
	}
	return "no run here has had this conversation"
}

// whyCallsLost says what became of the run that made the calls whose
// results a request sends, when it ended: "" when none is known to have.
func (b *subscriptionBridge) whyCallsLost(req *Request) string {
	i := len(req.Messages)
	for i > 0 && req.Messages[i-1].Role != "assistant" {
		i--
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, m := range req.Messages[i:] {
		for _, p := range m.Parts {
			if l, ok := b.lostCalls[p.CallID]; ok && p.Kind == ir.ToolResult {
				return "the run that made the calls ended " + time.Since(l.At).Round(time.Second).String() + " ago: " + l.Why
			}
		}
	}
	return ""
}
