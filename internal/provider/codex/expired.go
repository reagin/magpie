package codex

import (
	"context"
	"errors"
	"net/http"

	"github.com/yetone/magpie/internal/platform/lazyre"
)

// expiredWords: a 401 that says the access token has expired and asks
// for a refresh. Not refresh_token_expired ("_" is a word character, so
// \b doesn't split it there), which says the sign-in itself is gone
// (revokedWords).
var expiredWords = lazyre.New(`(?i)\btoken_expired\b|authentication token (is|has) expired|please try refreshing it`)

// SignInExpired says a reply is the vendor's word that the access token
// it was sent with has expired, for a refresh to mend.
func SignInExpired(status int, body []byte) bool {
	return status == http.StatusUnauthorized && expiredWords.Match(body)
}

// Renew refreshes a ChatGPT sign-in in place of stale, the access
// token the backend called expired (codexTokenRenewing,
// renewSavedLoginFrom).
type Renew func(ctx context.Context, stale string) (tok, accountID string, err error)

// ErrCodexStillExpired is a usage read turned away as expired again with
// the token refreshed just for it: nothing magpie holds will do.
var ErrCodexStillExpired = errors.New("ChatGPT turned the refreshed sign-in away too; sign in to this account again")

// SignInGone is a usage read turned away for the sign-in itself with
// a refresh tried for it (charliepu on Discord: an account showing no
// allowance until it was signed in again): the account is to be marked
// signed out for tok, the access token turned away, and signed in again
// in magpie. A refresh refused is told by refreshRefused instead.
type SignInGone struct {
	Tok string
	Err error
}

func (e *SignInGone) Error() string { return e.Err.Error() }

func (e *SignInGone) Unwrap() error { return e.Err }
