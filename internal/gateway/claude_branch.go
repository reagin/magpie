package gateway

import (
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/ir"
)

// branch is where a request's conversation goes on from a run's session
// when no run takes its tool results: another request answered the calls
// first, and the run went on with that one. Claude Code's fork sub-agents
// start from their lead's conversation as it stands, a result for each of
// its calls and their directive after, so the lead's next turn and every
// fork it started answer the same calls at once (2b5f19fc7); a client may
// also send a turn again while the first is answered. Each but one used to
// be told the whole conversation by a new Claude Code, in one message, a
// prefix the cache has never seen: Aisiverto on X saw two requests 100ms
// apart, one reading 900K from the cache and the other writing 877K to it,
// a fifth of a Pro plan's five hours each. The run's session, cut after
// the reply that made the calls (a copy of it, claude.CutSession, as the run
// still has it), is the conversation as Claude Code asked
// it of Anthropic, whose cache has it: the request's own run reads it and
// is told only the results and what came after, as a turn after an
// unshelve is. nil when the run is gone, the conversation before the reply
// isn't the one it answered, or the run can't be resumed so: a client's
// own cache marks, Claude Code in WSL (no session on disk), a session
// taken back since (rewound), or, with the interactive mode on, a -p
// run's session, as its branch is -p too, unless the run is -p for a
// message the interactive mode didn't take (keepsPrint), whose branch is
// -p as its next turns are (#7616).
func (b *subscriptionBridge) branch(req *Request, owner string) (*claude.SavedSession, string) {
	if req.clientCache != nil {
		return nil, "the client marks its own cache"
	}
	msgs := req.Messages
	i := len(msgs)
	for i > 0 && msgs[i-1].Role != "assistant" {
		i--
	}
	if i == 0 || i == len(msgs) {
		return nil, "" // no reply to go on from: not a turn that branches
	}
	k := i
	for k > 0 && msgs[k-1].Role == "assistant" {
		k--
	}
	var calls []string
	for _, m := range msgs[k:i] {
		for _, p := range m.Parts {
			if p.Kind == ir.ToolCall {
				calls = append(calls, p.ID)
			}
		}
	}
	// A side request that sends the conversation whole (Claude Code's
	// AgentSummary) drops the assistant messages whose calls have no
	// result yet, and keeps the words before them: the last reply has no
	// call to find a line by (#6128). It is the reply of a run that waits
	// on its calls, found by the conversation before it, and the branch
	// is cut before the reply's first call, after the words.
	pending := len(calls) == 0
	told := claude.HistoryKey(msgs[:k])
	// what a gateway that ended left (#6292): the calls of a run it
	// shelved are on the shelf with its session
	b.loadShelf()
	b.mu.Lock()
	runs := make([]*subscriptionRun, 0, len(b.runs)+len(b.ended))
	for _, run := range b.runs {
		runs = append(runs, run)
	}
	// then the runs that ended with their sessions kept (#6528), the
	// latest first: a call's results that came after its run ended
	ended := b.endedRuns()
	runs = append(runs, endedLatestFirst(ended)...)
	// then the sessions on the shelf, the latest first: their runs were
	// let go, by a restart too, and a run resumed from one since has its
	// calls (inherit)
	shelved := make([]*claude.SavedSession, 0, len(b.shelf))
	for _, s := range b.shelf {
		if s.Owner == owner {
			shelved = append(shelved, s)
		}
	}
	b.mu.Unlock()
	slices.SortFunc(shelved, func(a, b *claude.SavedSession) int { return b.At.Compare(a.At) })
	why := "no run of the account made the calls"
	if pending {
		why = "the reply has no call, and no run waits on a reply to this conversation"
	}
	// where lines have the reply's calls: the line to cut after, its place
	// and the conversation it answered, or the pending calls whose line
	// isn't read yet
	find := func(lines map[string]claude.CallLine) (at string, seq int, said string, unread []string) {
		if pending {
			for id, l := range lines {
				switch {
				case l.Told != told:
				case l.UUID == "":
					unread = append(unread, id)
					if seq == 0 || l.Seq < seq {
						seq, said = l.Seq, l.Told
					}
				}
			}
			// A reply is parked on once its calls were streamed; its
			// session line may not be read yet, nor on disk (#6128): the
			// calls are found in the session by their ids, and a line
			// already read is a surer place.
			slices.Sort(unread)
			for _, l := range lines {
				if l.UUID != "" && l.Told == told && (at == "" || l.Seq < seq) {
					at, seq, said = l.UUID, l.Seq, l.Told
					unread = nil
				}
			}
			return
		}
		for _, id := range calls {
			if l, ok := lines[id]; ok && l.UUID != "" && l.Seq > seq {
				at, seq, said = l.UUID, l.Seq, l.Told
			}
		}
		return
	}
	var found *claude.SavedSession
	var foundEnded *subscriptionRun
	var foundShelved *claude.SavedSession
	foundSeq := 0
	for _, run := range runs {
		if run.owned() != owner {
			continue
		}
		_, gone := ended[run]
		run.mu.Lock()
		at, seq, said, unread := find(run.lines)
		sid, sessions, prefix := run.sessionID, slices.Clone(run.sessions), run.cachePrefix
		// a run that ended is closed, its session kept as it left it
		usable := (gone || !run.closed) && !run.rewound && run.lean == req.leanPrompt && !run.clientMarks && (run.tui || run.keepsPrint() || !wantTUI(req))
		unpasted := run.keepsPrint()
		run.mu.Unlock()
		if at == "" && len(unread) == 0 {
			continue
		}
		switch {
		case !usable:
			why = "the run is closed, taken back, or of another mode"
		case sid == "" || len(sessions) == 0:
			why = "the run has no session on disk"
		case said != told:
			why = "the conversation before the reply isn't the one the run answered"
		default:
			if pending && found != nil && seq <= foundSeq {
				continue
			}
			found, foundSeq = &claude.SavedSession{Session: sid, Sessions: sessions, Owner: owner, At: time.Now(), Since: msgs[i:], Cut: at, CutCalls: unread, CutBefore: pending, TUI: run.tui, Appended: run.appended, CachePrefix: prefix, Gone: true, Unpasted: unpasted}, seq
			foundEnded = nil
			if gone {
				foundEnded = run
			}
		}
		if !pending {
			break
		}
	}
	for _, s := range shelved {
		if found != nil {
			break
		}
		lines, _ := s.SavedLines()
		at, _, said, _ := find(lines)
		s.Mu.Lock()
		taken, sid := s.Gone, s.Session // taken: its run has its calls, and is one of runs
		s.Mu.Unlock()
		if at == "" || taken {
			continue
		}
		switch {
		case s.Lean != req.leanPrompt || !s.TUI && wantTUI(req):
			why = "the saved session is of another mode"
		case said != told:
			why = "the conversation before the reply isn't the one the saved session's run answered"
		default:
			// the shelf keeps the session for its next turn: the branch
			// is a copy, cut at the call's line, as of a live run
			found = &claude.SavedSession{Session: sid, Sessions: slices.Clone(s.Sessions), Owner: owner, At: time.Now(), Since: msgs[i:], Cut: at, CutBefore: pending, TUI: s.TUI, Appended: s.Appended, CachePrefix: s.CachePrefix, Gone: true}
			foundShelved = s
		}
	}
	if found == nil {
		return nil, why
	}
	if foundEnded != nil {
		log.Printf("claude: the run this conversation goes on from ended %s ago (%s); its session, kept since, is branched", time.Since(ended[foundEnded]).Round(time.Second), foundEnded.whyLost())
	}
	if foundShelved != nil {
		log.Printf("claude: the run this conversation goes on from was let go %s ago; its saved session is branched", time.Since(foundShelved.At).Round(time.Second))
	}
	return found, ""
}

// endedLatestFirst is the ended runs, the one that ended last first.
func endedLatestFirst(ended map[*subscriptionRun]time.Time) []*subscriptionRun {
	runs := slices.Collect(maps.Keys(ended))
	slices.SortFunc(runs, func(a, b *subscriptionRun) int { return ended[b].Compare(ended[a]) })
	return runs
}

// retryBranch is where a turn sent again while its run is busy answering
// it goes on from a copy of the run's session, cut before the turn
// (#5405): the client's connection dropped mid-reply, its request was
// retried, and no cancel reached magpie — the run the first attempt
// started is still busy with the very turn, and its answer would reach no
// one. A new Claude Code told the whole conversation writes it all to the
// cache again, only its own system prompt and tools read from it; the
// copy is the conversation as Claude Code asked it of Anthropic, whose
// cache has it, so the retry's own run reads the history from the cache
// and is told only the turn, as a turn after an unshelve is. nil when no
// busy run of the owner is answering this very turn (the request it heard
// is this one, message for message), or the copy can't be
// made: a client's own cache marks, a session taken back or being taken
// back (rewound, rewinding), a run started for the turn (its session has
// no line or reply from before it to cut at), or no session on disk.
func (b *subscriptionBridge) retryBranch(req *Request, owner string) *claude.SavedSession {
	if req.clientCache != nil {
		return nil
	}
	if key, _ := nextTurn(req, owner); key == "" {
		return nil
	}
	b.loadShelf()
	keys, want := claude.ConversationKeys(owner, req.Messages), claude.HistoryKey(req.Messages)
	b.mu.Lock()
	runs := make([]*subscriptionRun, 0, len(b.runs))
	for _, run := range b.runs {
		if run.owned() != owner || run.idleKey != "" || run.convKey == "" || !slices.Contains(keys, run.convKey) {
			continue
		}
		runs = append(runs, run)
	}
	// a run that ended answering the very turn (#6528): its client went
	// away mid-reply, a turn the interactive mode can't take back (letGo),
	// and the client's retry comes after; it ended busy, not waiting for a
	// next turn (idleKey)
	ended := b.endedRuns()
	for run := range ended {
		if run.owned() == owner && run.idleKey == "" && run.convKey != "" && slices.Contains(keys, run.convKey) {
			runs = append(runs, run)
		}
	}
	shelved := make([]*claude.SavedSession, 0, len(b.shelf))
	for _, s := range b.shelf {
		if s.Owner == owner {
			shelved = append(shelved, s)
		}
	}
	b.mu.Unlock()
	var found *claude.SavedSession
	var foundEnded *subscriptionRun
	var foundShelved *claude.SavedSession
	var at time.Time
	for _, run := range runs {
		_, gone := ended[run]
		run.mu.Lock()
		// the very turn, not one that goes on from it (follows): a turn
		// whose reply the client has is no retry of it
		busy := (gone || !run.closed) && run.rewinding == nil && !run.rewound && run.lean == req.leanPrompt &&
			!run.clientMarks && (run.tui || run.keepsPrint() || !wantTUI(req)) && run.told == want
		sid, sessions, backLine, backMsg, appended, tui, prefix := run.sessionID, slices.Clone(run.sessions), run.backLine, run.backMsg, run.appended, run.tui, run.cachePrefix
		unpasted := run.keepsPrint()
		backKey := run.backKey
		started := run.started
		run.mu.Unlock()
		if !busy || sid == "" || backLine == "" && backMsg == "" || len(sessions) == 0 {
			continue
		}
		if found != nil && !started.After(at) {
			continue
		}
		cut, err := claude.CutReply(sessions, sid, backLine, backMsg)
		if err != nil {
			log.Printf("claude: the busy run's session couldn't be cut before the turn sent again (%v)", err)
			continue
		}
		if found != nil {
			found.Discard() // a newer run's copy is taken: the older one's goes
		}
		// the turn as the run took it: past Claude Code's local reply,
		// a cancelled user message is in it (#3808)
		key, since := turnFrom(req, owner, backKey)
		found, at = &claude.SavedSession{Session: cut, Sessions: sessions, Owner: owner, Key: key, At: time.Now(), Since: since, TUI: tui, Appended: appended, CachePrefix: prefix, Unpasted: unpasted}, started
		foundEnded = nil
		foundShelved = nil
		if gone {
			foundEnded = run
		}
	}
	for _, s := range shelved {
		s.Mu.Lock()
		gone, sid, conv, sessions := s.Gone, s.Session, s.Conv, slices.Clone(s.Sessions)
		backKey, backLine, backMsg := s.BackKey, s.BackLine, s.BackMsg
		started, told := s.Started, s.Told
		tui, appended, lean, prefix := s.TUI, s.Appended, s.Lean, s.CachePrefix
		s.Mu.Unlock()
		if started.IsZero() {
			started = s.At
		}
		if gone || sid == "" || conv == "" || !slices.Contains(keys, conv) || backLine == "" && backMsg == "" || len(sessions) == 0 ||
			told != want || lean != req.leanPrompt || !tui && wantTUI(req) {
			continue
		}
		if found != nil && !started.After(at) {
			continue
		}
		cut, err := claude.CutReply(sessions, sid, backLine, backMsg)
		if err != nil {
			log.Printf("claude: the saved run's session couldn't be cut before the turn sent again (%v)", err)
			continue
		}
		if found != nil {
			found.Discard()
		}
		key, since := turnFrom(req, owner, backKey)
		found, at = &claude.SavedSession{Session: cut, Sessions: sessions, Owner: owner, Key: key, At: time.Now(), Since: since, TUI: tui, Appended: appended, CachePrefix: prefix}, started
		foundEnded, foundShelved = nil, s
	}
	if found == nil {
		return nil
	}
	if foundEnded != nil {
		log.Printf("claude: a turn sent again after its run ended answering it (%s ago: %s) goes on in a branch of the session kept, cut before the turn", time.Since(ended[foundEnded]).Round(time.Second), foundEnded.whyLost())
		return found
	}
	if foundShelved != nil {
		log.Printf("claude: a turn sent again after its run ended or the gateway stopped while it was in the turn goes on in a branch of the saved session, cut before the turn")
		return found
	}
	log.Printf("claude: a turn sent again while its run is busy answering it goes on in a branch of its session, cut before the turn")
	return found
}

// turnBranch is where a new turn goes on from a copy of a run's session,
// cut after the reply the turn follows, when the run went on from that
// reply with another turn: the client forked its conversation there (a
// sub-agent started on the lead's finished turns and a task, while the
// lead's run answers its next turn), or took a turn back and sent another
// in its place (an edit, a retry with other words) after the run had
// answered it. Its last reply calls no tool, so branch finds no call line
// to cut at, and the request is no retry of the busy run's turn: a new
// Claude Code was told the whole conversation, only its own system prompt
// and tools read from the cache. The run kept where each turn it was
// resumed for began (turns); the copy is the conversation as Claude Code
// asked it of Anthropic, so the branch's run reads the history from the
// cache and is told only the turn, as a turn after an unshelve is. A turn
// start is found by the key resume found the run waiting at (turnKey), as
// resume would find a run waiting there now: a session holds what the
// request it was told under said besides the conversation — the client's
// system prompt, which a -p run's first message carries — and the
// branch's run is told only the turn, so a request asked under another
// model, settings, system prompt or tools, which resume wouldn't give the
// run, is told whole as before. nil when no run of the owner, live or
// ended with its session kept, began a turn there, or the copy can't be
// made: a client's own cache marks, a session taken back or being taken
// back, another mode, or no session on disk.
func (b *subscriptionBridge) turnBranch(req *Request, owner string) *claude.SavedSession {
	if req.clientCache != nil {
		return nil
	}
	key, since := nextTurn(req, owner)
	if key == "" {
		return nil
	}
	b.mu.Lock()
	runs := make([]*subscriptionRun, 0, len(b.runs)+len(b.ended))
	for _, run := range b.runs {
		if run.owned() == owner {
			runs = append(runs, run)
		}
	}
	ended := b.endedRuns()
	for run := range ended {
		if run.owned() == owner {
			runs = append(runs, run)
		}
	}
	b.mu.Unlock()
	var found *claude.SavedSession
	var foundEnded *subscriptionRun
	var at time.Time
	for _, run := range runs {
		_, gone := ended[run]
		run.mu.Lock()
		usable := (gone || !run.closed) && run.rewinding == nil && !run.rewound && run.lean == req.leanPrompt &&
			!run.clientMarks && (run.tui || run.keepsPrint() || !wantTUI(req))
		unpasted := run.keepsPrint()
		var start turnStart
		for _, t := range run.turns {
			if t.key == key {
				start = t // the latest
			}
		}
		sid, sessions, appended, tui, prefix, started := run.sessionID, slices.Clone(run.sessions), run.appended, run.tui, run.cachePrefix, run.started
		run.mu.Unlock()
		if !usable || start.key == "" || sid == "" || len(sessions) == 0 {
			continue
		}
		if found != nil && !started.After(at) {
			continue
		}
		cut, err := claude.CutReply(sessions, sid, start.line, start.msg)
		if err != nil {
			log.Printf("claude: a run's session couldn't be cut after the reply a new turn follows (%v)", err)
			continue
		}
		if found != nil {
			found.Discard() // a newer run's copy is taken: the older one's goes
		}
		found, at = &claude.SavedSession{Session: cut, Sessions: sessions, Owner: owner, Key: key, At: time.Now(), Since: since, TUI: tui, Appended: appended, CachePrefix: prefix, Unpasted: unpasted}, started
		foundEnded = nil
		if gone {
			foundEnded = run
		}
	}
	if found == nil {
		return nil
	}
	if foundEnded != nil {
		log.Printf("claude: a new turn after a reply its run went on from with another (it ended %s ago: %s) goes on in a branch of the session kept, cut after that reply", time.Since(ended[foundEnded]).Round(time.Second), foundEnded.whyLost())
		return found
	}
	log.Printf("claude: a new turn after a reply its run went on from with another goes on in a branch of its session, cut after that reply")
	return found
}

// replyBegun notes a reply message as it begins: its lines in the session
// come later (lastMsg).
func (r *subscriptionRun) replyBegun(msg string) {
	if msg == "" {
		return
	}
	r.mu.Lock()
	r.lastMsg = msg
	r.mu.Unlock()
}

// branchAt is a branch of the run's session cut after its line at, as far
// as the last line of its reply msg (claude.CutReply), for a turn of its
// conversation told since: the copy is made now, before the run is let go
// with its file, and is the branch's own. A run whose reply was its first
// may have heard no line of its own as the side question began, only the
// reply's id, and is cut by that alone (sleepy_shibe). nil when there is
// neither a line nor a reply, no session, or the copy can't be made.
func (r *subscriptionRun) branchAt(at, msg, owner string, since []ir.Message) *claude.SavedSession {
	r.mu.Lock()
	sid, sessions, marks := r.sessionID, slices.Clone(r.sessions), r.clientMarks
	r.mu.Unlock()
	if at == "" && msg == "" || sid == "" || len(sessions) == 0 || marks {
		return nil
	}
	cut, err := claude.CutReply(sessions, sid, at, msg)
	if err != nil {
		log.Printf("claude: the interactive run's session couldn't be cut before its side question (%v)", err)
		return nil
	}
	log.Printf("claude: the conversation's next turn goes on in a branch of its interactive run's session, cut before the side question it answered since")
	return &claude.SavedSession{Session: cut, Sessions: sessions, Owner: owner, At: time.Now(), Since: since, TUI: true, Appended: r.appended, CachePrefix: r.cachePrefix}
}

// sweepSessions removes, once a gateway for each of Claude Code's
// folders, the sessions a gateway that stopped or crashed left there:
// those untouched for longer than one would be kept. Another gateway on
// the same account (a dev build) works in the same folder; its sessions
// are newer. In a caller's folder (runsOnly) the user's own Claude Code
// saves its sessions too, so only the runs' go, known by their ids
// (bridgesid): left there, each was listed in the user's `claude
// --resume` beside their own (YZSR on Discord: 12 of a folder's 14).
func (b *subscriptionBridge) sweepSessions(dirs []string, runsOnly bool) {
	for _, dir := range dirs {
		if _, done := b.swept.LoadOrStore(dir, true); done {
			continue
		}
		go func() {
			kept, known := b.keptSessions()
			if known {
				claude.SweepSessionDir(dir, kept, runsOnly)
			}
		}()
	}
}

// sweepRunSessions sweeps the runs' sessions from every project of
// Claude Code's folder configDir, once a gateway: a caller's folder no
// run goes to again keeps what a stopped gateway left there otherwise.
// Only the runs' are touched (runsOnly), and the folders sweepSessions
// went through are left to it.
func (b *subscriptionBridge) sweepRunSessions(configDir string) {
	root := filepath.Join(configDir, "projects")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	kept, known := b.keptSessions()
	if !known {
		return
	}
	for _, e := range entries {
		dir := filepath.Join(root, e.Name())
		if !e.IsDir() {
			continue
		}
		if _, done := b.swept.Load(dir); done {
			continue
		}
		claude.SweepSessionDir(dir, kept, true)
	}
}
