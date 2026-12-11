package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/tidwall/gjson"
	"github.com/tidwall/jsonc"
	"github.com/yetone/magpie/internal/platform/edit"
)

const TokenEnvKey = "CLAUDE_CODE_OAUTH_TOKEN"

var TokenEnvMu sync.Mutex

// TokenRecord is what magpie last wrote to Claude Code's env: the
// token's hash, never the token.
type TokenRecord struct {
	Hash string `json:"hash"`
}

func TokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// EnvToken is CLAUDE_CODE_OAUTH_TOKEN in the env of Claude Code's
// settings.json, and whether it is set there. A file that can't be read
// is an error: what it holds is unknown.
func EnvToken() (string, bool, error) {
	path := SettingsFile()
	raw, err := edit.Read(path)
	if err != nil {
		return "", false, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", false, nil
	}
	stripped := jsonc.ToJSON(raw)
	if !json.Valid(stripped) {
		return "", false, fmt.Errorf("%s can't be read", path)
	}
	v := gjson.GetBytes(stripped, "env."+TokenEnvKey)
	return v.String(), v.Exists(), nil
}

// ErrClaudeOwnToken: the user set CLAUDE_CODE_OAUTH_TOKEN in Claude
// Code's settings.json themselves.
const ErrClaudeOwnToken = "Claude Code's %s sets CLAUDE_CODE_OAUTH_TOKEN of your own, which Claude Code uses over any account magpie switches it to; magpie leaves it as it is. Take it out there to switch Claude Code here."

// SettingsPrivate makes Claude Code's settings.json readable by its
// owner alone before a token goes in it. Claude Code writes the file 0644,
// and edit.SetJSON keeps a file's mode, so a long-lived subscription token
// would sit where every other account on the computer can read it, unlike
// the sign-in Claude Code keeps in .credentials.json (0600). A file that
// isn't there yet is made 0600 first, so the token
// is never in a file anyone else can read, not even for a moment.
func SettingsPrivate(path string) error {
	target, err := edit.Target(path) // a symlink's target holds the token
	if err != nil {
		return err
	}
	st, err := os.Stat(target)
	if errors.Is(err, os.ErrNotExist) {
		f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		if _, err := f.WriteString("{}\n"); err != nil {
			f.Close()
			return err
		}
		return f.Close()
	}
	if err != nil {
		return err
	}
	if perm := st.Mode().Perm(); perm&0o077 != 0 {
		return os.Chmod(target, perm&^0o077)
	}
	return nil
}
