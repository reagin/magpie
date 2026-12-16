package gateway

import (
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/egress"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
	providerclaude "github.com/yetone/magpie/internal/provider/claude"
	"github.com/yetone/magpie/internal/provider/workbuddy"
)

// failure says why a reply failed.
func failure(status int, body []byte) string {
	status = carriedStatus(status, body)
	if status == http.StatusBadGateway && (failwords.ProxyDown.Match(body) || failwords.RecordWords.Match(body) || fastjson.BodyHas(body, closedUnsentWords) || fastjson.BodyHas(body, stalledWords) || fastjson.BodyHas(body, egress.HeldWords)) {
		// the proxy didn't take the connection, the network closed each new
		// one before the request was sent (errClosedUnsent), or a box
		// between mangled the TLS stream under it (failwords.RecordWords): nothing
		// the vendor could read reached it, and the account is as good as
		// it was. Read as the account's failure, it rested ChatGPT accounts
		// whose window was full till the window renewed, days off, shown as
		// "502 · 失败" (dealyang_ on X). A Claude request magpie held for
		// its way out's region (egress.Hold) never left either
		return failProxy
	}
	if _, ok := provider.Verification(body); ok && (status == 401 || status == 403) {
		return failVerify
	}
	// the words are matched decoded, too
	body = failwords.Of(body)
	switch {
	case fastjson.BodyHas(body, claude.TUIErrLead):
		// magpie's own error for Claude Code's interactive mode refusing
		// or failing to start: its quoted TUI screen can mention a usage
		// limit (such as the cold-resume dialog's "5-hour usage limit"),
		// which is not an account out of quota, credit, or rate-limited
		return failOther
	case failwords.Cut.Match(body):
		// a plugin ended the turn on purpose: its upstream's stream died
		// mid-call, and the call it was reading isn't the answer
		// (plugins#38). The cut is transient and nobody's fault — the next
		// answer mostly isn't one — so the request is asked again, and
		// nobody rests (#2873)
		return failCut
	case failwords.RestrictedSaid(status, body):
		return failRestricted
	case overflowed(status, body):
		// Kimi's "exceeded model token limit" is the conversation's
		// length, not the plan's
		return failOther
	case demandRefused(status, body):
		// the vendor too busy for anyone just now, whatever else it says
		// ("or upgrade to a monthly subscription for priority access"):
		// its moment, not the account out of credit or quota (煮酒 on
		// Discord, 12-07). A 429 is a rate limit's short rest; any other
		// status rests the model a moment (vendorOverloaded)
		if status == http.StatusTooManyRequests {
			return failRate
		}
		return failOther
	case status == 402 && failwords.UsedUp.Match(body) && !failwords.Credit.Match(body) && !fastjson.BodyHas(body, "insufficient_quota"):
		// a 402 that says a usage limit and nothing of money is out of
		// quota, not of credit: Factory's "You've reached your weekly
		// standard usage limit (resets in …). Switch to Droid Core …" is
		// Standard's pool, which counts some models only, and read as the
		// account out of credit it rested Droid Core with it (#1979)
		return failQuota
	case status == 402, failwords.Credit.Match(body) && (status != 429 || failwords.Broke.Match(body)),
		fastjson.BodyHas(body, "insufficient_quota") && !failwords.MinuteRate(body):
		return failCredit
	case status == 429 && (failwords.ResetsWhen.Match(body) || failwords.ZhipuResets.Match(body) || failwords.ResetsDated.Match(body)):
		// out until the time it names, in whichever language it said so:
		// WorkBuddy's Chinese refusal read as out of quota (用量), its English
		// one as a rate limit, and each rested its own fallback (#1669).
		// Zhipu's 1308 and 1310 name theirs without a zone
		// (failwords.ZhipuResets): through its Anthropic endpoint, typed
		// rate_limit_error, "[1308][已达到 5 小时的使用上限。您的限额将在 … 重置。]" read as a rate
		// limit, so no reading of the key's windows lifted it, and a window
		// reset on Zhipu's side was refused here till the old time (#3013,
		// ColinWOoOOooo on X). A date written in words too
		// (failwords.ResetsDated): Token Harbor's "period starts on 8 Dec 2026
		// at 12:56 UTC" read as a minute's rate limit (Boss_Xiaoyin)
		return failQuota
	case failwords.ConcurrentLimit(status, body):
		// too many requests in flight at once (Kimi Code's 403
		// access_terminated_error "You've reached your concurrent request
		// limit…"): over as one of them finishes, like a rate limit, not a
		// plan's quota spent
		return failRate
	case status == 429 && failwords.MinuteRate(body):
		// a limit per minute, whatever it calls itself: back in a
		// minute, not a plan used up (minuteWords)
		return failRate
	case status == 429 && !failwords.Credit.Match(body) && failwords.BackSoon(body):
		// back within a wait a provider's patience can cover, as it says
		// itself, whatever else it says: a LAN aggregator's "Usage has
		// exceeded the frequency limit. … Your usage limit for the
		// original model will reset in 1 minutes." read as a plan used up
		// ("usage limit") and went to the agent at once, never waited
		// for (zoecats on Discord). A limit that says it is back in
		// hours stays out of quota below
		return failRate
	case status == 429 && failwords.Rate.Match(body) && !failwords.Planned.Match(failwords.URL.ReplaceAll(body, nil)):
		return failRate
	case status >= 500 && failwords.QuotaCodes.Match(body), status < 500 && failwords.UsedUp.Match(body), status == 429 && failwords.Planned.Match(body):
		return failQuota
	case status == 429:
		return failRate
	}
	return failOther
}

// failureOf says why c's reply failed: a Claude account's sign-in that
// Anthropic refused is told as one (provider/claude_auth.go), passed over
// till it is signed in again; another vendor saying the same words fails
// as failure says, and rests as before.
func failureOf(c candidate, status int, body []byte) string {
	status = carriedStatus(status, body)
	if status >= 400 && c.p.Account != nil && c.p.Account.Agent == "claude" && providerclaude.SignInRequired(string(body)) {
		return failAuth
	}
	// a subscription's sign-in its vendor revoked (#1793): no wait mends it
	if provider.RevokedAccount(c.p.Account) && provider.SignInRevoked(status, body) {
		return failAuth
	}
	if restrictedRefused(c.p, status, body) {
		return failRestricted
	}
	if failwords.DashScopeRate(c.p, status, body) {
		return failRate
	}
	if failwords.GrokBalanceOut(c.p, status, body) || copilotQuotaOut(c.p, status, body) {
		return failQuota
	}
	f := failure(status, body)
	if f == failOther && unreached(c, status, body) {
		// no reply from the account's host: the way there, not the
		// account (unreached.go)
		return failUnreached
	}
	return f
}

// copilotQuotaOut says p is a Copilot account (magpie's own sign-in) and
// GitHub refused it with a 402. GitHub's own client reads every 402 from
// Copilot as its quota exceeded (vscode-copilot-chat's chatMLFetcher:
// ChatFailKind.QuotaExceeded, "Free tier quota exceeded" when the body
// says nothing more; getQuotaHitMessage words it as the monthly chat
// messages, or the premium requests, used up until the allowance
// renews), never as money owed. Read as out of credit by its "payment"
// word, a Copilot account refused so rested half an hour, and alone
// left it was asked on every request all the same, refused "402
// Payment Required: payment required" after 6 to 12 seconds each, a
// Codex turn's WebSocket first (AlanOpsLab, plugins#2123). Out of quota
// it rests until the window renews, as its reading says, else
// copilotQuotaLadder, and is held (quotaHeld, copilotHeld). Another
// vendor's 402 is its own.
func copilotQuotaOut(p provider.Provider, status int, body []byte) bool {
	return status == http.StatusPaymentRequired && copilotAccount(p)
}

// copilotQuotaLadder is how long a Copilot account refused 402 sits out
// when neither GitHub (Retry-After, a reset) nor its reading (a window
// full) says when it is back (copilotBackoff): its allowance is a
// month's, renewed on its quota_reset_date, so each refusal after a rest
// ended rests it longer, up to a day. A reading that finds the window
// renewed lifts it (renewed), and so does "Try now".
var copilotQuotaLadder = []time.Duration{quotaRest, time.Hour, 4 * time.Hour, 12 * time.Hour, 24 * time.Hour}

// copilotBackoff is the rest of c, a Copilot account refused 402 with no
// time named, and its rung on copilotQuotaLadder: the same rung while
// the last rest still runs, one up once it has ended, kept under the
// account or its model alike. An answer, or "Try now", starts it over.
func copilotBackoff(c candidate, now time.Time) (time.Duration, int) {
	n := 1
	restingUntil.Lock()
	for _, id := range []string{c.restKey(), c.restID()} {
		prev, ok := restingUntil.note[id]
		if !ok || prev.Why != failQuota || prev.By != "quota" || prev.Failures == 0 {
			continue
		}
		if until, had := restingUntil.m[id]; had && now.Before(until) {
			n = max(n, prev.Failures)
		} else if had {
			n = max(n, prev.Failures+1)
		}
	}
	restingUntil.Unlock()
	n = min(n, len(copilotQuotaLadder))
	return copilotQuotaLadder[n-1], n
}

// restrictedRefused says p's vendor restricted the account: magpie's
// words for it (failwords.RestrictedSaid), or WorkBuddy's own answer as
// it came — its code 11140 or its displayMsg's words — from a WorkBuddy
// account, the built-in's or the plugin's. Another vendor's code 11140 is
// its own, and isn't read so.
func restrictedRefused(p provider.Provider, status int, body []byte) bool {
	w := failwords.Of(body)
	if failwords.RestrictedSaid(status, w) {
		return true
	}
	return media.IsWorkBuddy(p) && workbuddy.Restricted(status, w) || googleSuspended(p, status, body) || failwords.ClaudeAccountOff(p, status, body)
}

// googleSuspended says Google suspended p, an account signed in to
// Antigravity or Gemini CLI, for its terms (failwords.GoogleToS): the
// account, not the model or the request, until an appeal goes through.
// Read as any failure, it rested a minute, doubling to ten, and was asked
// again, and refused, every ten minutes for good. Another vendor's same
// words are its own, and aren't read so.
func googleSuspended(p provider.Provider, status int, body []byte) bool {
	if status != http.StatusForbidden || !googleSignIn(p) {
		return false
	}
	return failwords.GoogleToS.Match(failwords.Of(body))
}

// googleSignIn says p is signed in to Google's Code Assist with a Google
// account: the built-in Antigravity or Gemini CLI account, or the
// community plugin's that does the same, the Antigravity plugin's (OAuth),
// agy-cli's (Google's own agy program) or agy-tui's (the same agy, driven
// through its own interactive mode). A plugin account's Agent is
// "plugin", so a suspended plugin account was read as an unknown failure
// and asked again every few minutes (plugins#1148). agy-tui was left out:
// its "Third-party quota reached" on Opus rested the whole account, and
// Gemini 4 Neon, its own pool 97% left, was answered Opus's 429 from the
// rest in 10 ms until the reset (plugins#2093, evan-hakuya).
func googleSignIn(p provider.Provider) bool {
	switch accountAgent(p) {
	case "antigravity", "gemini":
		return true
	}
	switch p.PluginProvider() {
	case "antigravity", "agy-cli", "agy-tui":
		return true
	}
	return false
}

// modelMoment is the rest of a failure that is the model's moment, not
// the account's (WorkBuddy's 400 11133, failwords.WorkBuddyModelState,
// #8096): the account is as good as it was, so none is set aside and the
// failure counts nowhere.
func modelMoment(why string, status int, now time.Time) Rest {
	return Rest{Why: why, Status: status, By: "off", Until: now}
}
