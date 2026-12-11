package codex

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/codex"
)

// NoteCodexLimits is provider.NoteCodexLimits, which tests watch.
var NoteCodexLimits = provider.NoteCodexLimits

// LimitsScan is as far into a reply its codex.rate_limits event is
// looked for: it comes ahead of the reply.
const LimitsScan = 64 << 10

// NoteCodexCredits is provider.NoteCodexCredits, which tests watch.
var NoteCodexCredits = provider.NoteCodexCredits

// HeardCodexCredits keeps what h, a reply to p's Codex account, says of
// its credits (HeaderCredits): ChatGPT says them on the 429 that
// turns a turn away as out of the allowance too, which is then asked
// again on them (creditsAgain) rather than the account benched.
func HeardCodexCredits(p provider.Provider, h http.Header) {
	if p.Account == nil || p.Account.Agent != "codex" || p.Account.User == "" {
		return
	}
	if on, ok := HeaderCredits(h); ok {
		NoteCodexCredits(p.Account.UsageAgent(), p.Account.User, on)
	}
}

// HeaderCredits is whether the account goes on past its allowance on
// credits, as the x-codex-credits-* headers tell it, and whether they do:
// as Codex 0.160.1 reads them (codex-api's parse_credits_snapshot), both
// has-credits and unlimited said ("true"/"false", "1"/"0"), the balance
// not needed. None when x-codex-active-limit names the image allowance,
// whose headers they then are (codexHeaderLimits).
func HeaderCredits(h http.Header) (on, ok bool) {
	if ImageLimitName(h.Get("x-codex-active-limit")) {
		return false, false
	}
	has, ok1 := headerBool(h.Get("x-codex-credits-has-credits"))
	unlimited, ok2 := headerBool(h.Get("x-codex-credits-unlimited"))
	if !ok1 || !ok2 {
		return false, false
	}
	return codex.CodexGoesOnCredits(has, unlimited, h.Get("x-codex-credits-balance")), true
}

// headerBool reads a header's bool as Codex does (parse_header_bool).
func headerBool(v string) (bool, bool) {
	v = strings.TrimSpace(v)
	switch {
	case strings.EqualFold(v, "true") || v == "1":
		return true, true
	case strings.EqualFold(v, "false") || v == "0":
		return false, true
	}
	return false, false
}

// EventCredits is what a codex.rate_limits event's data tells of the
// account's credits ({"credits":{"has_credits","unlimited","balance"}}),
// as HeaderCredits; none for any other event, or one of a limit
// other than the account's own.
func EventCredits(data []byte) (on, ok bool) {
	var ev struct {
		Type    string `json:"type"`
		Metered string `json:"metered_limit_name"`
		Credits *struct {
			Has       *bool   `json:"has_credits"`
			Unlimited *bool   `json:"unlimited"`
			Balance   *string `json:"balance"`
		} `json:"credits"`
	}
	if json.Unmarshal(data, &ev) != nil || ev.Type != "codex.rate_limits" || ev.Credits == nil || ev.Credits.Has == nil || ev.Credits.Unlimited == nil {
		return false, false
	}
	if m := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(ev.Metered)), "-", "_"); m != "" && m != "codex" {
		return false, false
	}
	balance := ""
	if ev.Credits.Balance != nil {
		balance = *ev.Credits.Balance
	}
	return codex.CodexGoesOnCredits(*ev.Credits.Has, *ev.Credits.Unlimited, balance), true
}

// LearnAgain is how long a Codex account not known that answered is
// not put first again to be learned (learns): its reply told nothing of
// the week, or the reading still fails.
const LearnAgain = time.Hour

// Answered is when each Codex account last answered, by
// agent/lower-cased user.
var Answered = struct {
	sync.Mutex
	M map[string]time.Time
}{M: map[string]time.Time{}}

func NoteCodexAnswered(agent, user string, now time.Time) {
	Answered.Lock()
	Answered.M[agent+"/"+strings.ToLower(user)] = now
	Answered.Unlock()
}

// AnsweredLately: user answered within LearnAgain of now.
func AnsweredLately(agent, user string, now time.Time) bool {
	Answered.Lock()
	at, ok := Answered.M[agent+"/"+strings.ToLower(user)]
	Answered.Unlock()
	return ok && now.Sub(at) < LearnAgain
}
