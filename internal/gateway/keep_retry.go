package gateway

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/replyread"
)

// keepRetry passes on, with a vendor's error, what it said about when to
// try again: restAfter reads it to rest the candidate that long, and an
// agent given the error reads it too. When it said so in the error itself
// (ChatGPT's resets_at), that goes on as Retry-After.
func keepRetry(dst, src http.Header, body []byte) {
	for k, vs := range src {
		l := strings.ToLower(k)
		// retry-after-ms too, which OpenCode's gateway can send and
		// OpenCode reads first (retryAfterSaid)
		if l == "retry-after" || l == "retry-after-ms" || strings.Contains(l, "ratelimit") && strings.Contains(l, "reset") {
			dst[k] = vs
		}
	}
	now := time.Now()
	if d := failwords.ResetsAt(body, now); d > 0 {
		// the error the agent gets says it in words, not resets_at: the
		// time goes on beside it, for restAfter to rest it that long
		dst.Set(resetsHeader, strconv.FormatInt(now.Add(d).Unix(), 10))
		if dst.Get("Retry-After") == "" {
			dst.Set("Retry-After", strconv.Itoa(int(d.Seconds())))
		}
	}
	if src.Get(remoteKeyLimitHeader) != "" {
		// another magpie's gateway key is over its own limit: noted for
		// restAfter, which rests that magpie whole (remoteModelRest), as
		// the held try's header is all it reads (#2791, ggbdpq: the
		// marker was left out, and the key's limit rested one model). A
		// note, not the marker, so a magpie this one answers doesn't read
		// another's key limit as this one's
		dst.Set(keyLimitThereHeader, "1")
	}
	if who := src.Get(providerHeader); who != "" {
		// another magpie refused it, naming its provider that did: this
		// magpie's own name for the provider goes in the same header
		// (noteMember), so it is noted beside it, for restAfter
		dst.Set(answeredThereHeader, who)
	}
	if note, ok := replyread.PolicyRefusal(body); ok {
		// the error the agent gets keeps the vendor's words but not its
		// code (bio_policy): that it was the safety filter goes on beside
		// it, for settle to try the next account (#248)
		dst.Set(refusedHeader, note)
	}
	if zdrCoded.Match(body) {
		// the error the agent gets may lose Command Code's code: that it
		// was its Zero Data Retention setting goes on beside it
		dst.Set(zdrHeader, "1")
	}
	if src.Get(shapeToldHeader) != "" {
		// a plugin said another member may take the request
		// (notePluginShape): noted for the routing loop
		dst.Set(shapeToldHeader, "1")
	}
}

// keepRetryOut is keepRetry onto a reply that goes to the client as it
// is, with no holdWriter to drop magpie's own notes.
func keepRetryOut(dst, src http.Header, body []byte) {
	keepRetry(dst, src, body)
	dst.Del(answeredThereHeader)
	dst.Del(shapeToldHeader)
	dst.Del(keyLimitThereHeader)
}

// keyLimitThereHeader carries, from keepRetry to restAfter, that another
// magpie refused with its gateway key's own limit (remoteKeyLimitHeader).
const keyLimitThereHeader = "X-Magpie-Key-Limit-There"

// routedThere says a failure was another magpie's (a Remote magpie's)
// answer after its own routing had its turn: its same-one retries, its
// patience and its group's other members, which it was asked in full
// (answeredThereHeader). Asked again from here, every one of them ran
// again: one agent request sent the vendor 35 asks over 174s where the
// remote alone would have made 7 over 33s (YeYaka88 on X). It isn't asked
// again by this magpie's same-one retries or patience; this magpie's own
// other members still are, and a remote that couldn't be reached, or
// refused before routing (its key, its limit), is asked again as before.
func routedThere(header http.Header) bool {
	return header.Get(answeredThereHeader) != ""
}

// answeredThereHeader carries, from keepRetry to restAfter, the provider
// another magpie named on its refusal (providerHeader): the refusal is
// that magpie's model's (remoteModelRest).
const answeredThereHeader = "X-Magpie-Answered-There"

// refusedHeader carries, from keepRetry to settle, that an error status
// was the safety filter refusing the request, and what it said.
const refusedHeader = "X-Magpie-Refused"

// resetsHeader carries, from keepRetry to restAfter, when a subscription
// out of quota said it's back. A held error that is passed on after all
// leaves it out; one written straight to the agent carries it, harmlessly.
const resetsHeader = "X-Magpie-Resets-At"

// namedStatusHeader carries, from a relayed stream's error frame to the
// routing loop and restAfter, the status the frame named for itself
// (#4855): a plugin that already sent its 200 can only say what went
// wrong in the frame, and the status it names there — not the one its
// message's words guess — is what the failure rests as. The client never
// sees it.
const namedStatusHeader = "X-Magpie-Named-Status"

// failedNamed is status, or the status a relayed stream's error frame named
// for itself (#4855, namedStatusHeader), which the failure reads as.
func failedNamed(h http.Header, status int) int {
	if n, err := strconv.Atoi(h.Get(namedStatusHeader)); err == nil && n >= 400 && n < 600 {
		return n
	}
	return status
}

// resetsNoted is how long until the time keepRetry noted, if it did.
func resetsNoted(h http.Header, now time.Time) time.Duration {
	n, err := strconv.ParseInt(h.Get(resetsHeader), 10, 64)
	if err != nil || !time.Unix(n, 0).After(now) {
		return 0
	}
	return time.Unix(n, 0).Sub(now)
}

// retryAfter is when a vendor says to try again: Retry-After, in seconds
// or as a date, or the reset headers of OpenAI's and Anthropic's kind.
func retryAfter(h http.Header, now time.Time) time.Duration {
	return min(retryAfterSaid(h, now), longestWait)
}

// retryAfterSaid is retryAfter as the vendor said it, not held to the
// longest wait: the time a limit's notice is shown till (limitEnd).
func retryAfterSaid(h http.Header, now time.Time) time.Duration {
	var d time.Duration
	// retry-after-ms first, as OpenCode's client reads its gateway's
	// refusals (packages/ai/src/route/executor.ts, retryAfterMs, v2.4.4)
	// and OpenAI's and Anthropic's SDKs read theirs: a free model Zen
	// refused for 90 seconds rested 15 minutes (CorrectRoad on X)
	if v := h.Get("Retry-After-Ms"); v != "" {
		if n, err := strconv.ParseFloat(v, 64); err == nil && n > 0 && !math.IsInf(n, 0) {
			d = time.Duration(min(n, float64(math.MaxInt64/int64(time.Millisecond))) * float64(time.Millisecond))
		}
	}
	if v := h.Get("Retry-After"); v != "" && d <= 0 {
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			d = time.Duration(n * float64(time.Second))
		} else if t, err := http.ParseTime(v); err == nil {
			d = t.Sub(now)
		}
	}
	for k, vs := range h {
		k = strings.ToLower(k)
		if d > 0 || len(vs) == 0 || !strings.Contains(k, "reset") || !strings.Contains(k, "ratelimit") {
			continue
		}
		if base, ok := strings.CutSuffix(k, "-reset"); ok && strings.Contains(base, "ratelimit-unified") && h.Get(base+"-status") != "rejected" {
			// an allowance window that didn't refuse (allowed,
			// allowed_warning, or no status said) only says when it
			// renews, not when to try again: magpie says a Claude
			// account's kept 5-hour window on every reply of its own
			// (limitHeaders), and a passing 502 beside it was taken to
			// say "hours", so it was never asked again after a moment
			// (#8824). A window Anthropic rejected says when it is back
			continue
		}
		v := vs[0]
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			d = max(d, t.Sub(now))
		} else if w, err := time.ParseDuration(v); err == nil {
			d = max(d, w)
		} else if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 1e9 {
			d = max(d, time.Unix(n, 0).Sub(now))
		}
	}
	if d <= 0 {
		return 0
	}
	return d
}
