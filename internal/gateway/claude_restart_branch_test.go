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

func cleanShelfForTest(t *testing.T) {
	t.Helper()
	path := claude.ShelfPath()
	reset := func() {
		os.Remove(path)
		claude.ShelfRead.Delete(path)
	}
	reset()
	t.Cleanup(reset)
}

func shelfHas(t *testing.T, want ...string) {
	t.Helper()
	data, err := os.ReadFile(claude.ShelfPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range want {
		if !strings.Contains(string(data), text) {
			t.Fatalf("shelf does not contain %q:\n%s", text, data)
		}
	}
}

func parked(run *subscriptionRun) {
	run.mu.Lock()
	run.parkedAt = time.Now()
	run.pending = map[string]chan claude.MCPToolResult{"toolu_ask": make(chan claude.MCPToolResult)}
	run.mu.Unlock()
}

// An answer that comes after its run ended in a turn, and after the gateway
// restarted, still branches off the kept session instead of replaying the
// whole conversation.
func TestClaudeRestartEndedAnswerBranches(t *testing.T) {
	cleanShelfForTest(t)
	b := newSubscriptionBridge()
	f := newEndedFixture(t, b, "restart-ended")
	f.run.abortFor("it waited as long as it may")
	b.abortAll()
	shelfHas(t, `"call":"toolu_ask"`, `"lineSeq":1`)

	next := newSubscriptionBridge()
	t.Cleanup(next.abortAll)
	got, why := next.branch(f.answered(), f.own)
	if got == nil {
		t.Fatalf("the answer found no branch after the restart: %s", why)
	}
	if got.Cut != "a-call" || got.CutBefore || len(got.Since) != 1 || got.Since[0].Parts[0].Kind != ir.ToolResult {
		t.Fatalf("branch = cut %q before %v, %d messages told; want cut after a-call, told the result only", got.Cut, got.CutBefore, len(got.Since))
	}
}

// A run parked on the client's tool results when a forced stop ends the
// gateway leaves those results a session to continue in after the restart.
func TestClaudeRestartParkedResultsBranch(t *testing.T) {
	cleanShelfForTest(t)
	b := newSubscriptionBridge()
	f := newEndedFixture(t, b, "restart-parked")
	parked(f.run)
	b.abortAll()
	shelfHas(t, `"call":"toolu_ask"`, `"lineSeq":1`)

	next := newSubscriptionBridge()
	t.Cleanup(next.abortAll)
	got, why := next.branch(f.answered(), f.own)
	if got == nil {
		t.Fatalf("the parked run's results found no branch after the restart: %s", why)
	}
	if got.Cut != "a-call" || got.CutBefore || len(got.Since) != 1 {
		t.Fatalf("branch = cut %q before %v, %d messages told; want cut after a-call, told the result only", got.Cut, got.CutBefore, len(got.Since))
	}
}

// A turn sent again after a restart can still be cut before its first send,
// so the retry reads the conversation from the cache and is told only the
// turn.
func TestClaudeRestartRetryBranches(t *testing.T) {
	cleanShelfForTest(t)
	dir := filepath.Join(t.TempDir(), "projects", "p")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const sid = "restart-retry"
	lines := []string{
		`{"type":"user","uuid":"u1","sessionId":"` + sid + `"}`,
		`{"type":"assistant","uuid":"a1","sessionId":"` + sid + `","message":{"id":"msg_1","content":[{"type":"text","text":"turn 1"}]}}`,
		`{"type":"user","uuid":"u2","sessionId":"` + sid + `"}`,
	}
	if err := os.WriteFile(filepath.Join(dir, sid+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	user := func(text string) ir.Message {
		return ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.Text, Text: text}}}
	}
	req := &Request{
		Request: ir.Request{
			Messages: []ir.Message{
				user("the conversation so far, told at length"),
				{Role: "assistant", Parts: []ir.Part{{Kind: ir.Text, Text: "turn 1"}}},
				user("and run the tests"),
			},
		},
	}
	own := "claude\x00u"
	convKey := ""
	if keys := claude.ConversationKeys(own, req.Messages); len(keys) > 0 {
		convKey = keys[len(keys)-1]
	}
	b := newSubscriptionBridge()
	run := &subscriptionRun{
		bridge: b, token: "restart-retry",
		sessionID: sid, sessions: []string{dir},
		convKey: convKey, told: claude.HistoryKey(req.Messages), lean: req.leanPrompt,
		backLine: "a1", backMsg: "msg_1", started: time.Now(), tui: true,
	}
	run.owner.Store(&own)
	parked(run)
	b.runs[run.token] = run
	b.abortAll()
	shelfHas(t, `"backLine":"a1"`, `"backMsg":"msg_1"`)

	next := newSubscriptionBridge()
	t.Cleanup(next.abortAll)
	got := next.retryBranch(req, own)
	if got == nil {
		t.Fatal("the retry found no saved branch after the restart")
	}
	if len(got.Since) != 1 || got.Since[0].Parts[0].Text != "and run the tests" {
		t.Fatalf("the retry was told %d messages, want its turn alone", len(got.Since))
	}
}

// A shelf may hold another run of the same account, mode and history that
// belongs to a different or empty conversation. A newer one must not take
// the retry from the run whose conversation the request carries.
func TestClaudeRestartRetryKeepsConversationBoundary(t *testing.T) {
	user := func(text string) ir.Message {
		return ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.Text, Text: text}}}
	}
	req := &Request{
		Request: ir.Request{
			Messages: []ir.Message{
				user("the conversation so far"),
				{Role: "assistant", Parts: []ir.Part{{Kind: ir.Text, Text: "turn 1"}}},
				user("and run the tests"),
			},
		},
	}
	own := "claude\x00u"
	keys := claude.ConversationKeys(own, req.Messages)
	if len(keys) == 0 {
		t.Fatal("the request has no conversation key")
	}
	validConv := keys[len(keys)-1]
	otherConv := ""
	if other := claude.ConversationKeys(own, []ir.Message{user("another conversation")}); len(other) > 0 {
		otherConv = other[len(other)-1]
	}
	for _, c := range []struct {
		name string
		conv string
	}{
		{"wrong", otherConv},
		{"empty", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			cleanShelfForTest(t)
			b := newSubscriptionBridge()
			makeSession := func(token, conv string, started time.Time) (*subscriptionRun, string) {
				t.Helper()
				dir := filepath.Join(t.TempDir(), "projects", "p")
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				sid := "retry-" + token
				lines := []string{
					`{"type":"user","uuid":"u1","sessionId":"` + sid + `"}`,
					`{"type":"assistant","uuid":"` + token + `-line","sessionId":"` + sid + `","message":{"id":"` + token + `-msg","content":[{"type":"text","text":"` + token + `"}]}}`,
				}
				if err := os.WriteFile(filepath.Join(dir, sid+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				run := &subscriptionRun{
					bridge: b, token: token, sessionID: sid, sessions: []string{dir},
					convKey: conv, told: claude.HistoryKey(req.Messages), lean: req.leanPrompt,
					backLine: token + "-line", backMsg: token + "-msg", started: started, tui: true,
				}
				run.owner.Store(&own)
				parked(run)
				return run, dir
			}

			started := time.Now()
			valid, validDir := makeSession("valid", validConv, started)
			newer, _ := makeSession("newer", c.conv, started.Add(time.Minute))
			b.runs[valid.token] = valid
			b.runs[newer.token] = newer
			b.abortAll()

			next := newSubscriptionBridge()
			t.Cleanup(next.abortAll)
			got := next.retryBranch(req, own)
			if got == nil {
				t.Fatal("the retry found no saved branch after the restart")
			}
			if len(got.Sessions) != 1 || got.Sessions[0] != validDir {
				t.Fatalf("the retry used sessions %v, want the request's conversation in %s", got.Sessions, validDir)
			}
		})
	}
}
