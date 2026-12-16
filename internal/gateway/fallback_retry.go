package gateway

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

// lateRests says whether a reply that broke off after it began, with this
// error, was the vendor failing (#733): unreachable, overloaded, out of
// quota. A conversation grown too long for the model, or a request the
// vendor turned away as it reads, would fail the same at the next asked:
// nobody rests for it. Nor does an account rest when a model generated
// empty output (#1221), nor for any error in magpie's own words, a LAN
// peer's loop guard among them (magpieSaid).
func lateRests(msg string) bool {
	return !failwords.TooLong(http.StatusBadRequest, msg) && !refusedWords.MatchString(msg) && !protectionWords.MatchString(msg) && !magpieSaid(msg)
}

const (
	// lastRetries is how many times the last one left is tried again after
	// a failure that passes — a busy vendor, a dropped connection.
	lastRetries = 2
	// overloadAsks: one request asks a model on one account its vendor
	// said is overloaded (vendorOverloaded) at most this many times, the
	// second once its rest is over (restOverload, noteBusy); then the
	// next account is asked, or the agent is told
	overloadAsks = 2
	// rateRetries is as many for a rate limit, which takes longer to
	// clear than a busy moment: pauses of 1, 2 and 4s, or what Retry-After
	// says, under half a minute in all
	rateRetries = 3
)

// longestPause is the longest the vendor's Retry-After is waited for by
// the same-one retries; longer, and a plain provider or a group waits it
// out within its patience (replan), else the agent gets the error.
var longestPause = 8 * time.Second

// retryPause is the first pause before the last one left is tried again;
// each pause after is twice the one before.
var retryPause = time.Second

// bodyArrivalTimeout is Command Code's upload timeout, whose request can
// be sent again after a pause (#9146).
func bodyArrivalTimeout(status int, body []byte) bool {
	if status != http.StatusBadRequest {
		return false
	}
	var e struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	return json.Unmarshal(body, &e) == nil && e.Error.Code == "invalid_request" &&
		e.Error.Message == "The request body did not arrive in time."
}

// passing says whether a failure is one that may be gone a moment later,
// and how long to wait before trying the same one again, the again'th time.
// An upstream that answered a stream request with a whole reply
// (didNotStream) isn't one: it fails the same every time it is asked.
func passing(status int, header http.Header, body []byte, again int) (time.Duration, bool) {
	if routedThere(header) {
		return 0, false
	}
	wait := retryPause << again
	if d := retryAfter(header, time.Now()); d > 0 {
		wait = d
	}
	switch {
	case wait > longestPause:
		return 0, false
	case bodyArrivalTimeout(status, body):
		return wait, again < lastRetries
	case busyStatus(status):
		if failwords.RestrictedSaid(status, body) {
			// an account its vendor restricted is out till the vendor
			// lifts it: GitHub's refusal of a Copilot account under its
			// terms comes as the sign-in's 502, and was asked again as a
			// busy one, 15 trades a request from an account GitHub had
			// just turned away for its use (yidasanqian on X)
			return 0, false
		}
		if fastjson.BodyHas(body, didNotStream) || fastjson.BodyHas(body, cutVoidWords) {
			// a void cut at its length fails the same every ask: the
			// budget went to reasoning, and mostly would again — the same
			// one asked again would burn it twice over before the error
			// (#2972). A group's next member still is.
			return 0, false
		}
		if fastjson.BodyHas(body, replyread.Empty) {
			// a model that answered nothing was asked again in place
			// already (emptyRetries); asking the whole request again as
			// often as a vendor's outage multiplied the two, nine asks of a
			// minute each for one turn (fwxkogaia on X: 170 to 230s
			// before the 502). Once more, for a try that was not.
			return wait, again < 1
		}
		return wait, again < lastRetries
	case status == 429 || failwords.ConcurrentLimit(status, body):
		// a relay's 429 often says nothing of when (#503: "负载已饱和，请稍
		// 后再试"), and a cap on requests in flight (Kimi Code's 403 "You've
		// reached your concurrent request limit") clears as soon as one of
		// them finishes; a plan used up or no money left won't clear in
		// seconds, nor an account's token wall (walled); billing advice
		// beside a limit per minute is not money spent (moneySaid, #7274)
		return wait, again < rateRetries && failure(status, body) == failRate && !moneySaid(body) && !walled(body)
	case regionRefused(status, failwords.Of(body)):
		// refused at the edge the connection reached, which a new
		// connection a moment later may not be (#5182: answered 12s on);
		// the try goes out on a new one (regionFresh)
		return wait, again < lastRetries
	}
	return 0, false
}

// wallCodes are the error codes a vendor gives a 429 for an account's
// own token throughput used up, a bucket that refills slowly over minutes
// (plugins#512, cycocyco): SenseTime Raccoon's user_model_rate_limited,
// "您的模型请求频率超限，请稍后重试", with no Retry-After. It reads as a
// rate limit and rests as one, a minute and longer each time it comes
// back (rateRest), but no moment clears it: the same-one retries and a
// patience's rounds sent the whole request again eight times in 38s, each
// one drawing on the bucket it waited for. The next account is asked, or
// the agent has the error at once.
var wallCodes = map[string]bool{"user_model_rate_limited": true}

// zcodeRateWall is ZCode's account-wide 429, the same bucket as
// wallCodes' (#5406, erlinerd): rested and retried, the 429 came back, and
// two further accounts sat there while magpie kept asking (yetone on two
// Discord reports, v0.1.3216). It is matched by the ZCode plugin's own
// naming of the refusal, the vendor's three-part label `[1302][<its
// words>][<its request id>]`, its words whole — the shape the two log
// lines of #5406 show — never by the bare code: Zhipu's own API answers
// 1302 for a concurrency or minute limit ("并发数过高", "您的账户已达到速率限制"
// with no label), which a moment does clear, and a GLM key asked again
// in place stays so. The words and the id together are the label's own,
// not words anywhere in the body a prompt may quote.
var zcodeRateWall = lazyre.New(`\[1302\]\[您的账户已达到速率限制[^\]]*\]\[[0-9a-fA-F]{16,}\]`)

// walled says whether body is a refusal whose error.code is one of
// wallCodes: the code where the vendor puts it, not the words anywhere in
// the body (a prompt or a message quoting it).
func walled(body []byte) bool {
	var e struct {
		Error struct {
			Code json.RawMessage `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &e); err != nil {
		return false
	}
	var code string
	if json.Unmarshal(e.Error.Code, &code) == nil && wallCodes[code] {
		return true
	}
	return zcodeRateWall.Match(failwords.Of(body))
}

// matesFirst puts first, of the candidates left, the other keys or
// accounts of the member c is of — its model, at its effort — that aren't
// resting: what one account's safety filter refused, another may answer
// (one verified for the vendor's trusted access), the same model before
// the group's next (#248). A conversation kept on the account that
// answered it last has that one alone first, and its member's other
// accounts where the member is in the group: after Sonnet, first in it,
// when Codex's gpt-6.1-sol refused.
func matesFirst(left []candidate, c candidate) {
	mate := func(x candidate) bool {
		if x.p.ID != c.p.ID || x.model != c.model || x.effort != c.effort || x.who() == c.who() {
			return false
		}
		_, resting := restOf(x.restKey())
		return !resting
	}
	var mates, others []candidate
	for _, x := range left {
		if mate(x) {
			mates = append(mates, x)
		} else {
			others = append(others, x)
		}
	}
	copy(left, append(mates, others...))
}

// retellMost is the size, in tokens, of a refused conversation past which
// another Claude subscription account isn't told it again: each is a new
// Claude Code that writes the whole of it to that account's cache.
const retellMost = 100_000

// claudeAccount is whether c is a Claude subscription account, served
// through Claude Code (serveClaudeSubscription).
func (c candidate) claudeAccount() bool {
	return c.p.Account != nil && c.p.Account.Agent == "claude"
}

// tooBigToRetell is whether a conversation is too big to be told again to
// another Claude subscription account after one refused it (retellMost),
// and its size in tokens as estimate counts it.
func tooBigToRetell(from provider.Protocol, body []byte) (int, bool) {
	req, err := parse(from, body)
	if err != nil {
		return 0, false
	}
	n := estimate(req)
	return n, n >= retellMost
}

// otherThanClaudeAccounts is left without its Claude subscription accounts.
func otherThanClaudeAccounts(left []candidate) []candidate {
	var kept []candidate
	for _, x := range left {
		if !x.claudeAccount() {
			kept = append(kept, x)
		}
	}
	return kept
}

// matesLast puts last, of the candidates left, the other keys or accounts
// of the member c is of: what turns one of them away is in the request, so
// it turns them all away the same, and the group is better spent on a
// member that answers (#666). Antigravity refuses Claude Code's and its
// Agent SDK's system prompt whichever account is asked.
func matesLast(left []candidate, c candidate) {
	mate := func(x candidate) bool {
		if x.p.ID != c.p.ID || x.model != c.model || x.effort != c.effort || x.who() == c.who() {
			return false
		}
		_, resting := restOf(x.restKey())
		return !resting
	}
	var mates, others []candidate
	for _, x := range left {
		if mate(x) {
			mates = append(mates, x)
		} else {
			others = append(others, x)
		}
	}
	copy(left, append(others, mates...))
}
