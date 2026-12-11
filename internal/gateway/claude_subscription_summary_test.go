package gateway

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/ir"
)

// recih on X (#6128): Claude Code's AgentSummary sends the sub-agent's
// conversation whole, without the assistant messages whose calls have no
// result yet, and keeps the words before them. The last reply then has no
// call, branch found no line to cut at, and a new Claude Code was told the
// whole transcript: 90K to 160K tokens written to the cache for a label.
// The run that waits on that reply is found by the conversation before it,
// and the branch is cut before its first call, after its words.
func TestClaudeBranchForSummaryWithoutThePendingCall(t *testing.T) {
	dir := t.TempDir()
	const sid = "lead-session"
	lines := []string{
		`{"uuid":"u1","sessionId":"` + sid + `","type":"user"}`,
		`{"uuid":"a-words","sessionId":"` + sid + `","type":"assistant"}`,
		`{"uuid":"a-call","sessionId":"` + sid + `","type":"assistant"}`,
	}
	if err := os.WriteFile(filepath.Join(dir, sid+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	user := func(s string) ir.Message { return ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.Text, Text: s}}} }
	words := ir.Message{Role: "assistant", Parts: []ir.Part{{Kind: ir.Text, Text: "I will run the tests."}}}
	history := []ir.Message{user("task")}

	b := newSubscriptionBridge()
	run := &subscriptionRun{sessionID: sid, sessions: []string{dir}, tui: true}
	own := "claude\x00u"
	run.owner.Store(&own)
	run.lines = map[string]claude.CallLine{"toolu_1": {Uuid: "a-call", Seq: 1, Told: claude.HistoryKey(history)}}
	b.runs["r"] = run

	req := &Request{Request: ir.Request{Messages: append(append(append([]ir.Message{}, history...), words), user("Describe your progress in 3-5 words."))}}
	got, why := b.branch(req, own)
	if got == nil {
		t.Fatalf("no branch for the summary request: %s", why)
	}
	if !got.CutBefore || got.Cut != "a-call" || len(got.Since) != 1 {
		t.Fatalf("branch = cutBefore %v at %q, %d messages told; want cut before a-call, told the summary only", got.CutBefore, got.Cut, len(got.Since))
	}
	id, err := claude.CutSessionBefore(got.Sessions, got.Session, got.Cut)
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := os.ReadFile(filepath.Join(dir, id+".jsonl"))
	if s := string(b2); !strings.Contains(s, "a-words") || strings.Contains(s, "a-call") {
		t.Fatalf("the branch keeps %q, want the words and not the call", s)
	}

	// another conversation's summary finds no run, and says why
	other := &Request{Request: ir.Request{Messages: []ir.Message{user("another task"), words, user("summary")}}}
	if got, why := b.branch(other, own); got != nil || !strings.Contains(why, "no run waits") {
		t.Fatalf("another conversation: %v %q", got, why)
	}
	// another account's run is not taken
	if got, _ := b.branch(req, "claude\x00v"); got != nil {
		t.Fatal("a run of another account was branched")
	}
	// a run past its session is told why
	run.mu.Lock()
	run.closed = true
	run.mu.Unlock()
	if got, why := b.branch(req, own); got != nil || !strings.Contains(why, "closed") {
		t.Fatalf("closed run: %v %q", got, why)
	}
}

// #6128 (recih, v0.1.3757): the run parks on a call it streamed before the
// call's session line is read or written (Claude Code writes it after the
// tool ran), so the line has no uuid. The summary is found by the history
// the call answered, and the branch is cut before the call by its id,
// whether the line is on disk by then or not.
func TestClaudeBranchForSummaryBeforeTheCallLineIsRead(t *testing.T) {
	was := claude.CutWait
	claude.CutWait = 300 * time.Millisecond
	t.Cleanup(func() { claude.CutWait = was })
	dir := t.TempDir()
	const sid = "lead-session"
	path := filepath.Join(dir, sid+".jsonl")
	head := `{"uuid":"u1","sessionId":"` + sid + `","type":"user"}` + "\n" + `{"uuid":"a-words","sessionId":"` + sid + `","type":"assistant"}` + "\n"
	if err := os.WriteFile(path, []byte(head), 0o600); err != nil {
		t.Fatal(err)
	}
	user := func(s string) ir.Message { return ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.Text, Text: s}}} }
	words := ir.Message{Role: "assistant", Parts: []ir.Part{{Kind: ir.Text, Text: "I will run the tests."}}}
	history := []ir.Message{user("task")}
	b := newSubscriptionBridge()
	run := &subscriptionRun{sessionID: sid, sessions: []string{dir}, tui: true}
	own := "claude\x00u"
	run.owner.Store(&own)
	run.lines = map[string]claude.CallLine{"toolu_1": {Seq: 1, Told: claude.HistoryKey(history)}} // parked, no uuid yet
	b.runs["r"] = run
	req := &Request{Request: ir.Request{Messages: append(append(append([]ir.Message{}, history...), words), user("Describe your progress in 3-5 words."))}}
	got, why := b.branch(req, own)
	if got == nil {
		t.Fatalf("no branch while the call's line is unread: %s", why)
	}
	if !got.CutBefore || len(got.CutCalls) != 1 || got.CutCalls[0] != "toolu_1" {
		t.Fatalf("branch = %+v, want cut before the call toolu_1", got)
	}
	// the line is written while the cut waits for it: the cut is before it
	go func() {
		time.Sleep(60 * time.Millisecond)
		f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		defer f.Close()
		f.WriteString(`{"uuid":"a-call","sessionId":"` + sid + `","type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_1"}]}}` + "\n")
	}()
	id, err := claude.CutSessionBeforeCalls(got.Sessions, got.Session, got.CutCalls)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := os.ReadFile(filepath.Join(dir, id+".jsonl")); !strings.Contains(string(s), "a-words") || strings.Contains(string(s), "a-call") {
		t.Fatalf("branch keeps %q, want the words and not the call", s)
	}
	// the line never comes: what is on disk is what came before the call
	id, err = claude.CutSessionBeforeCalls(got.Sessions, got.Session, []string{"toolu_9"})
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := os.ReadFile(filepath.Join(dir, id+".jsonl")); !strings.Contains(string(s), "a-words") {
		t.Fatalf("branch keeps %q, want the words", s)
	}
}

// #6128 (recih, v0.1.3782): the summary arrives while the run's reply still
// streams, a call already shown to the client and park not yet run, so no
// line has the conversation the call answers. The call is registered when
// it is shown.
func TestClaudeBranchForSummaryWhileTheReplyStreams(t *testing.T) {
	user := func(s string) ir.Message { return ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.Text, Text: s}}} }
	words := ir.Message{Role: "assistant", Parts: []ir.Part{{Kind: ir.Text, Text: "I will write the file."}}}
	history := []ir.Message{user("task")}
	b := newSubscriptionBridge()
	run := &subscriptionRun{sessionID: "lead-session", sessions: []string{t.TempDir()}, tui: true, told: claude.HistoryKey(history)}
	own := "claude\x00u"
	run.owner.Store(&own)
	b.runs["r"] = run
	ch := run.attach()
	run.emit(ir.Event{Kind: ir.KStart})
	run.emit(ir.Event{Kind: ir.KToolStart, ID: "toolu_1", Name: "Write"})
	_ = ch // the reply goes on: no park yet
	req := &Request{Request: ir.Request{Messages: append(append(append([]ir.Message{}, history...), words), user("Describe your progress in 3-5 words."))}}
	got, why := b.branch(req, own)
	if got == nil {
		t.Fatalf("no branch while the reply streams: %s", why)
	}
	if !got.CutBefore || len(got.CutCalls) != 1 || got.CutCalls[0] != "toolu_1" {
		t.Fatalf("branch = %+v, want cut before the call toolu_1", got)
	}
}
