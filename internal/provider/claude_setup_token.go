package provider

// A Claude account added by a setup-token: the long-lived token `claude
// setup-token` prints, which Claude Code takes in CLAUDE_CODE_OAUTH_TOKEN.
// magpie keeps it in logins.json as it keeps a sign-in, and hands it to the
// real Claude Code, in that variable, for runs in the account's own config
// directory only (ClaudeDirToken); it never asks Anthropic anything with it.
//
// What such a token can't do: it has the inference scope only, so Claude
// Code tells no email, plan or organization for it (`auth status` says
// "oauth_token" and no more), and its /usage shows the API cost view, not
// the subscription's windows. The account is named by the token's own
// short hash, and its allowance is unknown (claude.ErrClaudeSetupToken) until a
// reply's rate-limit headers tell it. There is nothing to put in Claude
// Code's .credentials.json for it: Claude Code itself is
// switched to it through its settings.json (claude_token_env.go).

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/provider/claude"
	"github.com/yetone/magpie/internal/settings"
)

// AddClaudeSetupToken adds a Claude account from a setup-token, served by
// Claude Code with the token in CLAUDE_CODE_OAUTH_TOKEN. Claude Code's own
// sign-in is left as it is. It answers the account's name; a token already
// saved answers the account that has it.
func AddClaudeSetupToken(token string) (string, error) {
	if settings.AccountDiscoveryOff() {
		return "", errAccountDiscoveryOff
	}
	token, err := claude.CheckClaudeSetupToken(token)
	if err != nil {
		return "", err
	}
	loginsMu.Lock()
	for _, l := range readLogins() {
		if l.Agent == "claude" && claude.SetupToken(l.Auth) == token {
			loginsMu.Unlock()
			return l.User, nil
		}
	}
	loginsMu.Unlock()
	auth, err := json.Marshal(claude.TokenAuth{SetupToken: token})
	if err != nil {
		return "", err
	}
	l := savedLogin{Agent: "claude", User: claude.TokenName(token), Auth: auth}
	if _, err := addLogin(l); err != nil {
		return "", err
	}
	return l.User, nil
}

// ClaudeDirToken is the setup-token of the saved Claude account whose
// config directory is dir (claudeAccountDir), "" when it has a sign-in of
// its own or is no saved account's. A run there is given it, and no other.
func ClaudeDirToken(dir string) string {
	if dir == "" {
		return ""
	}
	dir = filepath.Clean(dir)
	loginsMu.Lock()
	defer loginsMu.Unlock()
	for _, l := range readLogins() {
		if l.Agent != "claude" {
			continue
		}
		if tok := claude.SetupToken(l.Auth); tok != "" && filepath.Clean(claudeAccountDir(l.User)) == dir {
			return tok
		}
	}
	return ""
}

// claudeTokenAccount says the saved Claude account user was added by a
// setup-token.
func claudeTokenAccount(user string) bool {
	loginsMu.Lock()
	defer loginsMu.Unlock()
	for _, l := range readLogins() {
		if l.Agent == "claude" && strings.EqualFold(l.User, user) {
			return claude.SetupToken(l.Auth) != ""
		}
	}
	return false
}

// claudeTokenDir makes the config directory a setup-token account runs
// in: no sign-in in it (on a refused token Claude Code would otherwise
// take one it found there; addLogin cleared the directory's sign-in with
// it, forgetClaudeDir), only the onboarding Claude Code asks for
// before its first run.
func claudeTokenDir(user string) (string, error) {
	dir := claudeAccountDir(user)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Remove(filepath.Join(dir, ".credentials.json")); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("a sign-in left in %s: %w", dir, err)
	}
	claudeOnboarded(dir, nil)
	return dir, nil
}
