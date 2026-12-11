package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/platform/testenv"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/provider/cursor"
)

// An account signed in while magpie runs gets its vendor's list the next
// time the providers are listed, not only after Refresh (#204: WorkBuddy's
// models incomplete when first added, all of them after Refresh; Codex is
// the built-in signed in here). One whose list couldn't be had isn't asked
// again on each listing.
func TestFetchNewAccount(t *testing.T) {
	isolate(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	newFetches.Lock()
	newFetches.m = map[string]time.Time{}
	newFetches.Unlock()

	var asked atomic.Int32
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backend-api/codex/models" {
			w.WriteHeader(404)
			return
		}
		asked.Add(1)
		if down.Load() {
			w.WriteHeader(502)
			return
		}
		w.Write(codexListOf("gpt-6-luna", "gpt-6-astra", "gpt-6-sol"))
	}))
	defer srv.Close()
	codexListedAt(t, srv.URL)

	ids := func() map[string]bool {
		p, err := Find("codex")
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, m := range p.Available() {
			out[m.ID] = true
		}
		return out
	}

	// nothing signed in yet: nothing asked, and nothing missing
	if FetchNew(time.Second) {
		t.Fatal("missing a list with no account")
	}
	if n := asked.Load(); n != 0 {
		t.Fatalf("asked %d times with no account", n)
	}

	// Codex signs itself in while magpie runs
	codexSignedIn(t, home)
	if ids()["gpt-6-luna"] {
		t.Fatal("the vendor's model listed before its list was fetched")
	}
	if FetchNew(5 * time.Second) {
		t.Fatal("a list fetched said missing")
	}
	got := ids()
	if !got["gpt-6-luna"] || !got["gpt-6-astra"] || !got["gpt-6-sol"] {
		t.Fatalf("after FetchNew: %v", got)
	}
	FetchNew(5 * time.Second)
	if n := asked.Load(); n != 1 {
		t.Fatalf("a fetched list asked for again: %d", n)
	}

	// a list that can't be had is asked for once, and again only later
	if err := catalog.SaveLive("codex", "", nil); err != nil {
		t.Fatal(err)
	}
	newFetches.Lock()
	newFetches.m = map[string]time.Time{}
	newFetches.Unlock()
	down.Store(true)
	// missing both times: when it failed, and while it waits to ask again,
	// so the terminal and magpie serve try once more later (#1789)
	if !FetchNew(5 * time.Second) {
		t.Fatal("a list that failed not said missing")
	}
	if !FetchNew(5 * time.Second) {
		t.Fatal("a list waiting to be asked again not said missing")
	}
	if n := asked.Load(); n != 2 {
		t.Fatalf("a failing vendor asked %d times, want once more", n-1)
	}
	oldRetry := newFetchRetry
	newFetchRetry = 0
	defer func() { newFetchRetry = oldRetry }()
	down.Store(false)
	if FetchNew(5 * time.Second) {
		t.Fatal("missing after the list came")
	}
	if n := asked.Load(); n != 3 || !ids()["gpt-6-luna"] {
		t.Fatalf("not asked again after the retry time: %d %v", n, ids())
	}
}

// codexSignedIn signs Codex in under home, with no list of its own kept:
// a built-in account whose list magpie fetches.
func codexSignedIn(t *testing.T, home string) {
	t.Helper()
	exp := float64(time.Now().Add(24 * time.Hour).Unix())
	writeFile(t, filepath.Join(home, ".codex", "auth.json"), map[string]any{
		"auth_mode": "chatgpt",
		"tokens": map[string]any{
			"id_token":      fakeJWT(map[string]any{"email": "me@example.com", "https://api.openai.com/auth": map[string]any{"chatgpt_plan_type": "pro", "chatgpt_account_id": "acct-1"}}),
			"access_token":  fakeJWT(map[string]any{"exp": exp}),
			"refresh_token": "r", "account_id": "acct-1",
		},
	})
	forgetAccountCaches()
}

// codexListedAt points Codex's models list at a test's server, and keeps
// the machine's own Codex CLI out of the version it is asked with.
func codexListedAt(t *testing.T, base string) {
	t.Helper()
	oldBase, oldExe := CodexBase, codex.Executable
	CodexBase = base + "/backend-api/codex"
	codex.Executable = func() string { return "" }
	t.Cleanup(func() { CodexBase, codex.Executable = oldBase, oldExe })
}

// codexListOf is ChatGPT's answer listing the models named.
func codexListOf(ids ...string) []byte {
	var ms []map[string]any
	for i, id := range ids {
		ms = append(ms, map[string]any{"slug": id, "display_name": id, "visibility": "list", "priority": i + 1})
	}
	b, _ := json.Marshal(map[string]any{"models": ms})
	return b
}

// A CLI asked who is signed in for the first time, answering after a look's
// wait, is waited for: `cursor-agent about` asks Cursor's servers, and at a
// start with nothing kept from before it answered after the look, so the
// terminal and magpie serve offered Cursor's fallback Auto alone (#1789).
func TestFetchNewWaitsForASlowSignIn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake cursor-agent is a shell script")
	}
	isolate(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	newFetches.Lock()
	newFetches.m = map[string]time.Time{}
	newFetches.Unlock()
	exe := filepath.Join(home, "cursor-agent")
	testenv.Program(t, exe, `#!/bin/sh
case "$1" in
about) /bin/sleep 1; echo '{"userEmail":"cursor@example.com","subscriptionTier":"pro"}' ;;
models) printf 'Available models\n\nauto - Auto (default)\ncomposer-2.5 - Composer 2.5\n' ;;
*) exit 1 ;;
esac
`)
	wasExe, wasOut, wasFirst := cursor.Executable, cursorSignedOut, firstAsk
	cursor.Executable = func() string { return exe }
	cursorSignedOut = func() bool { return false }
	firstAsk = 10 * time.Millisecond // the look gives up before `about` answers
	t.Cleanup(func() {
		cursor.Executable, cursorSignedOut, firstAsk = wasExe, wasOut, wasFirst
		ForgetAccounts()
	})
	ForgetAccounts()

	if FetchNew(time.Minute) {
		t.Fatal("Cursor's list said missing")
	}
	p, err := Find("cursor")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range p.Available() {
		ids = append(ids, m.ID)
	}
	if !slices.Contains(ids, "composer-2.5") {
		t.Fatalf("FetchNew didn't wait for cursor-agent about: %v", ids)
	}
}

// A CLI that answers while the accounts are listed, after its look gave up
// waiting, has its account's list fetched in the same pass: with nothing
// left to wait on, awaitIdentities didn't wait, and the account it said is
// signed in was missing from the list read before (yetone on #1147). The
// look starts the ask and goes on; the ask answers at once, most often
// while the other accounts are still being listed, or else is waited for.
func TestFetchNewListsAgainForAnAnswerWhileListing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake cursor-agent is a shell script")
	}
	isolate(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	newFetches.Lock()
	newFetches.m = map[string]time.Time{}
	newFetches.Unlock()
	exe := filepath.Join(home, "cursor-agent")
	testenv.Program(t, exe, `#!/bin/sh
case "$1" in
models) printf 'Available models\n\nauto - Auto (default)\ncomposer-2.5 - Composer 2.5\n' ;;
*) exit 1 ;;
esac
`)
	wasExe, wasOut, wasCursor := cursor.Executable, cursorSignedOut, cursorStatus
	cursor.Executable = func() string { return exe }
	cursorSignedOut = func() bool { return false }
	t.Cleanup(func() {
		cursorStatus, cursor.Executable, cursorSignedOut = wasCursor, wasExe, wasOut
		ForgetAccounts()
	})
	ForgetAccounts()

	// Cursor's look gave up waiting already, so the first listing leaves
	// it out
	cursorStatus = &cliIdentity{name: "cursor-test", exe: func() string { return exe }, read: true, waited: true,
		ask: func() (string, string, bool, error) { return "cursor@example.com", "pro", true, nil }}

	if FetchNew(time.Minute) {
		t.Fatal("Cursor's list said missing")
	}
	p, err := Find("cursor")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range p.Available() {
		ids = append(ids, m.ID)
	}
	if !slices.Contains(ids, "composer-2.5") {
		t.Fatalf("Cursor's list not fetched in the pass its CLI answered in: %v", ids)
	}
}
