package provider

// GitHub's 403 on the trade for a session token, "Resource not accessible
// by integration. For more on scraping GitHub and how it may affect your
// rights, please review our Terms of Service (…)" (yidasanqian on X), is
// not the token refused: a revoked token is 401 "Bad credentials". The
// tail is GitHub's words for its abuse and rate limits (the same tail as
// its "API rate limit exceeded … 403"), and GitHub Security suspends
// Copilot for scripted or excessive use (copilot-api#84). Read as a
// refused sign-in, the account was marked signed out, which signing in
// again doesn't mend, and every request traded again: the gateway asked
// the same one again as a busy 502, 15 trades and 37s a request, each one
// more to GitHub from an account it had just turned away for its use.
//
// Such a refusal holds the token now: GitHub is not asked again with it
// until Retry-After, a rate-limit reset, or an hour; the account isn't
// marked signed out (an earlier mark goes); and the error ends in
// CopilotToSHint, which the gateway reads as the account restricted
// (failRestricted): it rests, and is not asked again in place.

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/copilot"
)

// copilotToSHeld holds token after GitHub refused it under its terms, for
// as long as its Retry-After or rate-limit reset says, within a minute
// and a day, else copilot.ToSHold; and is the error that says so.
func copilotToSHeld(token string, h http.Header, status string, body []byte) error {
	d := copilot.ToSHold
	now := time.Now()
	if v := h.Get("Retry-After"); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			d = time.Duration(n) * time.Second
		} else if t, err := http.ParseTime(v); err == nil {
			d = t.Sub(now)
		}
	} else if h.Get("X-Ratelimit-Remaining") == "0" {
		if n, err := strconv.ParseInt(h.Get("X-Ratelimit-Reset"), 10, 64); err == nil {
			d = time.Unix(n, 0).Sub(now)
		}
	}
	d = min(max(d, time.Minute), 24*time.Hour)
	said := "GitHub refused this Copilot account (" + APIError(body, status) + ") — " + copilot.CopilotToSHint
	copilot.ToSHolds.Lock()
	copilot.ToSHolds.M[token] = copilot.Hold{Until: now.Add(d), Said: said}
	copilot.ToSHolds.Unlock()
	return errors.New(said)
}
