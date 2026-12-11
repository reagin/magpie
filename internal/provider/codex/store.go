package codex

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"runtime"

	"github.com/yetone/magpie/internal/platform/edit"
	"github.com/yetone/magpie/internal/platform/filememo"
)

// secretAuthStorageDefault is Codex's default for [features]
// secret_auth_storage: cfg!(windows) (codex-rs/features/src/lib.rs)
var secretAuthStorageDefault = runtime.GOOS == "windows"

// codexStoreSetting is what config.toml in a Codex home says of where
// the sign-in is kept.
type codexStoreSetting struct {
	Mode    string // file, keyring, auto or ephemeral
	Secrets bool   // [features] secret_auth_storage
}

// ReadCodexStoreSetting reads config.toml as Codex does: no file or no
// key is "file". A file that doesn't parse, or a value Codex doesn't
// know (it would refuse to start), is an error: where the sign-in is
// isn't known.
func ReadCodexStoreSetting(home string) (codexStoreSetting, error) {
	path := filepath.Join(home, "config.toml")
	s, err := filememo.Read("codex credential store", path, func(b []byte) (codexStoreSetting, error) {
		var c struct {
			Store    string         `toml:"cli_auth_credentials_store"`
			Features map[string]any `toml:"features"`
		}
		if err := edit.UnmarshalTOML(edit.TOMLWithout(b, "projects"), &c); err != nil {
			return codexStoreSetting{}, fmt.Errorf("%s doesn't read as TOML", path)
		}
		s := codexStoreSetting{Mode: c.Store, Secrets: secretAuthStorageDefault}
		if v, ok := c.Features["secret_auth_storage"].(bool); ok {
			s.Secrets = v
		}
		return s, nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return codexStoreSetting{Mode: "file", Secrets: secretAuthStorageDefault}, nil
	}
	if err != nil {
		return codexStoreSetting{}, err
	}
	switch s.Mode {
	case "":
		s.Mode = "file"
	case "file", "keyring", "auto", "ephemeral":
	default:
		return codexStoreSetting{}, fmt.Errorf("cli_auth_credentials_store = %q in %s isn't one Codex knows", s.Mode, path)
	}
	return s, nil
}

// where names the store keyring and auto mean.
func (s codexStoreSetting) where() string {
	if s.Secrets {
		return "Codex's encrypted auth storage (features.secret_auth_storage)"
	}
	return "the system keyring"
}

// StoreError: Codex keeps its sign-in where magpie doesn't read it,
// so whether it is signed in, and to whom, isn't known.
type StoreError struct {
	Setting codexStoreSetting
	Config  string
}

func (e *StoreError) Error() string {
	if e.Setting.Mode == "ephemeral" {
		return fmt.Sprintf("Codex keeps its sign-in in its own memory (cli_auth_credentials_store = \"ephemeral\" in %s), which no other program can read", e.Config)
	}
	return fmt.Sprintf("Codex keeps its sign-in in %s (cli_auth_credentials_store = %q in %s), which magpie doesn't read", e.Setting.where(), e.Setting.Mode, e.Config)
}
