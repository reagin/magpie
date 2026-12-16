package gateway

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/backend/cursor"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/provider"
)

// A conversation's Runs go to Cursor with one conversation_id, which keeps
// its prompt cached where it was (#498): the client's prompt_cache_key or
// its own session names it; another key, or another conversation in one
// session, is another id; with nothing naming it each Run has a new one.
func TestCursorConversationID(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	var got []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, err := cursor.ReadConnectFrame(bufio.NewReader(r.Body))
		if err != nil {
			http.Error(w, `{"code":"invalid_argument","message":"no run"}`, 400)
			return
		}
		conv := ""
		for _, rf := range cursor.PBFields(f.Data) {
			if rf.Num == 1 {
				for _, x := range cursor.PBFields(rf.Data) {
					if x.Num == 5 {
						conv = string(x.Data)
					}
				}
			}
		}
		got = append(got, conv)
		cursorDuplex(w)
		w.Header().Set("Content-Type", "application/connect+proto")
		w.Write(cursorUpdate(1, cursor.PB{}.Str(1, "ok")))
		w.Write(cursorUpdate(14, cursor.PB{}.Varint(1, 3).Varint(2, 1)))
		w.(http.Flusher).Flush()
	}))
	defer up.Close()
	tok, ver, agent, api := cursor.Token, cursor.Version, cursor.Agent, cursor.API
	cursor.Token = func() (string, error) { return "tok", nil }
	cursor.Version = func() string { return "cli-test" }
	cursor.Agent, cursor.API = up.URL, up.URL
	defer func() { cursor.Token, cursor.Version, cursor.Agent, cursor.API = tok, ver, agent, api }()
	forgetCursorEndpoint(t)

	conv := func(from provider.Protocol, header, body string) string {
		t.Helper()
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		if header != "" {
			k, v, _ := strings.Cut(header, ": ")
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		var u ir.Usage
		serverOf(t).serveCursor(w, r, from, cursorProvider, "auto", []byte(body), &u)
		if w.Code != 200 || len(got) == 0 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		id := got[len(got)-1]
		if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(id) {
			t.Fatalf("conversation_id %q is no UUID", id)
		}
		return id
	}
	codex := func(key, first, last string) string {
		return `{"model":"x","stream":false,"prompt_cache_key":"` + key + `","input":[` +
			`{"type":"message","role":"user","content":[{"type":"input_text","text":"` + first + `"}]},` +
			`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"sure"}]},` +
			`{"type":"message","role":"user","content":[{"type":"input_text","text":"` + last + `"}]}]}`
	}

	// Codex: its thread's prompt_cache_key, turn after turn
	a1 := conv(provider.Responses, "", codex("thread-a", "fix the bug", "go on"))
	a2 := conv(provider.Responses, "", codex("thread-a", "fix the bug", "and the tests"))
	if a1 != a2 {
		t.Fatalf("one thread, two ids: %s %s", a1, a2)
	}
	if b := conv(provider.Responses, "", codex("thread-b", "fix the bug", "go on")); b == a1 {
		t.Fatal("two threads, one id")
	}

	// Claude Code: its session header; a Task agent in that session, with a
	// first message of its own, is a conversation of its own
	cc := func(first, last string) string {
		return `{"model":"x","max_tokens":10,"messages":[{"role":"user","content":"` + first + `"},` +
			`{"role":"assistant","content":"sure"},{"role":"user","content":"` + last + `"}]}`
	}
	const session = "x-claude-code-session-id: 3f0c"
	m1 := conv(provider.Anthropic, session, cc("plan it", "next"))
	m2 := conv(provider.Anthropic, session, cc("plan it", "and then"))
	if m1 != m2 {
		t.Fatalf("one session, two ids: %s %s", m1, m2)
	}
	if sub := conv(provider.Anthropic, session, cc("search the repo", "next")); sub == m1 {
		t.Fatal("a subagent shares the main conversation's id")
	}

	// nothing names the conversation: a new id each Run
	chat := `{"model":"x","messages":[{"role":"user","content":"hi"}]}`
	if conv(provider.Chat, "", chat) == conv(provider.Chat, "", chat) {
		t.Fatal("unnamed conversations share an id")
	}
}

// TurnEndedUpdate's input_tokens counts the cache read and written; Usage's
// Input is the uncached rest, and reasoning_tokens is kept (#498).
func TestCursorUsageTakesTheCacheOut(t *testing.T) {
	for _, c := range []struct {
		end  cursor.PB
		want ir.Usage
	}{
		{cursor.PB{}.Varint(1, 137300).Varint(2, 204).Varint(3, 132352).Varint(5, 90),
			ir.Usage{Input: 4948, Output: 204, CacheRead: 132352, Reasoning: 90}},
		{cursor.PB{}.Varint(1, 5000).Varint(2, 10).Varint(3, 1024).Varint(4, 2048),
			ir.Usage{Input: 1928, Output: 10, CacheRead: 1024, CacheWrite: 2048}},
		{cursor.PB{}.Varint(1, 100).Varint(2, 1),
			ir.Usage{Input: 100, Output: 1}},
		{cursor.PB{}.Varint(1, 10).Varint(2, 1).Varint(3, 64), // never below none
			ir.Usage{Input: 0, Output: 1, CacheRead: 64}},
	} {
		evs, _, _ := cursorDecoded(t, nil, cursorUpdate(1, cursor.PB{}.Str(1, "Hi")), cursorUpdate(14, c.end))
		var u *ir.Usage
		for _, ev := range evs {
			if ev.Kind == ir.KUsage {
				u = &ev.Usage
			}
		}
		if u == nil || *u != c.want {
			t.Fatalf("usage %+v, want %+v", u, c.want)
		}
		if u.Prompt() != int(cursor.PBNum(cursor.PBFields(c.end), 1)) && u.Input > 0 {
			t.Fatalf("prompt %d", u.Prompt())
		}
	}
}
