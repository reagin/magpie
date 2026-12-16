package gateway

import (
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/usage"
)

// How long a candidate sits out, by why it failed.
const (
	creditRest  = 30 * time.Minute // out of credit: until someone tops it up
	quotaRest   = 15 * time.Minute // out of quota, with no word of when it resets
	longestWait = time.Hour        // the most a vendor's own "try again at" is trusted
	// chatgptCreditRest is how long a ChatGPT account out of its credits
	// sits out when neither the refusal nor its reading says when it can
	// answer again: its credits come with the plan, by the month, and its
	// own allowance is back as its five hours renew (PaulT on Discord: a
	// credits-only account was asked every half hour, 402 each time)
	chatgptCreditRest = 5 * time.Hour
	// longestQuota is the most an account out of quota, or failing with a
	// window full, sits out, when it says when it's back: a week's window,
	// and a day over
	longestQuota = 8 * 24 * time.Hour
	longestRetry = 10 * time.Minute // failing again and again
	// overloadRestMost: a vendor too busy for the request
	// (vendorOverloaded) rests the model on that account overloadRest()
	// the first time, twice as long each time it is overloaded again
	// once that rest is over, up to this, each a fifth either way at
	// random so a pool's accounts aren't all back in the same second; a
	// Retry-After longer than that is honoured up to this too
	// (restOverload). Its own ladder, never a step on the account's
	// backoff ladder
	overloadRestMost = 10 * time.Minute
	// overloadForget: an overload this long after the last one is a new
	// spell, overloadRest again
	overloadForget = 30 * time.Minute
	// longestRateRest is the most a rate limit that keeps coming back as
	// soon as its rest is over is waited out, when the vendor says nothing
	// of when (rateRest)
	longestRateRest = 30 * time.Minute
	// rateForget: a rate limit this long after the last one's rest ended
	// is a new one, a minute again
	rateForget = 30 * time.Minute
	// verifyRest: an account Google wants verified (#152) is out until
	// someone does, or lifts its rest in the app
	verifyRest = 30 * time.Minute
	// verifyHold is how long the last one left, refused for verification,
	// is answered that way by magpie without asking again: an agent's
	// reconnects don't all land on the account Google has stopped
	verifyHold = time.Minute
	// restrictedRest: an account its vendor restricted (WorkBuddy's 403
	// 11140, #1849) is out until the vendor lifts it, which takes an
	// appeal, not a wait: hours, not the minutes of a backoff, so a group
	// stops walking every restricted account on every request. Two hours
	// costs one refused request per account every two hours, and a
	// restriction lifted (or a refusal read wrong) is back the same
	// afternoon without anyone acting; the Routing page lifts it at once
	// (Unrest) for a user whose appeal went through
	restrictedRest = 2 * time.Hour
	// disabledRest: an account its vendor disabled for its terms, pending
	// an appeal (Google's "disabled in this account for violation of
	// Terms of Service", googleSuspended), is out until the user acts:
	// Check again on its row (Unrest), or removes it. An appeal takes
	// days, and two hours had it asked again, and refused, all day, with
	// nothing left on its row between (canlee886 on X, 12-05: two agy-cli
	// accounts, one banned, and no row said which). A month, kept over a
	// restart (rest_store.go), bounds a misread
	disabledRest = 30 * 24 * time.Hour
	// slowRests is how many slow starts in a row (restSlow) rest a model
	// on an account or key, and slowForget how long after the last one
	// the next starts a new run
	slowRests  = 2
	slowForget = 30 * time.Minute
)

// creditLadder is how long a key its vendor says is out of money sits
// out, by how many times in a row it was refused so (creditBackoff): a
// balance spent, or a spend limit reached, comes back when someone tops
// it up or raises the limit, or when a month's limit turns, not in half
// an hour (PaulT on Discord: an OpenAI key's 402 had it asked, and
// refused, every 30 minutes). The first rest is creditRest still, as a
// relay's 402 can be its own moment's; each refusal after a rest ended
// rests it longer, up to a week. "Try now" lifts it whenever the user
// has topped it up, and an answer clears the count.
var creditLadder = []time.Duration{creditRest, 2 * time.Hour, 8 * time.Hour, 24 * time.Hour, 3 * 24 * time.Hour, 7 * 24 * time.Hour}

// creditBackoff is the rest of a key (c, no subscription account) out of
// credit, rested by id: the vendor's own time when it names one (a
// Retry-After, a reset in its body or headers), creditRest when it says
// it can pass soon (failwords.CreditSoon), else the next rung of
// creditLadder — the same rung while the last rest still runs (the lone
// key asked all the same), one up once it has ended. n is the rung, 0 off
// the ladder.
func creditBackoff(id string, header http.Header, body []byte, now time.Time) (d time.Duration, by string, n int, guessed bool) {
	if w := failwords.ResetsAt(body, now); w > 0 {
		return min(w, failwords.LongestMonthly), "resets", 0, false
	}
	if w := resetsNoted(header, now); w > 0 {
		return min(w, failwords.LongestMonthly), "resets", 0, false
	}
	if retryAfter(header, now) > 0 || failwords.CreditSoon.Match(failwords.Of(body)) {
		return creditRest, "credit", 0, true
	}
	n = 1
	restingUntil.Lock()
	if prev, ok := restingUntil.note[id]; ok && prev.Why == failCredit && prev.Failures > 0 {
		// its rest gone rather than ended (lifted) starts a new run
		if until, had := restingUntil.m[id]; had && now.Before(until) {
			n = prev.Failures
		} else if had {
			n = prev.Failures + 1
		}
	}
	restingUntil.Unlock()
	return creditLadder[min(n, len(creditLadder))-1], "credit", n, true
}

// Why a candidate failed, as rest tells it.
const (
	failCredit = "credit"
	failQuota  = "quota"
	failRate   = "rate"
	failOther  = "other"
	failAuth   = "auth"
	// failCanceled: the agent went away before the answer came
	failCanceled = "canceled"
	// failForeign: the conversation's reasoning, or another item's sealed
	// copy, was sealed by another account, and is sent again without it
	failForeign = "foreign"
	// failFloor: the request asked for a shorter reply than the provider
	// gives, and is sent again asking for the least it takes
	failFloor = "floor"
	// failSight: the model turned an image away (imageRefused), and is
	// asked again with the request's images described (refuseSight), or
	// with a tool's or an earlier turn's omitted, or the next is asked
	failSight = "sight"
	// failToolImages: the model turned away an image in a tool's output
	// (toolImageRefused), and is asked again with the tool's images in a
	// user turn after it (refuseToolImages)
	failToolImages = "toolimages"
	// failUpdate: the upstream turned away the configuration_update items
	// a changed effort went as (#617), and the request is sent again
	// without them
	failUpdate = "update"
	// failVerify: the account must be verified with its vendor (Google's
	// VALIDATION_REQUIRED) before it is served again
	failVerify = "verify"
	// failRefused: the vendor's safety filter refused the request before
	// anything was said (#248) — the next one is asked, and nobody rests
	failRefused = "refused"
	// failShape: the vendor couldn't read the request's shape (#350) — the
	// next one is asked, and nobody rests
	failShape = "shape"
	// failPrompt: the vendor turns away the agent's system prompt, as
	// WorkBuddy's "unapproved channel" does Claude Code's — the next one is
	// asked, its own mates last, and nobody rests
	failPrompt = "prompt"
	// failEffort: the account's plan doesn't take the reasoning level
	// asked for (#520) — another account is asked, and nobody rests
	failEffort = "effort"
	// failProxy: the proxy magpie sends through (its own setting, the
	// *_PROXY variables, the system's) didn't take the connection (#381),
	// the network closed each new connection before the request went
	// out (errClosedUnsent), or a box between mangled the TLS stream
	// under it (recordWords) —
	// nothing reached the vendor, so the next one is asked, and nobody rests
	failProxy = "proxy"
	// failOffline: this computer had no network (offline.go) — nothing
	// reached the vendor, so the next one is asked, and nobody rests
	failOffline = "offline"
	// failUnreached: a subscription account's request got no reply, its
	// connection to the vendor's host broken or never made (unreached.go)
	// — the way there failed, not the account, so nobody rests; the same
	// one is asked again once, then those that go another way
	failUnreached = "unreached"
	// failOverflow: the conversation is too long for the member's model
	// (#700) — another member, with room for it, is asked, and nobody rests
	failOverflow = "overflow"
	// failRoom: the window held the prompt but not the reply asked for
	// with it — the same one is asked again for the reply the window has
	// left, and nobody rests
	failRoom = "room"
	// failSlow: the member hadn't begun its reply when its group's
	// FirstToken ran out, nothing of it sent — the next is asked. Once,
	// nobody rests, as a long prompt is slow anywhere; again and again on
	// one account's model, that model rests there (restSlow)
	failSlow = "slow"
	// failLoop: the reply was ended stuck in a loop (#1359) — the agent
	// is told, and nobody rests, as the model, not the account, looped
	failLoop = "loop"
	// failRestricted: the vendor restricted the account itself (WorkBuddy's
	// 403 11140, "账号存在异常行为，已被限制使用", #1849) — the next is
	// asked, and it rests restrictedRest, until the vendor lifts it
	failRestricted = "restricted"
	// failCut: a plugin ended the turn on purpose — its upstream's stream
	// died mid-call, and the tool call it was reading, written as text,
	// can't go on as the answer (plugins#38: the turn ends as an error
	// "the gateway can retry or fail over"). The cut isn't the account's
	// doing: the request is asked again, and nobody rests (#2873)
	failCut = "cut"
)

// loopErrType is the usage log's ErrType for a reply ended for looping
// (#1359), told apart from what vendors call their errors.
const loopErrType = usage.LoopErrType

// carriedStatus is the status an error a reply carried under a success
// status stands for: an `error` event, or a `{"error":{…}}` body, sent
// with HTTP 200, is read as replyread.StreamStatus reads an error in a
// stream, so it fails as the same error would with its real status. Read
// as the 200 it came with, OpenAI's "Rate limit reached for gpt-6.1-sol …
// on tokens per min (TPM) … Please try again in 6ms." held
// failwords.UsedUp' "limit reached" and rested the account as out of
// quota (monater on Discord), where its 429 is a minute's rate limit. The
// status the error object names for itself comes first (#4855: a plugin's
// in-stream frame is the only place its runtime can say one); words
// replyread.StreamStatus doesn't know (its 502) keep the 200, and read as
// before; any other status is the reply's own.
func carriedStatus(status int, body []byte) int {
	if status < 200 || status >= 400 {
		return status
	}
	if said := namedStatus(body); said != 0 {
		return said
	}
	if said := replyread.StreamStatus(string(failwords.Of(body))); said != http.StatusBadGateway {
		return said
	}
	return status
}
