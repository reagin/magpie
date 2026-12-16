package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/egress"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
	providerclaude "github.com/yetone/magpie/internal/provider/claude"
	"github.com/yetone/magpie/internal/provider/copilot"
	"github.com/yetone/magpie/internal/provider/workbuddy"
)

// failure says why a reply failed.
func failure(status int, body []byte) string {
	status = carriedStatus(status, body)
	if status == http.StatusBadGateway && (proxyDown.Match(body) || recordWords.Match(body) || fastjson.BodyHas(body, closedUnsentWords) || fastjson.BodyHas(body, stalledWords) || fastjson.BodyHas(body, egress.HeldWords)) {
		// the proxy didn't take the connection, the network closed each new
		// one before the request was sent (errClosedUnsent), or a box
		// between mangled the TLS stream under it (recordWords): nothing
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
	body = wordsOf(body)
	switch {
	case fastjson.BodyHas(body, claude.TUIErrLead):
		// magpie's own error for Claude Code's interactive mode refusing
		// or failing to start: its quoted TUI screen can mention a usage
		// limit (such as the cold-resume dialog's "5-hour usage limit"),
		// which is not an account out of quota, credit, or rate-limited
		return failOther
	case cutWords.Match(body):
		// a plugin ended the turn on purpose: its upstream's stream died
		// mid-call, and the call it was reading isn't the answer
		// (plugins#38). The cut is transient and nobody's fault — the next
		// answer mostly isn't one — so the request is asked again, and
		// nobody rests (#2873)
		return failCut
	case restrictedSaid(status, body):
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
	case status == 402 && usedUpWords.Match(body) && !creditWords.Match(body) && !fastjson.BodyHas(body, "insufficient_quota"):
		// a 402 that says a usage limit and nothing of money is out of
		// quota, not of credit: Factory's "You've reached your weekly
		// standard usage limit (resets in …). Switch to Droid Core …" is
		// Standard's pool, which counts some models only, and read as the
		// account out of credit it rested Droid Core with it (#1979)
		return failQuota
	case status == 402, creditWords.Match(body) && (status != 429 || brokeWords.Match(body)),
		fastjson.BodyHas(body, "insufficient_quota") && !minuteRate(body):
		return failCredit
	case status == 429 && (resetsWhen.Match(body) || zhipuResets.Match(body) || resetsDated.Match(body)):
		// out until the time it names, in whichever language it said so:
		// WorkBuddy's Chinese refusal read as out of quota (用量), its
		// English one as a rate limit, and each rested its own fallback
		// (#1669). Zhipu's 1308 and 1310 name theirs without a zone
		// (zhipuResets): through its Anthropic endpoint, typed
		// rate_limit_error, "[1308][已达到 5 小时的使用上限。您的限额将在 …
		// 重置。]" read as a rate limit, so no reading of the key's windows
		// lifted it, and a window reset on Zhipu's side was refused here
		// till the old time (#3013, ColinWOoOOooo on X). A date written
		// in words too (resetsDated): Token Harbor's "period starts on 8 Dec
		// 2026 at 12:56 UTC" read as a minute's rate limit (Boss_Xiaoyin)
		return failQuota
	case concurrentLimit(status, body):
		// too many requests in flight at once (Kimi Code's 403
		// access_terminated_error "You've reached your concurrent request
		// limit…"): over as one of them finishes, like a rate limit, not a
		// plan's quota spent
		return failRate
	case status == 429 && minuteRate(body):
		// a limit per minute, whatever it calls itself: back in a
		// minute, not a plan used up (minuteWords)
		return failRate
	case status == 429 && !creditWords.Match(body) && backSoon(body):
		// back within a wait a provider's patience can cover, as it says
		// itself, whatever else it says: a LAN aggregator's "Usage has
		// exceeded the frequency limit. … Your usage limit for the
		// original model will reset in 1 minutes." read as a plan used up
		// ("usage limit") and went to the agent at once, never waited
		// for (zoecats on Discord). A limit that says it is back in
		// hours stays out of quota below
		return failRate
	case status == 429 && rateWords.Match(body) && !plannedWords.Match(urlWords.ReplaceAll(body, nil)):
		return failRate
	case status >= 500 && quotaCodes.Match(body), status < 500 && usedUpWords.Match(body), status == 429 && plannedWords.Match(body):
		return failQuota
	case status == 429:
		return failRate
	}
	return failOther
}

// concurrentLimit says a 403 or 429 refusal is a cap on requests in flight
// (concurrentWords), not a longer usage window or a spent balance.
func concurrentLimit(status int, body []byte) bool {
	if status != http.StatusForbidden && status != http.StatusTooManyRequests {
		return false
	}
	w := urlWords.ReplaceAll(wordsOf(body), nil)
	return concurrentWords.Match(w) && !creditWords.Match(w) && !brokeWords.Match(w) &&
		!resetsWhen.Match(w) && !zhipuResets.Match(w) && !resetsDated.Match(w) &&
		!concurrentLongWords.Match(w)
}

// minuteRate says a 429's words name a limit per minute or less
// (minuteWords), and nothing longer or spent beside it: no longer window
// (longWords), no balance spent (brokeWords). Words in a link don't
// count. A body carrying the quota code insufficient_quota reads here
// too when its words say a rate: SenseNova's token-plan gateway answers
// its throttle with the code beside the type rate_limit_error and the
// message "inference exceeds tpm/rpm limit" over a pool half up — read
// from its body it was out of credit, from the words magpie gave the
// agent a rate limit, and the same text was both the same day (#5006).
// The code is the gateway's throttle code, not its balance: OpenAI's own
// out-of-credit (its message names no rate) reads credit as before.
func minuteRate(body []byte) bool {
	body = urlWords.ReplaceAll(body, nil)
	return minuteWords.Match(body) && !longWords.Match(body) && !brokeWords.Match(body)
}

// dashScopeTokenRate: DashScope's (Model Studio's) 429 for the tokens
// per minute or second its account is allowed, which it words as a
// quota: Throttling.AllocationQuota "Allocated quota exceeded, please
// increase your quota limit.", or in OpenAI's shape insufficient_quota
// "You exceeded your current quota, please check your plan and billing
// details." — both "超出TPM/TPS限制" in its error-code list
// (help.aliyun.com/zh/model-studio/error-code). Its free allowance used
// up ("Free allocated quota exceeded."), its Coding Plan's hour, week or
// month ("hour allocated quota exceeded") and arrears (400 Arrearage) are
// worded otherwise. OpenAI's own insufficient_quota is out of credit, so
// this is DashScope's alone.
var dashScopeTokenRate = lazyre.New(`Allocated quota exceeded, please increase your quota limit|"(?:code|type)"\s*:\s*"insufficient_quota"`)

// dashScopeRate says p is DashScope and its 429 is a rate per minute or
// second (dashScopeTokenRate), not its free allowance or a plan's window.
func dashScopeRate(p provider.Provider, status int, body []byte) bool {
	if status != http.StatusTooManyRequests || !media.DashScope(p) {
		return false
	}
	w := wordsOf(body)
	if fastjson.BodyHas(bytes.ToLower(w), "free allocated quota") || longWords.Match(urlWords.ReplaceAll(w, nil)) {
		return false
	}
	return dashScopeTokenRate.Match(w)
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
	if dashScopeRate(c.p, status, body) {
		return failRate
	}
	if grokBalanceOut(c.p, status, body) || copilotQuotaOut(c.p, status, body) {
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

// Grok Build's 402 for a plan's allowance spent says "Grok Build usage
// balance exhausted". Its "balance" reads as money (creditWords), but the
// allowance is a window that renews, and the usage card knows when.

// grokBalanceOut says p, a Grok account (the plugin's, either id), was
// refused with a 402 because its allowance is used up. That rests as out of
// quota, until the window it filled renews (restAfter), not as out of
// credit for half an hour (@justacati on X). Another vendor's 402 is its own.
func grokBalanceOut(p provider.Provider, status int, body []byte) bool {
	if status != http.StatusPaymentRequired || p.Account == nil {
		return false
	}
	switch p.Account.UsageAgent() {
	case "plugin:grok", "plugin:grok-plugin":
		return bytes.Contains(bytes.ToLower(wordsOf(body)), []byte("usage balance exhausted"))
	}
	return false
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

// restrictedSaid says an error is one magpie already put in words as an
// account its vendor restricted: WorkBuddy's 11140 as the built-in
// translates it, or as the plugin does, both ending in
// provider.WBRestrictedHint, ZCode's Start Plan 3012 as the ZCode
// plugin puts it (provider.ZCodeRestrictedHint, plugins#348), and GitHub
// turning a Copilot account away under its terms (provider.CopilotToSHint,
// yidasanqian on X). magpie's own words, which no vendor says, so they
// are read whoever answered.
func restrictedSaid(status int, body []byte) bool {
	return status >= 400 && (fastjson.BodyHas(body, workbuddy.RestrictedHint) || fastjson.BodyHas(body, workbuddy.ZCodeRestrictedHint) || fastjson.BodyHas(body, copilot.ToSHint))
}

// restrictedRefused says p's vendor restricted the account: magpie's words
// for it (restrictedSaid), or WorkBuddy's own answer as it came — its code
// 11140 or its displayMsg's words — from a WorkBuddy account, the
// built-in's or the plugin's. Another vendor's code 11140 is its own, and
// isn't read so.
func restrictedRefused(p provider.Provider, status int, body []byte) bool {
	w := wordsOf(body)
	if restrictedSaid(status, w) {
		return true
	}
	return media.IsWorkBuddy(p) && workbuddy.Restricted(status, w) || googleSuspended(p, status, body) || claudeAccountOff(p, status, body)
}

// claudeOffWords are Anthropic's, and Claude Code's, words for an account
// that can serve nothing more: its organization disabled ("API Error: 400
// {"type":"error","error":{"type":"invalid_request_error","message":"This
// organization has been disabled."}}", Claude Code's errors page; the
// same as a 403 permission_error), the claude.ai account put on hold
// ("Your account is on hold and can't use Claude Code. View details or
// appeal: https://claude.ai/restricted", account_on_hold), and an
// organization that turned off Claude subscription sign-in for Claude
// Code (oauth_org_not_allowed; the API's "OAuth authentication is
// currently not allowed for this organization."), and a flagged account's
// "Your account can't receive replies from Claude right now" (Claude's
// apps show it as 「您的账户暂时无法接收 Claude 的回复」; RiverOnVenus on X
// got 403s in a group with it; the English words are from a user's report,
// not Anthropic's docs). Either apostrophe, or "cannot". None is about the
// model or what was asked: the same request is served by another account.
var claudeOffWords = lazyre.New(`(?i)this organization has been disabled|account is on hold and can(?:'|\x{2019}|no)t use Claude|organization has disabled Claude subscription access|OAuth authentication is currently not allowed for this organization|account can(?:'|\x{2019}|no)t receive (?:replies|responses) from Claude`)

// claudeAccountOff says Anthropic turned p, a Claude subscription account
// or a key on Anthropic's own API, off (claudeOffWords). Read as any
// failure, a disabled account answered 400 and its group stopped there,
// its next members never asked (Ramon317317 on X: a Claude account
// flagged mid-use, and the group didn't move on); now it rests as one its
// vendor restricted, until an appeal, and the request goes on to the
// next member and the provider's other accounts (riskRefused leaves them
// in). A relay's same words are about the relay's own account behind it,
// and its other keys may still answer: read as any failure there.
func claudeAccountOff(p provider.Provider, status int, body []byte) bool {
	if status < 400 || status >= 500 {
		return false
	}
	if a := p.Account; a != nil {
		if a.Agent != "claude" {
			return false
		}
	} else if provider.HostOf(p.Base(provider.Anthropic)) != "api.anthropic.com" {
		return false
	}
	return claudeOffWords.Match(wordsOf(body))
}

// googleToS is Google's 403 PERMISSION_DENIED for a Code Assist account it
// suspended: "This service has been disabled in this account for violation
// of Terms of Service. Please submit an appeal to continue using this
// product." (bestony on Discord, an Antigravity account, 11-06).
var googleToS = lazyre.New(`(?i)disabled in this account for violation of Terms of Service`)

// googleSuspended says Google suspended p, an account signed in to
// Antigravity or Gemini CLI, for its terms (googleToS): the account, not
// the model or the request, until an appeal goes through. Read as any
// failure, it rested a minute, doubling to ten, and was asked again, and
// refused, every ten minutes for good. Another vendor's same words are its
// own, and aren't read so.
func googleSuspended(p provider.Provider, status int, body []byte) bool {
	if status != http.StatusForbidden || !googleSignIn(p) {
		return false
	}
	return googleToS.Match(wordsOf(body))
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

// wbModelStateCode is WorkBuddy's 400 "Invalid request parameters".
// WorkBuddy's own error-code list puts it with 14003 and 1001 as "多与模型
// 侧状态有关" (mostly about the model's state) and says to switch models
// first ("优先切换模型重试", workbuddy.ai/docs/zh/workbuddy/
// From-Beginner-to-Expert-Guide/FAQ, 常见错误码说明).
const wbModelStateCode = 11133

// wbModelState says p, a WorkBuddy account (isWorkBuddy), answered 400 with
// code 11133 (wbModelStateCode), in any envelope WorkBuddy or its plugin
// sends it: the top-level code, data's, error's, or error's internal_code.
// It ended a group at that member with four left, while the same model had
// answered the same session five minutes before (#8096, aEgoist). The
// group's next member is asked, as after any failure another member may
// answer (holdWriter.failed), and nobody rests (restAfterMarked): it is the
// model's moment, not the account's. Another vendor's 400 with the same
// code or words is its own, and still ends the route.
func wbModelState(p provider.Provider, status int, body []byte) bool {
	if status != http.StatusBadRequest || !media.IsWorkBuddy(p) {
		return false
	}
	var v map[string]any
	if json.Unmarshal(body, &v) != nil {
		return false
	}
	codes := []any{v["code"]}
	for _, k := range []string{"data", "error"} {
		if in, ok := v[k].(map[string]any); ok {
			codes = append(codes, in["code"], in["internal_code"])
		}
	}
	for _, c := range codes {
		switch c := c.(type) {
		case float64:
			if c == wbModelStateCode {
				return true
			}
		case string:
			if strings.TrimSpace(c) == strconv.Itoa(wbModelStateCode) {
				return true
			}
		}
	}
	return false
}

// modelMoment is the rest of a failure that is the model's moment, not the
// account's (WorkBuddy's 400 11133, wbModelState, #8096): the account is
// as good as it was, so none is set aside and the failure counts nowhere.
func modelMoment(why string, status int, now time.Time) Rest {
	return Rest{Why: why, Status: status, By: "off", Until: now}
}

// openRouterSharedPool says an OpenRouter free model was refused by the
// provider's shared pool, rather than by OpenRouter's account-wide free tier.
func openRouterSharedPool(body []byte) bool {
	var reply struct {
		Error struct {
			Metadata struct {
				LimitSource string `json:"limit_source"`
			} `json:"metadata"`
		} `json:"error"`
	}
	return json.Unmarshal(body, &reply) == nil && reply.Error.Metadata.LimitSource == "upstream_provider_shared_pool"
}
