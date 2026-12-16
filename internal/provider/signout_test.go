package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/platform/testenv"
	"github.com/yetone/magpie/internal/provider/claude"
)

// codexSaved is a saved ChatGPT account whose sign-in has refresh.
func codexSaved(user, refresh string) savedLogin {
	b, _ := json.Marshal(map[string]any{"auth_mode": "chatgpt", "tokens": map[string]any{"access_token": "at-" + user, "refresh_token": refresh}})
	return savedLogin{Agent: "codex", User: user, Auth: b}
}

// A ChatGPT account signed out is removed from magpie and its refresh token
// revoked at OpenAI, as `codex logout` asks; a sign-in another account
// still uses, or one imported with its access token only, isn't revoked;
// and OpenAI's refusal leaves the account removed all the same.
func TestSignOutRevokesCodex(t *testing.T) {
	claudeHome(t)
	var mu sync.Mutex
	var asked []map[string]string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]string
		_ = json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, m)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	old := codexRevokeURL
	codexRevokeURL = srv.URL + "/oauth/revoke"
	t.Cleanup(func() { codexRevokeURL = old })

	imported := codexSaved("e@x.com", "r-e")
	imported.AccessOnly = true
	saveLogins(t, codexSaved("a@x.com", "r-a"), codexSaved("b@x.com", "r-shared"), codexSaved("c@x.com", "r-shared"),
		codexSaved("d@x.com", "r-d"), imported)

	signOut := func(user, state string) Revocation {
		t.Helper()
		r, err := SignOutLogin("codex", user)
		if err != nil {
			t.Fatalf("%s: %v", user, err)
		}
		if r.State != state {
			t.Fatalf("%s: %+v, want %s", user, r, state)
		}
		return r
	}
	signOut("a@x.com", revokedState)
	if len(asked) != 1 || asked[0]["token"] != "r-a" || asked[0]["token_type_hint"] != "refresh_token" || asked[0]["client_id"] != codexClientID {
		t.Fatalf("OpenAI asked %v", asked)
	}
	if r := signOut("b@x.com", skippedState); !strings.Contains(r.Reason, "c@x.com") {
		t.Errorf("skipped for %q, want c@x.com's sign-in named", r.Reason)
	}
	signOut("e@x.com", skippedState)
	if len(asked) != 1 {
		t.Fatalf("asked for a shared or imported sign-in: %v", asked)
	}
	status = http.StatusInternalServerError
	if r := signOut("d@x.com", failedState); !strings.Contains(r.Reason, "500") {
		t.Errorf("failed for %q, want OpenAI's answer", r.Reason)
	}
	var left []string
	for _, l := range readLogins() {
		left = append(left, l.User)
	}
	if len(left) != 1 || left[0] != "c@x.com" {
		t.Fatalf("logins.json keeps %v, want c@x.com alone", left)
	}
}

// A signed-out account takes the settings the user gave it with it, and
// the agent set to use it; another account's stay.
func TestSignOutClearsAccountSettings(t *testing.T) {
	claudeHome(t)
	saveLogins(t, codexSaved("a@x.com", ""), codexSaved("b@x.com", ""))
	if err := store(file{Providers: []Provider{{ID: "codex",
		AccountCaps:    map[string]float64{"a@x.com": 50, "b@x.com": 60},
		AccountNames:   map[string]string{"a@x.com": "Work"},
		AccountProxies: map[string]string{"a@x.com": "direct"},
		AccountWeights: map[string]int{"a@x.com": 3, "b@x.com": 2},
		AgentAccounts:  map[string]string{"codex": LoginID("codex", "a@x.com")},
	}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := SignOutLogin("codex", "A@x.com"); err != nil {
		t.Fatal(err)
	}
	f, err := read()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range f.Providers {
		if p.ID != "codex" {
			continue
		}
		if len(p.AccountCaps) != 1 || p.AccountCaps["b@x.com"] != 60 || len(p.AccountWeights) != 1 {
			t.Errorf("caps %v, weights %v: want b@x.com's alone", p.AccountCaps, p.AccountWeights)
		}
		if len(p.AccountNames)+len(p.AccountProxies)+len(p.AgentAccounts) != 0 {
			t.Errorf("a@x.com's name %v, proxy %v, agents %v kept", p.AccountNames, p.AccountProxies, p.AgentAccounts)
		}
		return
	}
	t.Fatal("codex's settings gone with the account")
}

// A Claude sign-in is ended by Claude Code's own `claude auth logout`, run
// in a folder holding that sign-in alone, which goes as it ends; Claude
// Code's word that Anthropic didn't confirm it is a failure.
func TestClaudeLogout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for Claude Code")
	}
	claudeHome(t)
	said := filepath.Join(t.TempDir(), "said")
	t.Setenv("MAGPIE_TEST_SAID", said)
	cli := func(t *testing.T, answer string) claude.CLI {
		path := filepath.Join(t.TempDir(), "claude")
		testenv.Program(t, path, `#!/bin/sh
[ "$1 $2" = "auth logout" ] || { echo "asked $*"; exit 2; }
grep -q rt-1 "$CLAUDE_CONFIG_DIR/.credentials.json" || { echo "no sign-in"; exit 3; }
echo "$CLAUDE_CONFIG_DIR" > "$MAGPIE_TEST_SAID"
echo "`+answer+`"
`)
		return claude.CLI{Path: path}
	}
	auth := json.RawMessage(`{"claudeAiOauth":{"accessToken":"at-1","refreshToken":"rt-1","expiresAt":` +
		strconv.FormatInt(time.Now().Add(time.Hour).UnixMilli(), 10) + `}}`)
	ctx := context.Background()

	if err := claudeLogout(ctx, cli(t, "Successfully logged out from your Anthropic account."), auth, ""); err != nil {
		t.Fatalf("revoked: %v", err)
	}
	b, err := os.ReadFile(said)
	if err != nil {
		t.Fatalf("Claude Code not run: %v", err)
	}
	if dir := strings.TrimSpace(string(b)); !strings.HasPrefix(filepath.Base(dir), claudeSignOutPrefix) {
		t.Fatalf("run in %s", dir)
	} else if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("its folder, with the sign-in, left: %v", err)
	}

	err = claudeLogout(ctx, cli(t, "Logged out on this computer, but Anthropic didn't confirm the login was revoked."), auth, "")
	if err == nil || !strings.Contains(err.Error(), "didn't confirm") {
		t.Fatalf("unconfirmed: %v", err)
	}
}
