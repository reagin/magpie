package provider

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// A store magpie doesn't read (keyring, Codex's encrypted auth storage,
// its memory) is neither read nor written; auto goes by auth.json while
// Codex is on that fallback; a config.toml that doesn't parse is read as
// auth.json, as before, and nothing is saved over it.
func TestCodexStoreNotReadIsLeftAlone(t *testing.T) {
	home := signIn(t)
	dir := filepath.Join(home, ".codex")
	auth := filepath.Join(dir, "auth.json")
	signedIn, err := os.ReadFile(auth)
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(auth)
	login := []byte(`{"tokens":{"access_token":"x"}}`)
	for name, config := range map[string]string{
		"keyring":   "cli_auth_credentials_store = \"keyring\"\n",
		"encrypted": "cli_auth_credentials_store = \"keyring\"\n[features]\nsecret_auth_storage = true\n",
		"ephemeral": "cli_auth_credentials_store = \"ephemeral\"\n",
		"auto":      "cli_auth_credentials_store = \"auto\"\n",
	} {
		os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0o600)
		if _, ok := codexAccount(home); ok {
			t.Errorf("%s: read as signed in", name)
		}
		if err := saveCodexLogin(dir, login); err == nil {
			t.Errorf("%s: saved", name)
		}
		if _, err := os.Stat(auth); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s: auth.json written: %v", name, err)
		}
	}

	os.WriteFile(filepath.Join(dir, "config.toml"), []byte("cli_auth_credentials_store = \"auto\"\n"), 0o600)
	os.WriteFile(auth, signedIn, 0o600)
	if _, ok := codexAccount(home); !ok {
		t.Error("auto: auth.json, Codex's fallback, not read")
	}

	os.WriteFile(auth, login, 0o600)
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte("cli_auth_credentials_store = [\n"), 0o600)
	if b, ok := CodexSignIn(dir); !ok || string(b) != string(login) {
		t.Fatalf("config.toml not parsed: auth.json not read: %s", b)
	}
	if err := saveCodexLogin(dir, []byte(`{"tokens":{"access_token":"y"}}`)); err == nil {
		t.Fatal("saved while where Codex keeps it isn't known")
	}
	if b, _ := os.ReadFile(auth); string(b) != string(login) {
		t.Fatalf("auth.json written over: %s", b)
	}
}

// A read of Codex's sign-in that fails, or finds auth.json caught while
// Codex rewrites it in place (empty, cut off), is unknown; none there
// (codex logout) and a store magpie doesn't read are known.
func TestCodexSignInKnown(t *testing.T) {
	home := signIn(t)
	dir := filepath.Join(home, ".codex")
	auth := filepath.Join(dir, "auth.json")
	whole, err := os.ReadFile(auth)
	if err != nil {
		t.Fatal(err)
	}
	check := func(when string, wantOK, wantKnown bool) {
		t.Helper()
		if _, ok, known := CodexSignInKnown(dir); ok != wantOK || known != wantKnown {
			t.Fatalf("%s: ok %v known %v, want %v %v", when, ok, known, wantOK, wantKnown)
		}
	}
	check("signed in", true, true)
	for _, mid := range []string{"", string(whole[:len(whole)/2])} {
		os.WriteFile(auth, []byte(mid), 0o600)
		check("auth.json mid-rewrite: "+mid, false, false)
	}
	os.Remove(auth)
	check("logged out", false, true)

	os.WriteFile(filepath.Join(dir, "config.toml"), []byte("cli_auth_credentials_store = \"keyring\"\n"), 0o600)
	check("keyring", false, true)
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte("cli_auth_credentials_store = \"ephemeral\"\n"), 0o600)
	check("ephemeral", false, true)
}
