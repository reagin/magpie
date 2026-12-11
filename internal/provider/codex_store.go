package provider

// Codex's own sign-in, where Codex keeps it (#2367, #2312, Dony2050).
//
// Codex 0.162's config.toml says where (codex-rs/login/src/auth/storage.rs,
// codex-rs/config/src/types.rs): cli_auth_credentials_store "file" (the
// default) is auth.json in CODEX_HOME; "keyring" is the system keyring
// alone; "auto" is the keyring, else auth.json, read and saved in that
// order; "ephemeral" is Codex's memory. With [features]
// secret_auth_storage on (the default on Windows), keyring and auto mean
// Codex's encrypted auth storage instead.
//
// magpie reads and writes auth.json alone: keyring reads as unknown, auto
// as auth.json, which is what Codex falls back to.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/provider/codex"
)

// codexStore is where a Codex sign-in was read from, so that a refresh
// writes its rotated tokens back there.
type codexStore struct {
	home string
}

func (s codexStore) file() string { return filepath.Join(s.home, "auth.json") }

// readCodexLogin is Codex's sign-in under home as Codex would load it,
// and where it came from. fs.ErrNotExist (wrapped or not): signed out,
// as far as magpie can see. *codex.StoreError: kept where magpie doesn't
// read it, so not known. A config.toml that doesn't read leaves auth.json
// read as before there was a setting (Codex itself wouldn't start), and
// nothing is saved over it (saveCodexLogin).
func readCodexLogin(home string) ([]byte, codexStore, error) {
	st := codexStore{home: home}
	if discoveryOff() {
		return nil, st, errAccountDiscoveryOff
	}
	s, err := codex.ReadCodexStoreSetting(home)
	if err != nil {
		b, err := readAccountFile(st.file())
		return b, st, err
	}
	cfg := filepath.Join(home, "config.toml")
	switch s.Mode {
	case "ephemeral", "keyring":
		return nil, st, &codex.StoreError{Setting: s, Config: cfg}
	case "auto":
		// a store magpie doesn't read: auth.json is there only when Codex
		// is on its fallback (a save to the store removes it)
		b, err := readAccountFile(st.file())
		if errors.Is(err, fs.ErrNotExist) {
			return nil, st, &codex.StoreError{Setting: s, Config: cfg}
		}
		return b, st, err
	}
	b, err := readAccountFile(st.file())
	return b, st, err
}

// write puts a sign-in back where it was read from: rotated tokens, every
// other field as it was. auth.json is the user's own sign-in, which Codex
// CLI and the Codex app read: written beside it, flushed and renamed in,
// never truncated in place (#2239, #1505).
func (s codexStore) write(b []byte) error {
	if discoveryOff() {
		return errAccountDiscoveryOff
	}
	return writePrivate(s.file(), append(bytes.TrimSpace(b), '\n'))
}

// saveCodexLogin makes b the sign-in Codex goes by (a switch, or the
// first sign-in in magpie), in the store its config.toml names; a store
// magpie doesn't read is left as it is.
func saveCodexLogin(home string, b []byte) error {
	if discoveryOff() {
		return errAccountDiscoveryOff
	}
	s, err := codex.ReadCodexStoreSetting(home)
	if err != nil {
		return fmt.Errorf("where Codex keeps its sign-in isn't known (%v); nothing was changed", err)
	}
	st := codexStore{home: home}
	cfg := filepath.Join(home, "config.toml")
	switch s.Mode {
	case "ephemeral", "keyring":
		return &codex.StoreError{Setting: s, Config: cfg}
	case "auto":
		// a store magpie doesn't read: only a Codex on its file fallback
		// goes by auth.json
		if _, err := os.Stat(st.file()); err != nil {
			return &codex.StoreError{Setting: s, Config: cfg}
		}
	}
	return st.write(b)
}

// deleteCodexLogin signs Codex out, as `codex logout` does: auth.json
// goes.
func deleteCodexLogin(home string) error {
	if discoveryOff() {
		return errAccountDiscoveryOff
	}
	s, err := codex.ReadCodexStoreSetting(home)
	if err != nil {
		return fmt.Errorf("where Codex keeps its sign-in isn't known (%v); nothing was changed", err)
	}
	switch s.Mode {
	case "ephemeral", "keyring":
		return &codex.StoreError{Setting: s, Config: filepath.Join(home, "config.toml")}
	}
	defer filememo.Forget()
	if err := os.Remove(filepath.Join(home, "auth.json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// CodexSignIn is the sign-in Codex goes by under its home dir, from
// wherever its config.toml has it kept (readCodexLogin); ok is false for
// none, or one magpie couldn't read. Agents' wiring reads it here.
func CodexSignIn(dir string) (b []byte, ok bool) {
	b, _, err := readCodexLogin(dir)
	return b, err == nil
}

// CodexSignInKnown is CodexSignIn with whether the read says anything at
// all. A sign-in that isn't there (no auth.json: codex logout) or is kept
// where magpie doesn't read is known, ok false. One that couldn't be
// read, or doesn't parse, is not: Codex rewrites auth.json in place when
// it refreshes its tokens (codex-rs FileAuthStorage::save opens it with
// truncate), so a read in that moment finds it empty or cut off. known
// false says nothing of the sign-in either way.
func CodexSignInKnown(dir string) (b []byte, ok, known bool) {
	b, _, err := readCodexLogin(dir)
	if err != nil {
		var se *codex.StoreError
		gone := errors.Is(err, fs.ErrNotExist) || errors.Is(err, errAccountDiscoveryOff) || errors.As(err, &se)
		return nil, false, gone
	}
	if !json.Valid(b) {
		return nil, false, false
	}
	return b, true, true
}
