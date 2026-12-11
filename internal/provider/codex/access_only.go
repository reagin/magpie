package codex

import "errors"

// ErrCodexAccessOnlySwitch: Codex is never signed in to an account kept
// access token only, which it would refresh.
const ErrCodexAccessOnlySwitch = "%s is kept access token only: magpie's requests use it, but Codex itself isn't signed in to it, as Codex would renew its sign-in"

// AccessOnlyLapse is what an account kept access token only says once
// its access token has run out, or ChatGPT turned it away.
func AccessOnlyLapse(user string) string {
	return user + "'s access token has expired, and it is kept access token only, so magpie doesn't renew it — import it again, or sign in to it again"
}

// ErrAccessOnlyHeld: an account Codex is signed in to on this computer
// isn't imported access token only; Codex renews it.
var ErrAccessOnlyHeld = errors.New("Codex on this computer is signed in to this account and renews its sign-in itself; import it without \"access token only\", or sign Codex out of it first")
