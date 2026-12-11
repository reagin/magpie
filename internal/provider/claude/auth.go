package claude

import (
	"strings"
	"sync"
)

// AuthLapse is why a saved Claude account whose credential Anthropic
// refused can't be used.
const AuthLapse = "Claude Code could not authenticate this account; sign in again in magpie"

// ClaudeSignInRequired says message is Claude Code's, or magpie's, word that
// a Claude sign-in is gone and has to be made again: not a failure of the
// moment, as a network error or another Claude Code holding the refresh is
// ("Failed to refresh OAuth token: another Claude Code process is
// refreshing it").
//
// Claude Code 2.1 says most of them in words of its own, told as its
// authentication_failed: "Not logged in · Please run /login" for a sign-in
// it no longer has (as one whose refresh Anthropic refused, emptied),
// "Login expired · Please run /login", and Anthropic's 401 as "Failed to
// authenticate. API Error: 401 …" (or "Please run /login · API Error:
// 401 …"). Its word for a moment's failure, "Authentication error · This
// may be a temporary network issue, please try again", is not one.
func ClaudeSignInRequired(message string) bool {
	for _, text := range []string{
		"OAuth session expired and could not be refreshed", // Claude Code: its refresh refused
		"OAuth token revoked",                              // Claude Code: Anthropic revoked it
		"OAuth access token has been revoked",              // Anthropic's own 401
		"Not logged in · Please run /login",                // Claude Code: no sign-in, or an emptied one
		"Login expired · Please run /login",                // Claude Code: its refresh refused
		"Authentication required · Sign in again to continue",
		"Failed to authenticate. API Error: 401", // Claude Code: Anthropic's 401
		"Please run /login · API Error: 401",
		AuthLapse, LogoutLapse, GoneLapse, claudeSignInAgain,
	} {
		if strings.Contains(message, text) {
			return true
		}
	}
	return false
}

// claudeSignInAgain is what magpie adds to Claude Code's own word that a
// run's sign-in is gone (ClaudeSignInLostWords): its "Please run /login"
// is for Claude Code's own window, which magpie's accounts aren't signed
// in from.
const claudeSignInAgain = "sign in to this account again in magpie"

// ClaudeCodeSignInLost says a Claude Code run failed for its account's
// sign-in: its words say so (ClaudeSignInRequired), or Claude Code told
// the failure as authentication_failed (the kind on its assistant line),
// with no status or a 401, and not in its words for a moment's failure.
// A 403 told so may be about the organization or the request, not the
// sign-in, and stays as it was.
func ClaudeCodeSignInLost(kind string, status int, message string) bool {
	if ClaudeSignInRequired(message) {
		return true
	}
	if kind != "authentication_failed" || status != 0 && status != 401 {
		return false
	}
	m := strings.ToLower(message)
	return !strings.Contains(m, "temporary") && !strings.Contains(m, "try again") &&
		!strings.Contains(m, "won't change") && !strings.Contains(m, "won't help")
}

// ClaudeSignInLostWords is message, a Claude Code run's word that its
// sign-in is gone, with where to sign in again: the account in magpie.
func ClaudeSignInLostWords(message string) string {
	if strings.Contains(message, "magpie") {
		return message
	}
	return strings.TrimRight(message, " .") + " · " + claudeSignInAgain
}

// AuthFacts is what claudeSignedOut and claudeLoginVersion read of a
// saved sign-in: whether it parses as one (parseClaudeCredentials), and
// its version.
type AuthFacts struct {
	Ok      bool
	Version string
}

// AuthKept keeps AuthFacts by the sign-in's bytes. Both are
// read for every saved Claude account on each Providers poll, and parsing
// each sign-in whole for them was 15 MB of what forty polls allocated with
// real accounts. The bytes change only when the account is signed in or
// refreshed; at most AuthKeep are kept.
var AuthKept struct {
	sync.Mutex
	M map[string]AuthFacts
}

const AuthKeep = 64
