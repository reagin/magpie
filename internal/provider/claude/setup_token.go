package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
)

// TokenAuth is a setup-token as savedLogin.Auth keeps it.
type TokenAuth struct {
	SetupToken string `json:"setupToken"`
}

// SetupToken is the setup-token a saved Claude login's Auth holds, ""
// for a sign-in.
func SetupToken(auth []byte) string {
	if len(auth) == 0 {
		return ""
	}
	var a TokenAuth
	if json.Unmarshal(auth, &a) != nil {
		return ""
	}
	return a.SetupToken
}

// TokenVersion is the credential version of a setup-token
// (claudeLoginVersion): its hash, never the token.
func TokenVersion(token string) string {
	sum := sha256.Sum256([]byte(token))
	return "setup-token:" + hex.EncodeToString(sum[:])[:16]
}

// TokenName is the name a setup-token account gets: Claude tells no
// email for it, so a short hash of the token tells two apart without
// showing any of it.
func TokenName(token string) string {
	sum := sha256.Sum256([]byte(token))
	return "Claude setup-token " + hex.EncodeToString(sum[:])[:6]
}

// ErrClaudeSetupToken is a setup-token account's allowance: unknown, never
// zero. Its words must not read as a refusal (UsageDenied).
var ErrClaudeSetupToken = errors.New("unknown: a setup-token can't read the allowance (Claude Code's /usage needs a full sign-in); it shows once a reply tells it")

// ErrClaudeTokenSwitch is the answer to keeping Claude Code signed in to a
// setup-token account (SetKeepLoginAs), or to putting one in its sign-in
// store: Claude Code is switched to it in its settings.json alone
// (claude_token_env.go), when the user picks it.
const ErrClaudeTokenSwitch = "%s was added by a setup-token: Use switches Claude Code itself to it, but magpie can't keep Claude Code on it, as it can't read its allowance"

// CheckClaudeSetupToken is token trimmed, or why it isn't a setup-token.
func CheckClaudeSetupToken(token string) (string, error) {
	token = strings.TrimSpace(token)
	token = strings.TrimPrefix(token, "CLAUDE_CODE_OAUTH_TOKEN=")
	token = strings.Trim(token, `"'`)
	switch {
	case token == "":
		return "", errors.New("paste the token `claude setup-token` printed")
	case strings.HasPrefix(token, "sk-ant-api"):
		return "", errors.New("this is an Anthropic API key, not a setup-token: add it as an API key provider instead")
	case !strings.HasPrefix(token, "sk-ant-oat"):
		return "", errors.New("this isn't a setup-token: `claude setup-token` prints one that starts with sk-ant-oat")
	case len(token) > 512 || strings.IndexFunc(token, func(r rune) bool { return unicode.IsSpace(r) || r > unicode.MaxASCII }) >= 0:
		return "", errors.New("this isn't a setup-token: it has spaces or other characters a token doesn't")
	}
	return token, nil
}
