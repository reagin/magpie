package copilot

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
)

// CopilotToSHint is what magpie adds to GitHub's refusal of a Copilot
// account under its terms. The gateway reads it as the account restricted
// (failRestricted), and the Routing page says it apart.
const CopilotToSHint = "GitHub turned this account's Copilot requests away under its Terms of Service (its limits on automated and heavy use), not for its sign-in, so signing in again doesn't help; the account rests, and other accounts and providers are used. If it lasts, look for mail from GitHub about the account, or ask GitHub Support"

// copilotToSWords are GitHub's words for a refusal under its terms or its
// rate limits: the Terms of Service tail of its abuse and rate-limit
// answers, and "rate limit" itself (primary and secondary).
var copilotToSWords = lazyre.New(`(?i)for more on scraping github|github terms of service|review our terms of service|rate limit`)

// ToSRefused says GitHub's answer to a Copilot sign-in's call
// (the trade, or /copilot_internal/user) turned the account away under
// its terms or its rate limits, not its token.
func ToSRefused(status int, body []byte) bool {
	if status != http.StatusForbidden && status != http.StatusTooManyRequests {
		return false
	}
	return copilotToSWords.Match(body)
}

// ToSHold is how long a token refused so is held when GitHub says
// nothing of when: the hour a refused token is held for (copilotRefusals).
const ToSHold = time.Hour

// ToSHolds are the GitHub tokens refused under GitHub's terms, by
// token: until when, and the error each call made with one meanwhile
// gives, without asking GitHub.
var ToSHolds = struct {
	sync.Mutex
	M map[string]Hold
}{M: map[string]Hold{}}

type Hold struct {
	Until time.Time
	Said  string
}

// Held is the error for a call with token while GitHub's refusal
// of it under its terms holds.
func Held(token string) error {
	ToSHolds.Lock()
	defer ToSHolds.Unlock()
	h, ok := ToSHolds.M[token]
	if !ok {
		return nil
	}
	if time.Now().After(h.Until) {
		delete(ToSHolds.M, token)
		return nil
	}
	return errors.New(h.Said)
}

// ToSSaid says err is GitHub's refusal under its terms, as
// copilotToSHeld words it: no refusal of the sign-in.
func ToSSaid(err error) bool {
	return err != nil && strings.HasSuffix(err.Error(), CopilotToSHint)
}
