package provider

// A sign-in finished from a browser on another computer, as every one on
// the gateway is: the card takes what a user copies, in every shape (the
// whole address, with or without http://, Claude's code page's address,
// the code on its own or as code#state), and a failed exchange says the
// vendor's page was done.

import (
	"encoding/json"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/platform/testenv"
)

// listenerOf is the port the `claude auth login` of sign-in id waits for
// the browser on, as read from the link it opened.
func listenerOf(t *testing.T, id string) string {
	t.Helper()
	signIns.Lock()
	s := signIns.m[id]
	signIns.Unlock()
	if s == nil {
		t.Fatalf("no sign-in %s", id)
	}
	s.mu.Lock()
	cl := s.claude
	s.mu.Unlock()
	deadline := time.Now().Add(20 * time.Second)
	for {
		cl.Mu.Lock()
		port := cl.Port
		cl.Mu.Unlock()
		if port != "" {
			return port
		}
		if time.Now().After(deadline) {
			t.Fatal("the opened link was never read")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// refusedAtOnce pastes raw and wants it refused, without waiting on a
// sign-in it can't finish.
func refusedAtOnce(t *testing.T, id, raw string) {
	t.Helper()
	got := make(chan error, 1)
	go func() { got <- SubmitSignInCallback(id, raw) }()
	select {
	case err := <-got:
		if err == nil {
			t.Fatalf("%q was taken", raw)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("%q was handed to the sign-in instead of refused", raw)
	}
}

// editClaude rewrites the fake `claude auth login` at exe, each old text
// to its new one.
func editClaude(t *testing.T, exe string, edits map[string]string) {
	t.Helper()
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)
	for old, now := range edits {
		if !strings.Contains(script, old) {
			t.Fatalf("the fake has no %q", old)
		}
		script = strings.Replace(script, old, now, 1)
	}
	testenv.Program(t, exe, script)
}

// printedLink is the code page's link the fake `claude auth login` prints.
var printedLink = "https://claude.com/cai/oauth/authorize?code=true&" + url.Values{"redirect_uri": {"https://platform.claude.com/oauth/code/callback"}, "state": {"st"}}.Encode()

func TestClaudePasteTakesEveryShape(t *testing.T) {
	for _, c := range []struct {
		name    string
		printed bool // Claude Code printed its code page's link: the card's is that
		paste   func(port string) string
	}{
		{"the code alone", true, func(string) string { return "the-code" }},
		{"code#state", true, func(string) string { return "the-code#st" }},
		{"the code page's address", true, func(string) string {
			return "https://platform.claude.com/oauth/code/callback?code=the-code&state=st"
		}},
		{"the listener's address without http://", true, func(port string) string {
			return "localhost:" + port + "/callback?code=the-code&state=st"
		}},
		{"the code alone, for the opened link", false, func(string) string { return "the-code" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			claudeHome(t)
			noAnthropic(t)
			exe := fakeClaudeLogin(t, fakeClaudeAccount{email: "shape@example.com", plan: "max", refresh: "sk-ant-ort01-shape"}, "", true)
			if !c.printed {
				editClaude(t, exe, map[string]string{`echo "If the browser didn't open, visit: ` + printedLink + `"`: ""})
			}
			st, err := StartSignIn("claude")
			if err != nil {
				t.Fatal(err)
			}
			if st.PasteCode != c.printed || st.PasteCallback == c.printed {
				t.Fatalf("state %+v", st)
			}
			if err := SubmitSignInCallback(st.ID, "  "+c.paste(listenerOf(t, st.ID))+"\n"); err != nil {
				t.Fatal(err)
			}
			if st = waitDone(t, st.ID); st.State != "done" || st.User != "shape@example.com" {
				t.Fatalf("state %+v", st)
			}
		})
	}
}

// What isn't this sign-in's is refused at once: a code#state, a code
// page's address or a listener's address with another state, another
// host, a sentence.
func TestClaudePasteRefusesAnotherSignIns(t *testing.T) {
	claudeHome(t)
	noAnthropic(t)
	fakeClaudeLogin(t, fakeClaudeAccount{email: "x@example.com", plan: "max", refresh: "sk-ant-ort01-x"}, "", true)
	st, err := StartSignIn("claude")
	if err != nil {
		t.Fatal(err)
	}
	defer CancelSignIn(st.ID)
	port := listenerOf(t, st.ID)
	for _, bad := range []string{
		"the-code#another",
		"https://platform.claude.com/oauth/code/callback?code=the-code&state=another",
		"http://localhost:" + port + "/callback?code=the-code&state=another",
		"https://evil.example/oauth/code/callback?code=the-code&state=st",
		"not a code",
		"",
	} {
		refusedAtOnce(t, st.ID, bad)
	}
	if cur, _ := SignInStatus(st.ID); cur.State != "waiting" {
		t.Fatalf("state %+v", cur)
	}
}

// Claude Code's token exchange failing after the browser was done: the
// sign-in says the page was done (afterPage), with Claude Code's own words
// and the proxy's hint, for both of its wordings.
func TestClaudeFailedExchangeSaysThePageWasDone(t *testing.T) {
	for _, line := range []string{
		"Login failed: connect ECONNREFUSED 127.0.0.1:9",
		ccProxyEnded,
	} {
		t.Run(line, func(t *testing.T) {
			claudeHome(t)
			noAnthropic(t)
			exe := fakeClaudeLogin(t, fakeClaudeAccount{email: "f@example.com", plan: "max", refresh: "sk-ant-ort01-f"}, "", true)
			testenv.Program(t, filepath.Join(filepath.Dir(exe), "exchange"), "#!/bin/sh\necho \""+line+"\"\nexit 1\n")
			st, err := StartSignIn("claude")
			if err != nil {
				t.Fatal(err)
			}
			finishInBrowser(t, st, "the-code")
			st = waitDone(t, st.ID)
			if st.State != "failed" || !strings.HasPrefix(st.Error, line) {
				t.Fatalf("state %+v", st)
			}
			if b, _ := json.Marshal(st); !strings.Contains(string(b), `"afterPage":true`) {
				t.Fatalf("not said to be after the page: %s", b)
			}
		})
	}
}

// ChatGPT's sign-in takes the code on its own, code#state, and the
// address without its http://, as well as the whole address; another
// sign-in's state is refused with nothing traded.
func TestCodexPasteTakesEveryShape(t *testing.T) {
	for _, c := range []struct {
		name  string
		paste func(st SignInState) string
	}{
		{"the code alone", func(SignInState) string { return "cx" }},
		{"code#state", func(st SignInState) string {
			u, _ := url.Parse(st.URL)
			return "cx#" + u.Query().Get("state")
		}},
		{"the address without http://", func(st SignInState) string {
			return strings.TrimPrefix(callbackAddress(t, st, "cx", ""), "http://")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			claudeHome(t)
			trades := fakeCodexTokens(t, nil)
			st, err := StartSignIn("codex")
			if err != nil {
				t.Fatal(err)
			}
			defer CancelSignIn(st.ID)
			refusedAtOnce(t, st.ID, "cx#another")
			if n := trades.Load(); n != 0 {
				t.Fatalf("%d trades for another sign-in's code", n)
			}
			if err := SubmitSignInCallback(st.ID, c.paste(st)); err != nil {
				t.Fatal(err)
			}
			if st, _ = SignInStatus(st.ID); st.State != "done" || st.User != "cx@example.com" {
				t.Fatalf("state %+v", st)
			}
		})
	}
}

// ChatGPT's token endpoint unreachable once the page was done: the card
// says magpie couldn't reach it, and that the page was done, not Go's
// `Post "…": dial tcp …`.
func TestCodexUnreachableExchangeSaysSo(t *testing.T) {
	claudeHome(t)
	fakeCodexTokens(t, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := ln.Addr().String()
	ln.Close()
	codexTokenURL = "http://" + dead + "/oauth/token"
	st, err := StartSignIn("codex")
	if err != nil {
		t.Fatal(err)
	}
	defer CancelSignIn(st.ID)
	if err := SubmitSignInCallback(st.ID, callbackAddress(t, st, "cx", "")); err == nil {
		t.Fatal("finished with no token endpoint")
	}
	st, _ = SignInStatus(st.ID)
	if st.State != "failed" || !strings.HasPrefix(st.Error, "magpie couldn't reach "+dead) {
		t.Fatalf("state %+v", st)
	}
	if b, _ := json.Marshal(st); !strings.Contains(string(b), `"afterPage":true`) {
		t.Fatalf("not said to be after the page: %s", b)
	}
}

// From Claude Code 2.1.341 the code page's link it prints is
// claude.ai/oauth/authorize?z-<challenge>, with no state, printed before
// it asks Anthropic anything, so the code that page shows carries a state
// magpie never saw after its #. Claude Code types in whatever it is
// given, and the token exchange decides: the code is typed in as given,
// and a code alone, whose state no one here knows, asks for the part
// after its #.
func TestClaudeShortLinkCodeIsTaken(t *testing.T) {
	for _, c := range []struct {
		name  string
		paste string
	}{
		{"code#state", "the-code#page-state"},
		{"the code page's address", "https://platform.claude.com/oauth/code/callback?code=the-code&state=page-state"},
	} {
		t.Run(c.name, func(t *testing.T) {
			claudeHome(t)
			noAnthropic(t)
			exe := fakeClaudeLogin(t, fakeClaudeAccount{email: "vps@example.com", plan: "max", refresh: "sk-ant-ort01-vps"}, "", true)
			editClaude(t, exe, map[string]string{
				"visit: " + printedLink: "visit:\"\necho \"https://claude.ai/oauth/authorize?z-the-challenge",
				"'the-code#st'":         "'the-code#page-state'",
			})
			st, err := StartSignIn("claude")
			if err != nil {
				t.Fatal(err)
			}
			if !st.PasteCode || st.URL != "https://claude.ai/oauth/authorize?z-the-challenge" {
				t.Fatalf("state %+v", st)
			}
			refusedAtOnce(t, st.ID, "the-code")
			if err := SubmitSignInCallback(st.ID, c.paste); err != nil {
				t.Fatal(err)
			}
			if st = waitDone(t, st.ID); st.State != "done" || st.User != "vps@example.com" {
				t.Fatalf("state %+v", st)
			}
		})
	}
}
