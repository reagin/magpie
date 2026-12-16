package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/ir"
)

// findRun is the run the request's new tool results are for, and those
// results: the ones sent since the last assistant message. They are the
// run's when one of them is a call it made; the rest it hasn't made yet.
// An image sent beside the results, as a client whose tool messages hold
// text only sends a tool's (Chat), goes with the result before it.
func (b *subscriptionBridge) findRun(req *Request) (*subscriptionRun, []ir.Part) {
	run, fresh, _ := b.match(req)
	return run, fresh
}

// match is findRun, and how the results found their run (claude.ByExactID,
// claude.ByRemap) or why none was found. The results are named by Claude Code's
// ids for the calls, as the run waits on them, when the client named them
// by its own (remap).
func (b *subscriptionBridge) match(req *Request) (*subscriptionRun, []ir.Part, string) {
	i := len(req.Messages)
	for i > 0 && req.Messages[i-1].Role != "assistant" {
		i--
	}
	var fresh, loose []ir.Part
	for _, m := range req.Messages[i:] {
		captions := claude.ToolImages(m)
		userImages := m.Role == "user" && !captions
		for _, p := range m.Parts {
			switch {
			case p.Kind == ir.ToolResult:
				p.Images = slices.Clone(p.Images)
				fresh = append(fresh, p)
			case p.Kind == ir.Text && len(fresh) > 0 && captions:
				// the words of a message of the results' images, which go
				// with the result before them: pi-ai's "Attached image(s)
				// from tool result:" over Chat.
				last := &fresh[len(fresh)-1]
				if last.Text != "" && p.Text != "" {
					last.Text += "\n\n"
				}
				last.Text += p.Text
			case p.Kind == ir.Image && len(fresh) > 0 && userImages:
				// continueWith queues it with the user's words.
			case p.Kind == ir.Image && len(fresh) > 0:
				last := &fresh[len(fresh)-1]
				last.Images = append(last.Images, p)
			case p.Kind == ir.Image:
				loose = append(loose, p)
			}
		}
	}
	if len(fresh) == 0 {
		return nil, nil, ""
	}
	fresh[0].Images = append(loose, fresh[0].Images...)
	// the calls the results answer: those of the assistant's last turn
	var calls []ir.Part
	k := i
	for k > 0 && req.Messages[k-1].Role == "assistant" {
		k--
	}
	for _, m := range req.Messages[k:i] {
		for _, p := range m.Parts {
			if p.Kind == ir.ToolCall {
				calls = append(calls, p)
			}
		}
	}
	var before map[string]bool // the conversation as it stood after each message
	why := claude.NoRunWaiting
	// Claude emits message_stop just before its MCP calls are all scheduled.
	// A very fast client can return a result while the callback is still being
	// registered; give that tiny race a bounded grace period.
	for attempt := 0; attempt < 20; attempt++ {
		var found *subscriptionRun
		b.mu.Lock()
		for _, p := range fresh {
			run := b.calls[p.CallID]
			if run == nil {
				continue
			}
			if found != nil && found != run {
				found = nil
				break
			}
			found = run
		}
		b.mu.Unlock()
		if found != nil {
			return found, fresh, claude.ByExactID
		}
		if before == nil {
			before = map[string]bool{}
			h := sha256.New()
			claude.HashMessages(h, req.Messages, func(int) { before[hex.EncodeToString(h.Sum(nil))] = true })
		}
		run, named, w := b.remap(req.Model, calls, fresh, before)
		if run != nil {
			return run, named, claude.ByRemap
		}
		why = w
		time.Sleep(25 * time.Millisecond)
	}
	return nil, nil, why
}

// remap finds the run a client's results are for when the client named the
// calls by ids of its own, the same in every request after (AmpCode
// rewrites each tool_use id, and the tool_use_id of its result, to a TU-…
// of its own), so none is an id the run's agent waits on. The run is the
// one waiting on its reply's calls whose conversation the request goes on
// from (before, the request's conversation after each of its messages:
// the run's last is one of them), and whose calls were the client's last
// turn's, one for one in the same order, each the same tool with the same
// arguments. Only one may be: two conversations that are the same so far,
// down to their calls, would have their results told to either, and a new
// run is started instead. The results are returned named by the run's ids.
func (b *subscriptionBridge) remap(model string, calls, fresh []ir.Part, before map[string]bool) (*subscriptionRun, []ir.Part, string) {
	if len(calls) == 0 {
		return nil, nil, claude.NoRunWaiting
	}
	theirs := map[string]int{} // the client's id for a call → its place
	for n, c := range calls {
		if _, twice := theirs[c.ID]; twice || c.ID == "" {
			return nil, nil, claude.NoRunWaiting
		}
		theirs[c.ID] = n
	}
	for _, p := range fresh {
		if _, ok := theirs[p.CallID]; !ok {
			return nil, nil, claude.NoRunWaiting
		}
	}
	b.mu.Lock()
	runs := make([]*subscriptionRun, 0, len(b.runs))
	for _, run := range b.runs {
		runs = append(runs, run)
	}
	b.mu.Unlock()
	why := claude.NoRunWaiting
	var found *subscriptionRun
	var ids []string // the run's id for each of calls
	for _, run := range runs {
		run.mu.Lock()
		shown, told := slices.Clone(run.shown), run.told
		waiting := !run.closed && !run.parkedAt.IsZero() && (run.model == "" || model == "" || run.model == model)
		run.mu.Unlock()
		if !waiting || len(shown) != len(calls) {
			continue
		}
		same := true
		for n, c := range calls {
			same = same && shown[n].Name == c.Name && claude.SameArgs(shown[n].Args, ir.ArgsOf(c))
		}
		if !same {
			continue
		}
		if told == "" || !before[told] {
			// the same calls, from a conversation this one doesn't go on
			// from: compacted or edited since, or another one
			why = claude.HistoryChanged
			continue
		}
		if found != nil {
			return nil, nil, claude.AmbiguousCalls
		}
		found, ids = run, make([]string, len(shown))
		for n, c := range shown {
			ids[n] = c.ID
		}
	}
	if found == nil {
		return nil, nil, why
	}
	named := slices.Clone(fresh)
	waits := false // the run's agent is waiting on one of them
	b.mu.Lock()
	for n := range named {
		named[n].CallID = ids[theirs[named[n].CallID]]
		waits = waits || b.calls[named[n].CallID] == found
	}
	b.mu.Unlock()
	if !waits {
		// its agent hasn't made its first call yet, or was answered
		// already (a request sent again)
		return nil, nil, claude.NoRunWaiting
	}
	return found, named, ""
}

// offers says the run's agent was told every one of tools.
func (r *subscriptionRun) offers(tools []ir.Tool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tools == nil {
		return true
	}
	for _, t := range tools {
		if !r.tools[t.Name] {
			return false
		}
	}
	return true
}

// untold is how many of tools the run's agent was never told of, and
// their names, the first five and a count of the rest, for the log
// (whyNoRun).
func (r *subscriptionRun) untold(tools []ir.Tool) (int, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tools == nil {
		return 0, ""
	}
	var names []string
	for _, t := range tools {
		if !r.tools[t.Name] {
			names = append(names, t.Name)
		}
	}
	n := len(names)
	if n > 5 {
		names = append(names[:5], fmt.Sprintf("%d more", n-5))
	}
	return n, strings.Join(names, ", ")
}

// saidWithResults is the user's words after tool results in the messages
// since the last reply: a message the user sent while a tool ran (#872),
// or what a request forked from the conversation asks (Claude Code's
// AgentSummary, #1878). A tool's caption goes with its result (match).
//
// What the client's agent put in beside the results is not the user's
// (#2060): Claude Code's hooks' notices ("PreToolUse:Read hook additional
// context: …"), its <total_tokens> count, its other notices (agentNotice).
// Told to the run as the user's, the model was told after nearly every
// call that the user had sent a message, of a hook's output or of nothing
// (the run's Claude Code doesn't show a bare <total_tokens>). Claude Code
// 2.1.296 sends them as one {role: "system"} message after the results,
// with a message the user sent mid-turn among them (claude.MidTurnSaid): only
// those words are the user's. A system message is never the user's
// otherwise.
func saidWithResults(msgs []ir.Message) string {
	i := len(msgs)
	for i > 0 && msgs[i-1].Role != "assistant" {
		i--
	}
	var said []string
	results := false
	for _, m := range msgs[i:] {
		captions := claude.ToolImages(m)
		for _, p := range m.Parts {
			// a background task's notification goes with the results
			// (claude.WithTaskNotices), not as the user's
			text := p.Text
			if p.Kind == ir.Text && results && !captions {
				text = claude.TaskNotice.ReplaceAllString(text, "")
			}
			switch {
			case p.Kind == ir.ToolResult:
				results = true
			case p.Kind != ir.Text || !results || captions:
			case claude.MidTurnHead.MatchString(text):
				said = append(said, claude.MidTurnSaid(text)...)
			case m.Role == "system" || m.Role == "developer":
			case text != p.Text && agentNotice(text):
			case !agentNotice(text):
				said = append(said, text)
			}
		}
	}
	if !results {
		return ""
	}
	return strings.Join(said, "\n\n")
}

// imagesWithResults is the user's images after tool results in the
// messages since the last reply, those of a message of the user's words
// (not toolsImages): continueWith writes them with the words
// (saidWithResults), as the user's message.
func imagesWithResults(msgs []ir.Message) []ir.Part {
	i := len(msgs)
	for i > 0 && msgs[i-1].Role != "assistant" {
		i--
	}
	var images []ir.Part
	results := false
	for _, m := range msgs[i:] {
		theirs := m.Role == "user" && !claude.ToolImages(m)
		for _, p := range m.Parts {
			switch {
			case p.Kind == ir.ToolResult:
				results = true
			case p.Kind == ir.Image && results && theirs:
				images = append(images, p)
			}
		}
	}
	return images
}

// agentNotice says a text after tool results is the agent's, not words
// of the user's: empty within its reminder tags, or a hook's notice, a
// token count, or a notice userWords knows (injected).
func agentNotice(text string) bool {
	t := strings.TrimSpace(claude.ReminderTag.ReplaceAllString(text, ""))
	if t == "" || claude.HookNotice.MatchString(t) || claude.TokenCount.MatchString(t) || claude.DesktopNote.MatchString(t) {
		return true
	}
	for _, lead := range injected {
		if strings.HasPrefix(t, lead) {
			return true
		}
	}
	return false
}

// continueWith hands the agent its tool results: at once for the calls it
// is waiting on, the others kept until it makes them. tools, when set, are
// the agent's tools from now on, handed over with the results.
//
// said, the user's words sent with the results (saidWithResults), is
// written to Claude Code's input first, as a user message, and the results
// handed over once Claude Code has queued it. Claude Code tells a message
// that comes while a tool runs with that tool's result, marked as one the
// user sent ("The user sent a new message while you were working"), in the
// turn it is in. Handed over as part of the MCP result, the words were the
// tool's output to the model, which went on with the task instead of
// doing what they asked (#1878).
func (r *subscriptionRun) continueWith(results []ir.Part, said string, images []ir.Part, tools []backend.Tool) (<-chan ir.Event, error) {
	if r.timer != nil {
		r.endIn(claude.RunTimeout)
	}
	if said != "" || len(images) > 0 {
		if err := r.queue(said, images); err != nil {
			return nil, err
		}
	}
	r.mu.Lock()
	r.parkedAt = time.Time{}
	r.mu.Unlock()
	ch := r.attach()
	if r.begin != nil {
		r.emit(r.begin())
	}
	delivered := 0
	for _, p := range results {
		result := claude.MCPResult(p)
		result.Tools = tools
		r.mu.Lock()
		waiter := r.pending[p.CallID]
		delete(r.pending, p.CallID)
		if waiter != nil {
			r.answeredAt = time.Now()
		}
		if waiter == nil && !r.closed {
			if r.early == nil {
				r.early = map[string]claude.MCPToolResult{}
			}
			r.early[p.CallID] = result
		}
		r.mu.Unlock()
		if waiter == nil {
			continue
		}
		delivered++
		r.bridge.mu.Lock()
		delete(r.bridge.calls, p.CallID)
		r.bridge.mu.Unlock()
		waiter <- result
		close(waiter)
	}
	if delivered == 0 {
		err := fmt.Errorf("the agent is not waiting for tool results %s", claude.CallIDs(results))
		r.abortFor(err.Error())
		return nil, err
	}
	r.mu.Lock()
	r.results = r.results[:0]
	for _, p := range results {
		r.results = append(r.results, p.CallID)
	}
	r.resent = false // its own client's results came: it is no one's leftover
	r.mu.Unlock()
	if r.resume != nil {
		r.resume()
	}
	return ch, nil
}

// queue writes the user's words and images to Claude Code's input and waits,
// at most claude.QueuedWait, for Claude Code to say it queued it.
func (r *subscriptionRun) queue(said string, images []ir.Part) error {
	id := newUUID()
	got := make(chan struct{})
	r.mu.Lock()
	if r.queued == nil {
		r.queued = map[string]chan struct{}{}
	}
	r.queued[id] = got
	exited := r.exited
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.queued, id)
		r.mu.Unlock()
	}()
	var text strings.Builder
	text.WriteString(said)
	var content []map[string]any
	for _, image := range images {
		content = claude.ImageBlocks(content, &text, image)
	}
	content = claude.CloseBlocks(content, &text)
	line, _ := json.Marshal(map[string]any{"type": "user", "uuid": id, "message": map[string]any{"role": "user", "content": content}})
	if err := r.tell(line); err != nil {
		return err
	}
	select {
	case <-got:
	case <-exited: // nil before launch: never
	case <-time.After(claude.QueuedWait):
		log.Printf("claude: Claude Code didn't say it queued the user's words sent with tool results in %s; the results go on", claude.QueuedWait)
	}
	return nil
}
