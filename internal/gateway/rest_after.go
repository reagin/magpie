package gateway

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/gateway/routes"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// restError is the vendor's words a rest is shown with, cut short: the
// request's details keep them whole
func restError(status int, body []byte) string {
	return clipRunes(strings.TrimSpace(provider.APIError(body, http.StatusText(status))), restErrorRunes)
}

const restErrorRunes = 300

// restAfter sets a failed candidate aside for as long as its failure says.
func (s *Server) restAfter(c candidate, status int, header http.Header, body []byte) Rest {
	return s.restAfterMarked(c, status, header, body, failwords.OpenRouterSharedPool(body))
}

// restAfterMarked keeps an upstream routing fact through gateway error
// translation without putting it in the response sent to the client.
func (s *Server) restAfterMarked(c candidate, status int, header http.Header, body []byte, sharedPool bool) Rest {
	return s.restAfterFailure(c, status, header, body, sharedPool, false)
}

// timedOnly publishes a vendor-timed limit while the failing try still owns
// its lane. Other failures go through the usual routing and retry decisions.
func (s *Server) restAfterFailure(c candidate, code int, header http.Header, body []byte, sharedPool, timedOnly bool) Rest {
	fr := &failureRest{s: s, c: c, header: header, body: body, sharedPool: sharedPool, timedOnly: timedOnly}
	// an error carried under a 200 rests as its own status would, and
	// says that status where the rest is shown — first among equals the
	// one its stream's error frame named outright (#4855)
	fr.status = failedNamed(header, carriedStatus(code, body))
	fr.now = time.Now()
	fr.d = fallbackCooldown
	fr.why = failureOf(c, fr.status, body)
	if fr.notRested() {
		return fr.r0
	}
	if fr.read() {
		return fr.r0
	}
	if fr.howLong() {
		return fr.r0
	}
	if fr.until() {
		return fr.r0
	}
	fr.keptUnder()
	fr.note()
	return fr.r
}

// failureRest is one failed candidate's rest being worked out: the
// failure as read, the Rest it comes to, how long it lasts and what it is
// kept under.
type failureRest struct {
	// what restAfterFailure was given
	s          *Server
	c          candidate
	header     http.Header
	body       []byte
	sharedPool bool
	timedOnly  bool

	// what it returns, once a step ends it (answer)
	r0 Rest

	// set by restAfterFailure
	status int
	now    time.Time
	d      time.Duration
	why    string

	// set by read
	pooled     bool
	unread     bool
	unserved   bool
	overloaded bool
	r          Rest

	// out of allowance or credit for as long as magpie guessed: the vendor
	// named no time, nor did the user (asksAt)
	guessed bool

	// a failure counted past the account's, for its model alone (below)
	modelBackoff bool

	// a failure rested by a full window that counts some models only
	// (below): that model is out, not the account
	windowModel bool

	// set by keptUnder
	id string
}

// answer ends the reckoning with the Rest restAfterFailure returns.
func (fr *failureRest) answer(r0 Rest) bool {
	fr.r0 = r0
	return true
}

// notRested answers a failure that rests nothing: one a timed-only call
// doesn't publish, the request's own doing, the network's, a refusal
// every account gets alike, or a provider whose errors the user leaves to
// the client.
func (fr *failureRest) notRested() bool {
	s, c, header, body := fr.s, fr.c, fr.header, fr.body
	timedOnly := fr.timedOnly
	status, now := fr.status, fr.now
	if timedOnly && (status != http.StatusTooManyRequests || fr.why != failRate && fr.why != failQuota && fr.why != failCredit || remoteModelRest(c, fr.why, header)) {
		return fr.answer(Rest{})
	}
	if imageSizeLimitRefused(status, body) {
		// The provider is fine for smaller images; only this request's image
		// exceeds its limit, so a group may try a sibling without cooling it.
		return fr.answer(Rest{Why: fr.why, Status: status, By: "off", Until: now})
	}
	if fr.why == failOther && azureSuspended(c, status) {
		// an Azure key that answered before, refused 401: its
		// subscription disabled for its credit spent, back when Azure
		// enables it again (azure_suspended.go)
		fr.why = failSuspended
	}
	if fr.why == failCut {
		// a plugin ended the turn on purpose, its upstream's stream having
		// died mid-call (plugins#38): the account is as good as it was, the
		// request is asked again, and no rest and no failure counted (#2873)
		return fr.answer(Rest{Why: fr.why, Status: status, By: "off", Until: now})
	}
	if c.off {
		// an account or key turned off, pinned (pinOff): routing leaves it
		// out as it is, and a rest would stand over it once it is on
		return fr.answer(Rest{Why: fr.why, Status: status, By: "off", Until: now})
	}
	if c.p.PassesErrors() {
		// the user leaves its errors to the client (errors=pass): none of
		// its keys is set aside for one, and the next request is asked
		// as this one was
		return fr.answer(Rest{Why: fr.why, Status: status, By: "off", Until: now})
	}
	if header.Get(zdrHeader) != "" || zdrRefused(status, body) {
		// Command Code's Zero Data Retention setting refused the request:
		// the model and the account are as good as they were, and answer
		// as soon as the switch is off
		return fr.answer(Rest{Why: fr.why, Status: status, By: "off", Until: now})
	}
	if s.offlineFailure(c, status, body) {
		// this computer had no network: the provider is as good as it
		// was, and is asked again once the network is back (offline.go)
		return fr.answer(Rest{Why: failOffline, Status: status, By: "off", Until: now})
	}
	if fr.why == failUnreached {
		// a subscription account's request got no reply from its
		// vendor's host (unreached.go): every account of it goes the same
		// way and would have failed the same. Rested, each one asked in
		// turn sat out a minute and more for the network's doing (Conan
		// on Discord: six ChatGPT Team accounts "502 · failed" on EOF)
		return fr.answer(Rest{Why: failUnreached, Status: status, By: "off", Until: now})
	}
	if lanUnreached(c, status, body) {
		// a Remote magpie on a network this computer isn't on now: it
		// is passed over while it can't be reached, and asked again the
		// moment it can (lan_reach.go)
		return fr.answer(Rest{Why: fr.why, Status: status, By: "off", Until: now})
	}
	if regionRefused(status, failwords.Of(body)) {
		// the vendor refused where the request came from (regionWords):
		// the network's doing, and the edge's the connection reached, not
		// the account's. Every account asked on that connection was
		// refused the same, and all of them rested, while a new
		// connection answered seconds later (#5182). None is set aside
		// and the failure counts nowhere; the next try goes out on a new
		// connection (regionFresh)
		return fr.answer(Rest{Why: fr.why, Status: status, By: "off", Until: now})
	}
	if legalRefused(status, body) {
		// a 451: the vendor won't serve this request's content, which the
		// same account serves the moment a word of it changes (Winnie7572
		// on X). Not the account's doing: none is set aside, wherever the
		// 451 is read (a System One group, a stream's late error frame)
		return fr.answer(Rest{Why: failRefused, Status: status, By: "off", Until: now})
	}
	if status == http.StatusForbidden && provider.HarnessOnly(failwords.Of(body)) {
		// OpenRouter serving a free model only to the agent apps it lists
		// (provider.HarnessOnly): the app the request came from was
		// turned away, not the key, whose other models answer as before,
		// nor the model, which another agent's request may be served. Read
		// as the key's 403 it set every OpenRouter model aside
		// (Wade111999 on X); none is set aside and the failure counts
		// nowhere
		return fr.answer(Rest{Why: fr.why, Status: status, By: "off", Until: now})
	}
	if status == http.StatusBadRequest && wire.SignatureRefused.Match(failwords.Of(body)) {
		// Google turned a thought signature away as one it didn't give
		// (wire.SignatureRefused): the history's doing, not the account's. A
		// group that moved from Vertex AI to AI Studio was refused on every
		// account alike (mimi001234); none is set aside
		return fr.answer(Rest{Why: fr.why, Status: status, By: "off", Until: now})
	}
	if failwords.WorkBuddyModelState(c.p, status, body) {
		return fr.answer(modelMoment(fr.why, status, now))
	}
	if status == http.StatusBadGateway && fastjson.BodyHas(body, openCodeBare) {
		// OpenCode's bare 400 (openCodeBareRefusal, #3740) is about the
		// request, not the key: the key's other requests go through, so
		// none is set aside and the failure counts nowhere
		return fr.answer(Rest{Why: fr.why, Status: status, By: "off", Until: now})
	}
	if status == http.StatusBadRequest || status == http.StatusForbidden || status == http.StatusUnprocessableEntity {
		// a 403 too: Factory's usage policy check refuses at 403
		// (content_policy_rejected), which failureOf alone reads as the
		// account's; and a 422, NVIDIA NIM's content safety screening
		// (nimScreened)
		if _, ok := replyread.PolicyRefusal(body); ok {
			// the safety filter refused the request's content (#3274:
			// Codex's 400 cyber_policy), read from the vendor's error
			// object, never from words a body may echo of the request:
			// any account is refused it alike, so none is set aside and
			// the failure counts nowhere. The serve loop doesn't rest a
			// refusal it reads (failRefused); this holds for every other
			// route that rests one
			return fr.answer(Rest{Why: failRefused, Status: status, By: "off", Until: now})
		}
	}
	return false
}

// read reads what the failure says of the account and its model, a pool
// or an allowance to read, a model not served, a vendor overloaded, and
// begins the Rest with the vendor's words; a proxy that failed, or a
// limit on a provider set never to rest for one, ends it here.
func (fr *failureRest) read() bool {
	c, header, body := fr.c, fr.header, fr.body
	status, now := fr.status, fr.now
	// read before the allowance is asked again below: out of a pool that
	// counts some models only, the account's others are still in theirs
	// (Cursor's Auto with Other Models used up)
	fr.pooled = fr.why == failQuota && c.pooled(now)
	// and none to tell from: the account rests, narrowed once read (#2036)
	fr.unread = fr.why == failQuota && c.p.Account != nil && len(allowances(c.p.Account.UsageAgent())[c.p.Account.User]) == 0
	// or read before the model's own window filled: its pool is among them,
	// no window known full, and the refusal (Claude Code's "You've hit
	// your limit" names no window) may be that pool's. The reading asked
	// for below tells (Fable's week used up, the other weekly quota left:
	// kaitokiku on X)
	if !fr.unread && fr.why == failQuota && !fr.pooled && c.p.Account != nil && c.model != "" && c.full(now).IsZero() {
		fr.unread = allowances(c.p.Account.UsageAgent())[c.p.Account.User].Scoped(c.windowsModel())
	}
	// a model the key's plan doesn't serve rests alone, counted by itself
	// (#1235): the key's other models are still served. So does a ZCode
	// trial entry zcode.z.ai's firewall blocked (zcodeTrialBlocked): the
	// account's GLM Coding Plan goes to another host
	fr.unserved = fr.why == failOther && (modelRefused(status, body) || codeAssistModelMissing(c.p, status, body) || zcodeTrialBlocked(c, status, body))
	// the vendor too busy for the request: the model's moment, not the
	// account's fault (vendorOverloaded)
	fr.overloaded = fr.why == failOther && !fr.unserved && c.model != "" && vendorOverloaded(status, body)
	fr.r = Rest{Why: fr.why, Status: status, By: "cooldown", Error: restError(status, body)}
	if hint := c.p.RefusalHint(status, body); hint != "" {
		// a key at Anthropic's own API out of its organization's
		// credit, or a ClinePass key Cline doesn't take: the key's row
		// says what that means, after the vendor's words
		// (provider.RefusalHint)
		fr.r.Error += " — " + hint
	}
	if fr.why == failProxy {
		// the account is as good as it was; the proxy is the user's to start
		return fr.answer(fr.r)
	}
	if c.p.LimitRestOff && (fr.why == failQuota || fr.why == failCredit || fr.why == failRate || status == http.StatusTooManyRequests) {
		// the user set it never to rest for a limit (provider.LimitRestOff;
		// zoecats on Discord: a local aggregator says "quota exhausted"
		// for the moment it switches upstreams, and the next request goes
		// through): not set aside, sunk or counted, and asked as ever. A
		// key refused, a model not served or a plain failure rests it as
		// before
		fr.r.By, fr.r.Until = "off", now
		return fr.answer(fr.r)
	}
	if fr.why == failCredit || fr.why == failQuota {
		// the vendor's words, for quotaHeld to give again
		fr.r.said = provider.APIError(body, http.StatusText(status))
	}
	if codex.OutRefusal(c.p, provider.Responses, status, body) {
		fr.r.out = append([]byte(nil), body...)
		fr.r.outHeader = http.Header{}
		for k, vs := range header {
			if strings.HasPrefix(strings.ToLower(k), "x-codex-") {
				fr.r.outHeader[k] = slices.Clone(vs)
			}
		}
	}
	return false
}

// howLong works out how long the failure rests it, by its kind: out of
// credit or quota until the time named or the window renews, a rate
// limit, a restriction, a suspension, a verification, or a failure that
// says nothing of why on the backoff ladder.
func (fr *failureRest) howLong() bool {
	s, c, header, body := fr.s, fr.c, fr.header, fr.body
	sharedPool := fr.sharedPool
	status, now, unserved := fr.status, fr.now, fr.unserved
	overloaded := fr.overloaded
	switch fr.why {
	case failCredit:
		fr.d, fr.r.By, fr.guessed = creditRest, "credit", true
		if a := c.p.Account; a != nil && a.UsageAgent() == "codex" {
			// a ChatGPT account out of the credits its plan gives: they
			// come again with the plan, and the account answers again
			// once its own window renews, whichever comes first. Until the
			// time the refusal names, else the window its reading has
			// full (read whatever the credits it said it held: they are
			// what ran out), else a while; a reading that finds the window
			// renewed lifts it (renewed)
			al, _ := c.allowance()
			if w := failwords.ResetsAt(body, now); w > 0 {
				fr.d, fr.r.By = w, "resets"
			} else if w := resetsNoted(header, now); w > 0 {
				fr.d, fr.r.By = w, "resets"
			} else if t := al.Full(c.windowsModel(), provider.SpentShareOf(c.p.Routing), now); !t.IsZero() {
				fr.d, fr.r.By = t.Sub(now), "window"
			} else if w := retryAfter(header, now); w > chatgptCreditRest {
				fr.d, fr.r.By = w, "retry-after"
			} else {
				fr.d = chatgptCreditRest
			}
			fr.d, fr.guessed = min(fr.d, failwords.LongestMonthly), false
		} else if c.p.Account == nil && !remoteModelRest(c, fr.why, header) {
			// a key out of money: longer each time it is refused so
			// again (creditLadder). Rested by the id the rest is kept
			// under below; another computer's magpie rests its model
			// for it, as before
			id := c.restKey()
			if c.p.PaidBesideFree(c.model) || c.p.FreeBesidePaid(c.model) || modelLimited(c, fr.why, body) {
				id = c.restID()
			}
			fr.d, fr.r.By, fr.r.Failures, fr.guessed = creditBackoff(id, header, body, now)
		}
	case failQuota:
		// a plugin's account refused so again once that moment is over
		// (creditsRefusedAgain) rests as one with no credits, below
		again := c.creditsRefusedAgain(now)
		if c.onCredits() && !again {
			// a Codex account that holds credits refused as out of its
			// allowance: at the moment a window is used up ChatGPT may
			// turn a turn away before it spends the credits, and the next
			// goes through on them (Zhenzhen on Discord: a new session
			// answered at once). Benched until the window renews, days
			// off, it would leave its credits unspent; it is asked again
			// after a moment instead, and the reading asked for again
			// below tells whether it still holds them
			fr.d, fr.r.By = fallbackCooldown, "credits"
			if t := c.creditsStanding(now); !t.IsZero() {
				// a plugin's account asked while that moment stands (the
				// last one left) keeps its end: moved on by each
				// refusal, it would never be over (creditsRefusedAgain)
				fr.d = t.Sub(now)
			}
			break
		}
		// out of quota is out until the quota comes back: when the refusal
		// says (Claude Code's time, ChatGPT's resets_at — noted by
		// keepRetry once the error is put in words), else when the window
		// it filled renews, else as long as the vendor's headers ask — and
		// only a header is held to the longest wait, as a rate limit's
		// would be (#147: a ChatGPT account out until 21:34 read as back
		// "in 59 minutes", the resets_at turned Retry-After and cut to an
		// hour, then was tried, refused and benched again)
		fr.d, fr.r.By = quotaRest, "quota"
		// as long as the user set for this provider (#1772: Ollama
		// Cloud's weekly limit says nothing of when it renews), or until
		// the time of day they said its allowance comes back (#2008: a
		// free tier's daily quota)
		own := c.p.OwnQuotaRest(now)
		if own > 0 {
			fr.d = own
		}
		if w := failwords.ResetsAt(body, now); w > 0 {
			fr.d, fr.r.By = w, "resets"
		} else if w := clineBackIn(c, body); w > 0 {
			fr.d, fr.r.By = w, "resets"
		} else if w := resetsNoted(header, now); w > 0 {
			fr.d, fr.r.By = w, "resets"
		} else if t := c.full(now); !t.IsZero() {
			fr.d, fr.r.By = t.Sub(now), "window"
		} else if t := c.creditsWindow(again, now); !t.IsZero() {
			fr.d, fr.r.By = t.Sub(now), "window"
		} else if w := retryAfter(header, now); w > 0 && (w < longestWait || own <= w) {
			// a "try again in" cut to the longest wait asked for longer
			// still: the user's own longer rest stands then (#2008: a
			// daily quota's Retry-After of an hour or more had the seat
			// asked again every hour, whatever rest the user set)
			fr.d, fr.r.By = w, "retry-after"
		}
		if fr.r.By == "quota" && own <= 0 && copilotQuotaOut(c.p, status, body) {
			// GitHub's 402 is the account's allowance spent, for the
			// month (copilotQuotaOut): no moment's refusal to ask again
			// in a minute, but the next rung of its ladder, held from
			// the first refusal (copilotHeld)
			fr.d, fr.r.Failures = copilotBackoff(c, now)
		}
		// a month's allowance whose refusal named its reset is out till
		// then, past the week's cap (#3276); nothing else is held longer
		fr.guessed = fr.r.By == "quota" && own <= 0 && fr.r.Failures == 0
		longest := longestQuota
		if fr.r.By == "resets" && failwords.Monthly.Match(failwords.Of(body)) {
			longest = failwords.LongestMonthly
		}
		fr.d = min(fr.d, longest)
	case failRate:
		fr.d, fr.r.By, fr.r.Failures = s.rateRest(c, header, body, sharedPool, now)
	case failRestricted:
		// out until the vendor lifts it: an appeal, not a wait (#1849).
		// Its words, for restrictedHeld to give again while it rests
		fr.d, fr.r.By = restrictedRest, "restricted"
		if googleSuspended(c.p, status, body) {
			// disabled for Google's terms: out until the user checks it
			// again or removes it, its row saying so (disabledRest)
			fr.d, fr.r.By, fr.r.Vendor = disabledRest, "disabled", "Google"
		}
		fr.r.said = provider.APIError(body, http.StatusText(status))
	case failSuspended:
		// until it answers again: asked in the background (probeable)
		fr.d, fr.r.By = suspendedRest, "suspended"
	case failVerify:
		fr.d, fr.r.By = verifyRest, "verify"
		// the error as the agent was given it, and the link in it
		fr.r.said, fr.r.hold = provider.APIError(body, ""), now.Add(verifyHold)
		if !json.Valid(body) {
			link, _ := provider.Verification(body)
			fr.r.said = provider.VerifyMessage(string(body), link)
		}
		fr.r.Link, _ = provider.Verification([]byte(fr.r.said))
	default:
		// the provider set never to rest after a failure that says nothing
		// of why (provider.RestCapOff; Kismet Alan on Discord: a relay's
		// or an account pool's unknown errors come now and then, and the
		// next request often goes through): it isn't set aside, nor its
		// failure counted. A key refused, a model not served, or a window
		// full still rests it, as they say why
		if c.p.NoFailRest() && fr.why == failOther && !unserved && status != http.StatusUnauthorized && status != http.StatusForbidden && (c.p.Account == nil || c.full(now).IsZero()) {
			fr.r.By, fr.r.Until = "off", now
			return fr.answer(fr.r)
		}
		if overloaded {
			// the vendor's servers too busy for anyone (celestial_eagle_99230
			// on Discord: ChatGPT's 529 server_is_overloaded on gpt-6-sol
			// rested eight Plus accounts each up to the 10-minute cap,
			// "failed 5 times in a row", and left nothing to answer). It
			// says nothing of the account: no failure is counted on its
			// ladder, and its model alone sits out on it, on a ladder of
			// its own (restOverload). Flat at 30s, an account that
			// answered 529 for days was asked again every half a minute,
			// and more as each of Codex's retries asked it (希莉綾 on
			// Discord: two ChatGPT Business accounts banned after days of
			// 529s)
			fr.d, fr.r.By, fr.r.Failures = s.restOverload(c, header, now)
			break
		}
		counted := c.restKey()
		if unserved {
			counted = c.restID()
		}
		// failing again while it still rests for a failure of this kind —
		// asked all the same, as the last one left, or by the request's
		// own patience going over every account again — keeps the count
		// where it is, as a rate limit does (rateRest): it climbs once a
		// rest has ended and it fails again. Before, one request whose
		// model failed alike on every account (a 5xx, asked a dozen times
		// over by patience) counted each account a dozen times and rested
		// them all the 10-minute cap at once (ly on Discord: seven Codex
		// accounts on gpt-6-astra, all resting minutes)
		again := backingOff(counted, now) || !unserved && c.model != "" && backingOff(c.restID(), now)
		s.routed.Lock()
		if !again {
			s.routed.failures[counted]++
		}
		n := max(s.routed.failures[counted], 1)
		// the model's own count too, which only its own answer clears: on
		// an account serving several models, a sibling's answer clears
		// the account's count, and a model that keeps failing between
		// them rested a minute forever (#2241, weizsw). Counted past the
		// account's, a sibling answered since it last did, so the failure
		// is the model's: it climbs its own ladder and rests alone. A
		// candidate naming no model has no sibling to tell apart
		if !unserved && c.model != "" {
			if !again {
				s.routed.failures[c.restID()]++
			}
			if own := s.routed.failures[c.restID()]; own > n {
				n, fr.modelBackoff = own, true
			}
		}
		s.routed.Unlock()
		fr.d, fr.r.By, fr.r.Failures = min(fallbackCooldown<<min(n-1, 10), c.p.RestCapOr(longestRetry)), "backoff", n
		// a subscription that failed with a window full is out of it,
		// whatever it said; a key isn't: a relay out of accounts for
		// everyone (sub2api's 503) says nothing of the key's own windows.
		// Held to the longest an account out of quota sits out: the window
		// is the vendor's reading, and one read a year off (a /usage date
		// with no year) would bench the account until someone noticed.
		// Not a refusal (401, 403) that names no quota: one that did is
		// failQuota already, and a plain 403 is about the key or the
		// request, so a cached reading of 98% benched a working account
		// until its window reset (plugins#243, zygs1083-dotcom)
		if t := c.full(now); !t.IsZero() && c.p.Account != nil && !unserved && status != http.StatusUnauthorized && status != http.StatusForbidden {
			fr.d, fr.r.By, fr.modelBackoff = min(t.Sub(now), longestQuota), "window", false
			// and when every full window that counts the model counts
			// some models only (Pooled), the model rests, not the
			// account: its other models are still in theirs
			// (plugins#817, zane668: ZCode's GLM-5.3 bucket spent, its
			// "exceed quota limit" read as a reply that did not stream,
			// rested the account a day, GLM-5.3-Flash's own bucket with
			// 71% left with it). A window of the whole account full
			// rests the account, as before
			fr.windowModel = c.pooled(now)
		}
		if fr.r.By == "backoff" && status >= http.StatusInternalServerError && c.reserve == 0 && c.p.AtOnce() > 0 {
			// one of the accounts a provider keeps at once (keepAtOnce)
			// failed with a 5xx that says nothing of it, as a gateway
			// page between the vendor and its servers does: once is
			// counted and not rested. A rest hands its seat to a reserve
			// for the whole rest, and every request, the conversations
			// on it, new ones and its subagents went to the reserve and
			// spent its allowance (NiroD721 on X: one 502 on a Codex
			// subagent's request, accounts at once 1). The request goes
			// on to the reserve all the same; the next one asks it
			// first, and a second failure in a row rests it from a
			// minute, as the ladder does
			if n == 1 {
				// Key, for unforbid to take the count back when an alike
				// failure on a mate says the request was at fault
				fr.r.By, fr.r.Until, fr.r.Failures, fr.r.Key = "once", now, n, c.restKey()
				return fr.answer(fr.r)
			}
			fr.d = min(fallbackCooldown<<min(n-2, 10), c.p.RestCapOr(longestRetry))
		}
	}
	return false
}

// until sends a rate limit's scope to the back of the order, has the
// allowance read again, holds the rest to the most the user set, and sets
// when it ends and whose it is.
func (fr *failureRest) until() bool {
	c, header, body, sharedPool := fr.c, fr.header, fr.body, fr.sharedPool
	timedOnly := fr.timedOnly
	now := fr.now
	if timedOnly && !vendorTimed(fr.r) {
		return fr.answer(Rest{})
	}
	// A rate limit with quota left sends its scope to the back of the order.
	if fr.why == failRate && c.full(now).IsZero() && !(c.isOpenRouterFree() && sharedPool) {
		if remoteModelRest(c, failRate, header) || modelLimitedBy(c, failRate, header, body) || freeRateAlone(c, failRate) {
			sink(c.restID(), now)
		} else {
			sink(c.restKey(), now)
		}
	}
	// an account is kept by the agent its usage is asked of: a plugin's
	// by the plugin's provider ("plugin:grok"), not by "plugin"
	if a := c.p.Account; a != nil && fr.why != failOther && fr.why != failVerify && fr.why != failRestricted {
		staleAllowance(a.UsageAgent(), a.User) // ask again what it has left
		if fr.why == failQuota && a.UsageAgent() == "codex" {
			// the account Codex is signed in to may be out: the Codex app
			// greys its Send till it knows magpie is its provider
			codexMayBeUsedUp(a.User)
		}
	} else if a == nil && fr.why != failOther && fr.why != failVerify && fr.why != failRestricted && fr.why != failSuspended {
		staleKeyAllowance(c.p) // a key that reads its windows, too
	}
	if most := c.p.LimitRestMost(); most > 0 && fr.d > most && (fr.why == failQuota || fr.why == failCredit || fr.why == failRate || fr.r.By == "window") {
		// the user set the most a limit rests it (provider.LimitRestCap,
		// #1421, LoneFireBlossom): a time the vendor named, a window read
		// full or magpie's own guess, each held to it. A key refused, a
		// model not served or a failure that keeps on is as before
		fr.d = most
	}
	fr.r.Until = onWall(now.Add(fr.d))
	if a := c.p.Account; a != nil {
		fr.r.agent, fr.r.user = a.UsageAgent(), a.User
	} else if fr.why == failQuota {
		// a key out of its own windows is back as soon as they are read
		// full no more, not only when they start again: its owner may
		// raise its limit, or reset its usage
		fr.r.user = provider.KeyAllowanceID(c.p)
	}
	return false
}

// keptUnder picks what the rest is kept under: the account or key, or the
// model alone where the failure is that model's.
func (fr *failureRest) keptUnder() {
	c, header, body, sharedPool := fr.c, fr.header, fr.body, fr.sharedPool
	status, pooled, unserved := fr.status, fr.pooled, fr.unserved
	overloaded := fr.overloaded
	fr.id = c.restKey()
	// OpenRouter identifies a provider's shared pool separately from its
	// account-wide free-tier limit. Only the former leaves sibling models ready.
	if fr.why == failRate && c.isOpenRouterFree() && sharedPool {
		fr.id = c.restID()
	}
	// a refusal that names its reset and points to the account's other
	// models is the model's limit: the others still answer (WorkBuddy's
	// "您也可以切换其他模型继续使用", #1669)
	if pooled || unserved || fr.modelBackoff || fr.windowModel || overloaded || fr.why == failQuota && failwords.ResetsWhen.Match(failwords.Of(body)) && failwords.OtherModels.Match(failwords.Of(body)) {
		fr.id = c.restID()
	}
	// a free model's allowance spent, the key's paid model offered, is the
	// free model's (Token Harbor, Boss_Xiaoyin on X)
	if fr.why == failQuota && failwords.PaidModelOffered.Match(failwords.Of(body)) {
		fr.id = c.restID()
	}
	// Cline's daily limit of one free model is that model's: its others,
	// free or the plan's, still answer (#1398, wuasakura)
	if fr.why == failQuota && clineModelLimited(c, body) {
		fr.id = c.restID()
	}
	// a ZCode Start Plan trial entry ended or spent is that entry's: the
	// account's GLM Coding Plan models still answer (#3661)
	if fr.why == failQuota && zcodeTrialRefused(c, status, body) {
		fr.id = c.restID()
	}
	// and so is its 3012: zcode.z.ai's, not the GLM Coding Plan's host's
	if zcodeTrialRestricted(c, fr.why) {
		fr.id = c.restID()
	}
	// a relay's 429 that names the model whose credentials cooled down, a
	// vendor's that names the model it limits (modelNamed), or
	// Antigravity's for the model's pool (antigravityPoolSpent), is
	// that model's: its siblings on the same key still answer upstream,
	// and the model's own sentence rests with the model, not on every
	// sibling's refusal (#3039)
	if modelLimitedBy(c, fr.why, header, body) {
		fr.id = c.restID()
	}
	// out of credit, or of a quota, on a model that costs credits where
	// the subscription serves other models free is that model's: the free
	// ones draw on no credits, and the account still serves them (Creat.wu
	// on Discord: WorkBuddy AI's 14018 "Credits exhausted" on glm-5.3-flash
	// rested the account, and its free models went nowhere; Winnie7572 on
	// X and tkhs101's #7496: OpenCode Go's weekly limit on a paid model
	// rested the key, and its free models, which Go still served, were
	// answered the kept 429 in a millisecond). A free model the vendor
	// refuses all the same rests on its own refusal, which says nothing
	// of the paid ones (ggbdpq). Its rate limit is its own too (xzhih on
	// X): a 429 on hy4-flash-free held glm-5.3, which the key's windows
	// still had room for, for the rate limit's time
	if (fr.why == failCredit || fr.why == failQuota) && (c.p.PaidBesideFree(c.model) || c.p.FreeBesidePaid(c.model)) || freeRateAlone(c, fr.why) {
		fr.id = c.restID()
	}
	if remoteModelRest(c, fr.why, header) {
		fr.id, fr.r.there = c.restID(), true
	}
	fr.r.Key = fr.id
	if fr.id == c.restID() {
		fr.r.Model = c.model
	}
}

// note keeps the rest, or the longer one already standing for it, tells
// the Claude switch and the pool, saves it, and asks for a probe, the
// limit's row and a reading of what the account has left.
func (fr *failureRest) note() {
	s, c, header, body := fr.s, fr.c, fr.header, fr.body
	now := fr.now
	fr.r.Rate = rateUntilSaid(fr.why, fr.r.By, body)
	fr.r.Probed = probeable(c, fr.r, header, now) && !probeMissed(fr.id, now)
	restingUntil.Lock()
	if fr.why == failQuota || fr.why == failCredit {
		// out for as long as magpie guessed: refused so the time before
		// too, it is held from now on, and asked again a minute on; a
		// refusal on its own is asked once more. A time the vendor named,
		// or the user set, holds it from the first
		if fr.guessed {
			prev, had := restingUntil.note[fr.id]
			fr.r.first = !had || prev.Why != failQuota && prev.Why != failCredit
			fr.r.askAt = now.Add(fallbackCooldown)
		}
	}
	kept := keptRest(fr.r) || keptRest(restingUntil.note[fr.id])
	// a failure answering while a longer rest still stands doesn't shorten
	// it (#3289, wjq990112): a 429 resting for the minute it starts at used
	// to replace the half-hour rest a 402 out of credit had taken a moment
	// before, and the account was asked again as soon as it ended, refused,
	// and rested again, round after round. Whichever rest ends later
	// stands, as a slow start's does here, and a rest narrowed to a model
	// keeps the longer of the two. A time magpie only guessed (askAt set:
	// a quota or credit refusal that named none) gives way to the same
	// refusal's time the vendor names later, though it is sooner: the
	// vendor's word is what the guess stood in for
	prev := restingUntil.note[fr.id]
	named := !prev.askAt.IsZero() && prev.Why == fr.r.Why && (fr.r.By == "resets" || fr.r.By == "retry-after")
	if until, ok := restingUntil.m[fr.id]; !ok || !until.After(fr.r.Until) || named {
		restingUntil.m[fr.id] = fr.r.Until
		restingUntil.note[fr.id] = fr.r
	}
	standing := restingUntil.m[fr.id]
	restingUntil.Unlock()
	if a := c.p.Account; a != nil && a.UsageAgent() == "claude" && fr.why == failQuota && fr.id == c.restKey() {
		// a Claude account rested whole for its allowance is out for the
		// switch too, till the same time (claude-limits.json): it moved
		// Claude Code onto an account the gateway had set aside. A rest
		// of one model (Fable's own limit) leaves the account in
		provider.NoteClaudeOut(a.User, standing, fr.r.said, fr.r.By == "resets" || fr.r.By == "window" || fr.r.By == "retry-after")
	} else if a != nil && a.UsageAgent() == "claude" && fr.why == failQuota && fr.id == c.restID() {
		// and rested for its model's family alone (Anthropic's "You've
		// hit your Fable limit"), it is out for that family alone: the
		// switch still takes it as a spare for Claude Code on Opus
		provider.NoteClaudeModelOut(a.User, c.model, standing, fr.r.said, fr.r.By == "resets" || fr.r.By == "window" || fr.r.By == "retry-after")
	}
	if fr.id == c.restKey() && (fr.why == failQuota || fr.why == failCredit) {
		// a pool routed Until used up goes on from it, though it renews
		// before the pool's next request (dzxx0496); one model of it
		// refused leaves the account in use for the others
		routes.Drained(c.rest)
	}
	if kept {
		saveRests() // a magpie started again rests it out, and climbs on
	}
	if fr.r.Probed {
		s.probeLater(c.p, fr.r, now)
	}
	// shown on its row till the limit is over, past its rest
	noteLimit(fr.r, header, body, now)
	if fr.unread && fr.id == c.restKey() && fr.id != c.restID() {
		narrowing.Add(1)
		go narrowWhenRead(c, fr.r, awaitAllowance, allowances)
	}
}
