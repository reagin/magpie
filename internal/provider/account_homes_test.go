package provider

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ownHomesSetUp is a machine whose Claude Code and Codex are signed in in
// their own homes, as an earlier magpie left them, with an old saved Claude
// folder in claude-accounts; known has logins.json name both accounts.
func ownHomesSetUp(t *testing.T, known bool) (home string, vendor map[string][]byte) {
	t.Helper()
	home = claudeHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Cleanup(func() {
		ownHomes.Store(false)
		forgetClaudeCredential()
		forgetClaudeStatus()
	})
	claudeSignIn(t, home, time.Now().Add(time.Hour))
	writeFile(t, filepath.Join(home, ".claude.json"), map[string]any{
		"oauthAccount": map[string]any{"emailAddress": "own@example.com", "organizationName": "Acme"},
	})
	codexHomeDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexHomeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexHomeDir, "auth.json"), []byte(codexAuthFile("chat@example.com", "ws-1", "rt-1")), 0o600); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(filepath.Dir(Path()), "claude-accounts", "0123456789abcdef")
	writeFile(t, filepath.Join(old, ".credentials.json"), map[string]any{
		"claudeAiOauth": map[string]any{"accessToken": "sk-ant-oat01-saved", "refreshToken": "sk-ant-ort01-saved", "expiresAt": time.Now().Add(time.Hour).UnixMilli()},
	})
	if known {
		chat, ok := codexLoginIn(codexHomeDir)
		if !ok {
			t.Fatal("the Codex sign-in doesn't read")
		}
		loginsMu.Lock()
		err := writeLogins([]savedLogin{
			{Agent: "claude", User: "own@example.com · Acme", Auth: json.RawMessage(`{}`)},
			{Agent: "codex", User: chat.User, Auth: chat.Auth},
		})
		loginsMu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	}
	cursorAuth := cursorAuthFile()
	writeFile(t, cursorAuth, map[string]any{"accessToken": "cursor-at", "refreshToken": "cursor-rt"})
	vendor = map[string][]byte{}
	for _, f := range []string{filepath.Join(home, ".claude", ".credentials.json"), filepath.Join(home, ".claude.json"), filepath.Join(codexHomeDir, "auth.json"), cursorAuth} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		vendor[f] = b
	}
	return home, vendor
}

func vendorUnchanged(t *testing.T, vendor map[string][]byte) {
	t.Helper()
	for f, was := range vendor {
		if b, err := os.ReadFile(f); err != nil || !bytes.Equal(b, was) {
			t.Errorf("%s changed: %v", f, err)
		}
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return string(b)
}

// The gateway keeps the accounts in use in magpie's own folder: what an
// earlier magpie had in Claude Code's and Codex's own homes is read into
// it once, the saved Claude folders move beside it, a sign-in from then on
// lands there alone, and the vendors' homes are left as they were.
func TestOwnAccountHomesMoveInAndLeaveTheVendorsAlone(t *testing.T) {
	_, vendor := ownHomesSetUp(t, true)
	UseOwnAccountHomes()

	root := filepath.Join(filepath.Dir(Path()), "accounts")
	claude, codex := filepath.Join(root, "claude", "current"), filepath.Join(root, "codex", "current")
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != claude {
		t.Errorf("CLAUDE_CONFIG_DIR = %q, want %q", d, claude)
	}
	if d := os.Getenv("CODEX_HOME"); d != codex {
		t.Errorf("CODEX_HOME = %q, want %q", d, codex)
	}
	if s := readText(t, filepath.Join(claude, ".credentials.json")); !strings.Contains(s, "sk-ant-oat01-old") {
		t.Errorf("the Claude account in use wasn't moved in: %s", s)
	}
	profile := readText(t, filepath.Join(claude, ".claude.json"))
	if !strings.Contains(profile, "own@example.com") || !strings.Contains(profile, `"hasCompletedOnboarding": true`) {
		t.Errorf("magpie's Claude profile = %s", profile)
	}
	if s := readText(t, filepath.Join(codex, "auth.json")); !strings.Contains(s, "rt-1") {
		t.Errorf("the ChatGPT account in use wasn't moved in: %s", s)
	}
	if s := readText(t, filepath.Join(root, "claude", "0123456789abcdef", ".credentials.json")); !strings.Contains(s, "sk-ant-oat01-saved") {
		t.Errorf("the saved Claude folder wasn't moved: %s", s)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(Path()), "claude-accounts")); !os.IsNotExist(err) {
		t.Errorf("claude-accounts is still there: %v", err)
	}
	cursorAuth := filepath.Join(root, "cursor", "current", "cursor", "auth.json")
	if cursorAuthFile() != cursorAuth || readCursorToken() != "cursor-at" {
		t.Errorf("Cursor's sign-in reads from %s as %q", cursorAuthFile(), readCursorToken())
	}
	env := strings.Join(cursorEnv([]string{"XDG_CONFIG_HOME=/elsewhere", "CURSOR_CONFIG_DIR=/elsewhere/c", "PATH=/bin"}), "\n")
	if env != "PATH=/bin\nXDG_CONFIG_HOME="+filepath.Join(root, "cursor", "current") {
		t.Errorf("cursor-agent runs with %q", env)
	}
	if l, ok := liveLogin("codex"); !ok || !strings.Contains(l.User, "chat@example.com") {
		t.Errorf("the ChatGPT account in use reads as %q, %v", l.User, ok)
	}

	if err := saveCodexLogin(codexHome(), []byte(codexAuthFile("next@example.com", "ws-2", "rt-2"))); err != nil {
		t.Fatal(err)
	}
	if s := readText(t, filepath.Join(codex, "auth.json")); !strings.Contains(s, "rt-2") {
		t.Errorf("a ChatGPT sign-in didn't land in magpie's folder: %s", s)
	}
	// Cursor's sign-in goes from magpie's folder alone (ForgetLogin)
	if err := ForgetLogin("cursor", "anyone"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cursorAuth); !os.IsNotExist(err) {
		t.Errorf("Cursor is still signed in to magpie's folder: %v", err)
	}
	if err := signOutClaudeHome(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(claude, ".credentials.json")); !os.IsNotExist(err) {
		t.Errorf("the Claude account is still signed in to magpie's folder: %v", err)
	}
	if profile := readText(t, filepath.Join(claude, ".claude.json")); strings.Contains(profile, "own@example.com") {
		t.Errorf("magpie's Claude profile still names the account: %s", profile)
	}
	vendorUnchanged(t, vendor)
}

// A sign-in in the vendors' own homes that magpie never had (none of its
// accounts) is the machine's, and stays out of magpie's folder.
func TestOwnAccountHomesLeaveAnAccountMagpieNeverHad(t *testing.T) {
	_, vendor := ownHomesSetUp(t, false)
	UseOwnAccountHomes()
	root := filepath.Join(filepath.Dir(Path()), "accounts")
	for _, f := range []string{filepath.Join(root, "claude", "current", ".credentials.json"), filepath.Join(root, "codex", "current", "auth.json")} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Errorf("%s was made from the machine's own sign-in: %v", f, err)
		}
	}
	if _, ok := liveLogin("codex"); ok {
		t.Error("the machine's own Codex sign-in reads as magpie's")
	}
	vendorUnchanged(t, vendor)
}

// With magpie's own folder for the Claude account in use, an account
// signed in while that folder is empty goes in it, though another is saved
// beside it: the stand-in that kept a new sign-in out of the user's own
// signed-out Claude Code has nothing to keep it out of here.
func TestOwnAccountHomesTakeANewClaudeSignIn(t *testing.T) {
	ownHomesSetUp(t, false)
	UseOwnAccountHomes()
	cred := func(token string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"claudeAiOauth": map[string]any{
			"accessToken": token, "refreshToken": token + "-r", "expiresAt": time.Now().Add(time.Hour).UnixMilli(),
			"subscriptionType": "pro", "scopes": []string{"user:inference", "user:profile"},
		}})
		return b
	}
	loginsMu.Lock()
	err := writeLogins([]savedLogin{{Agent: "claude", User: "saved@example.com", On: true, Auth: cred("sk-ant-oat01-saved")}})
	loginsMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	profile, _ := json.Marshal(map[string]any{"emailAddress": "new@example.com"})
	using, err := addLogin(savedLogin{Agent: "claude", User: "new@example.com", Auth: cred("sk-ant-oat01-new"), Profile: profile})
	if err != nil {
		t.Fatal(err)
	}
	if !using {
		t.Error("the new account was kept beside the saved one, not put in use")
	}
	if s := readText(t, filepath.Join(filepath.Dir(Path()), "accounts", "claude", "current", ".credentials.json")); !strings.Contains(s, "sk-ant-oat01-new") {
		t.Errorf("magpie's Claude folder holds %s", s)
	}
}
