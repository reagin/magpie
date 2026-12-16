package gateway

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/provider"
)

// codexHolds are the ChatGPT accounts Codex's turns are relayed on as they
// came (codexUpstreamOn: Codex's own sign-in, or the account a compaction
// goes to) that ChatGPT refused with a 429 naming when they are back. The
// accounts loop rests and holds its own (timedHeld); a relayed turn has no
// candidate to rest, so it is held here: hsjzg58958 on X, an account
// limited for 300 seconds was asked again every time Codex tried again,
// till ChatGPT flagged it. Keyed by the account's user, lower case; a
// model the backend said is overloaded is held alone, under the user and
// the model (codex.OverKey, noteCodexOverload).
var codexHolds struct {
	sync.Mutex
	m map[string]codex.Hold
	// over: each such model's overloads in a row (restOverload's ladder)
	over map[string]slowRun
}

// noteCodexHold holds who after ChatGPT refused a turn with res's 429,
// when it named for how long (vendorSaidWhen), as rateRest reads it.
// onCredits: the account goes on past its allowance on credits
// (relayOnCredits), so one refused as out of it is held only a moment, as
// the accounts loop rests one (fallbackCooldown, "credits"), not until
// the window renews with its credits unspent.
// most, when not 0, is the most the user set a limit rests the account
// (provider.LimitRestCap, #1421).
func noteCodexHold(who string, status int, header http.Header, body []byte, onCredits bool, most time.Duration) {
	if who == "" || status != http.StatusTooManyRequests || !vendorSaidWhen(header, body) {
		return
	}
	why := failure(status, body)
	if why != failRate && why != failQuota && why != failCredit {
		return
	}
	now := time.Now()
	d := retryAfter(header, now)
	d = max(d, min(resetsNoted(header, now), longestQuota), min(failwords.ResetsAt(body, now), longestQuota))
	if onCredits && why == failQuota {
		d = min(d, fallbackCooldown)
	}
	if most > 0 {
		d = min(d, most)
	}
	if d <= 0 {
		return
	}
	codexHolds.Lock()
	defer codexHolds.Unlock()
	if codexHolds.m == nil {
		codexHolds.m = map[string]codex.Hold{}
	}
	if h, ok := codexHolds.m[who]; ok && h.Until.After(now.Add(d)) {
		return // a longer hold stands
	}
	windows := http.Header{}
	for k, vs := range header {
		if strings.HasPrefix(strings.ToLower(k), "x-codex-") {
			windows[k] = slices.Clone(vs)
		}
	}
	codexHolds.m[who] = codex.Hold{Until: onWall(now.Add(d)), Status: status, Why: why, Body: append([]byte(nil), body...), Ctype: header.Get("Content-Type"), Codex: windows}
}

// noteCodexOverload holds who's model after the ChatGPT backend said it
// is overloaded (vendorOverloaded) and the turn's retries were spent, on
// the accounts loop's ladder for it (restOverload): overloadRest() the
// first time, doubling each time after its rest, a Retry-After honoured
// up to overloadRestMost. Overloaded again while it still rests keeps
// the step. Before, Codex's one account was asked again every turn, up
// to 1+lastRetries times each, for as long as the overload lasted
// (#9333).
func noteCodexOverload(who, model string, status int, header http.Header, body []byte) {
	key := codex.OverKey(who, model)
	if key == "" {
		return
	}
	now := time.Now()
	codexHolds.Lock()
	defer codexHolds.Unlock()
	if codexHolds.m == nil {
		codexHolds.m = map[string]codex.Hold{}
	}
	if codexHolds.over == nil {
		codexHolds.over = map[string]slowRun{}
	}
	h, resting := codexHolds.m[key]
	resting = resting && now.Before(h.Until)
	run := codexHolds.over[key]
	overloadStep(&run, resting, now)
	codexHolds.over[key] = run
	until := onWall(now.Add(overloadRestFor(run, header, now)))
	if resting && h.Until.After(until) {
		return // a longer hold stands
	}
	codexHolds.m[key] = codex.Hold{Until: until, Status: status, Why: "overloaded", Body: append([]byte(nil), body...)}
}

// codexOverloadAnswered ends who's model's overload run: it answered.
func codexOverloadAnswered(who, model string) {
	key := codex.OverKey(who, model)
	if key == "" {
		return
	}
	codexHolds.Lock()
	defer codexHolds.Unlock()
	delete(codexHolds.over, key)
	delete(codexHolds.m, key)
}

// codexHeld is who's hold, while it lasts.
func codexHeld(who string, now time.Time) (codex.Hold, bool) {
	if who == "" {
		return codex.Hold{}, false
	}
	codexHolds.Lock()
	defer codexHolds.Unlock()
	h, ok := codexHolds.m[who]
	if ok && !now.Before(h.Until) {
		delete(codexHolds.m, who)
		ok = false
	}
	return h, ok
}

// liftCodexHold ends user's hold out of its allowance or credits: a reset
// spent for it, or its window started again (restarted). A rate limit's
// stands: a new window says nothing of it.
func liftCodexHold(user string) {
	codexHolds.Lock()
	defer codexHolds.Unlock()
	who := strings.ToLower(user)
	if h, ok := codexHolds.m[who]; ok && h.Why != failRate {
		delete(codexHolds.m, who)
	}
}

// writeCodexHeld answers a turn on a held account as ChatGPT did, with
// when it is back as Retry-After, and says so in the request log. A
// model held for an overload is answered as the accounts loop answers
// one resting so (overloadHeld).
func (s *Server) writeCodexHeld(w http.ResponseWriter, r *http.Request, h codex.Hold, base string, on *provider.Provider, model string, start time.Time) {
	wait := time.Until(h.Until)
	w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
	what := "rate limited"
	switch h.Why {
	case "overloaded":
		what = "overloaded"
	case failQuota, failCredit:
		what = "out of its allowance"
	}
	said := provider.APIError(h.Body, http.StatusText(h.Status)) + " (" + what + ": not asked again before " + failwords.HeldClock(h.Until, time.Now()) + ")"
	if h.Why == "overloaded" {
		writeError(w, provider.Responses, h.Status, said)
	} else {
		for k, vs := range h.Codex {
			w.Header()[k] = vs
		}
		w.Header().Set("Content-Type", cmp.Or(h.Ctype, "application/json"))
		w.WriteHeader(h.Status)
		w.Write(h.Body)
	}
	s.record(Call{Time: start, From: provider.Responses, To: provider.Responses, Model: model,
		Provider: "openai", Agent: callerOf(r).agent, Kind: callKind(r.Header), Status: h.Status,
		Millis: time.Since(start).Milliseconds(), Error: codex.Who(base, on) + ": " + said, headers: headerLogOf(r.Context())})
}
