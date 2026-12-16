package failwords

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/copilot"
	"github.com/yetone/magpie/internal/provider/workbuddy"
)

// ConcurrentLimit says a 403 or 429 refusal is a cap on requests in flight
// (concurrentWords), not a longer usage window or a spent balance.
func ConcurrentLimit(status int, body []byte) bool {
	if status != http.StatusForbidden && status != http.StatusTooManyRequests {
		return false
	}
	w := URL.ReplaceAll(Of(body), nil)
	return concurrentWords.Match(w) && !Credit.Match(w) && !Broke.Match(w) &&
		!ResetsWhen.Match(w) && !ZhipuResets.Match(w) && !ResetsDated.Match(w) &&
		!concurrentLongWords.Match(w)
}

// MinuteRate says a 429's words name a limit per minute or less
// (minuteWords), and nothing longer or spent beside it: no longer window
// (longWords), no balance spent (Broke). Words in a link don't
// count. A body carrying the quota code insufficient_quota reads here
// too when its words say a rate: SenseNova's token-plan gateway answers
// its throttle with the code beside the type rate_limit_error and the
// message "inference exceeds tpm/rpm limit" over a pool half up — read
// from its body it was out of credit, from the words magpie gave the
// agent a rate limit, and the same text was both the same day (#5006).
// The code is the gateway's throttle code, not its balance: OpenAI's own
// out-of-credit (its message names no rate) reads credit as before.
func MinuteRate(body []byte) bool {
	body = URL.ReplaceAll(body, nil)
	return minuteWords.Match(body) && !longWords.Match(body) && !Broke.Match(body)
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

// DashScopeRate says p is DashScope and its 429 is a rate per minute or
// second (dashScopeTokenRate), not its free allowance or a plan's window.
func DashScopeRate(p provider.Provider, status int, body []byte) bool {
	if status != http.StatusTooManyRequests || !media.DashScope(p) {
		return false
	}
	w := Of(body)
	if fastjson.BodyHas(bytes.ToLower(w), "free allocated quota") || longWords.Match(URL.ReplaceAll(w, nil)) {
		return false
	}
	return dashScopeTokenRate.Match(w)
}

// Grok Build's 402 for a plan's allowance spent says "Grok Build usage
// balance exhausted". Its "balance" reads as money (Credit), but the
// allowance is a window that renews, and the usage card knows when.

// GrokBalanceOut says p, a Grok account (the plugin's, either id), was
// refused with a 402 because its allowance is used up. That rests as out of
// quota, until the window it filled renews (restAfter), not as out of
// credit for half an hour (@justacati on X). Another vendor's 402 is its own.
func GrokBalanceOut(p provider.Provider, status int, body []byte) bool {
	if status != http.StatusPaymentRequired || p.Account == nil {
		return false
	}
	switch p.Account.UsageAgent() {
	case "plugin:grok", "plugin:grok-plugin":
		return bytes.Contains(bytes.ToLower(Of(body)), []byte("usage balance exhausted"))
	}
	return false
}

// RestrictedSaid says an error is one magpie already put in words as an
// account its vendor restricted: WorkBuddy's 11140 as the built-in
// translates it, or as the plugin does, both ending in
// provider.WBRestrictedHint, ZCode's Start Plan 3012 as the ZCode
// plugin puts it (provider.ZCodeRestrictedHint, plugins#348), and GitHub
// turning a Copilot account away under its terms (provider.CopilotToSHint,
// yidasanqian on X). magpie's own words, which no vendor says, so they
// are read whoever answered.
func RestrictedSaid(status int, body []byte) bool {
	return status >= 400 && (fastjson.BodyHas(body, workbuddy.RestrictedHint) || fastjson.BodyHas(body, workbuddy.ZCodeRestrictedHint) || fastjson.BodyHas(body, copilot.ToSHint))
}

// ClaudeOff are Anthropic's, and Claude Code's, words for an account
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
var ClaudeOff = lazyre.New(`(?i)this organization has been disabled|account is on hold and can(?:'|\x{2019}|no)t use Claude|organization has disabled Claude subscription access|OAuth authentication is currently not allowed for this organization|account can(?:'|\x{2019}|no)t receive (?:replies|responses) from Claude`)

// ClaudeAccountOff says Anthropic turned p, a Claude subscription account
// or a key on Anthropic's own API, off (ClaudeOff). Read as any
// failure, a disabled account answered 400 and its group stopped there,
// its next members never asked (Ramon317317 on X: a Claude account
// flagged mid-use, and the group didn't move on); now it rests as one its
// vendor restricted, until an appeal, and the request goes on to the
// next member and the provider's other accounts (riskRefused leaves them
// in). A relay's same words are about the relay's own account behind it,
// and its other keys may still answer: read as any failure there.
func ClaudeAccountOff(p provider.Provider, status int, body []byte) bool {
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
	return ClaudeOff.Match(Of(body))
}

// GoogleToS is Google's 403 PERMISSION_DENIED for a Code Assist account it
// suspended: "This service has been disabled in this account for violation
// of Terms of Service. Please submit an appeal to continue using this
// product." (bestony on Discord, an Antigravity account, 11-06).
var GoogleToS = lazyre.New(`(?i)disabled in this account for violation of Terms of Service`)

// wbModelStateCode is WorkBuddy's 400 "Invalid request parameters".
// WorkBuddy's own error-code list puts it with 14003 and 1001 as "多与模型
// 侧状态有关" (mostly about the model's state) and says to switch models
// first ("优先切换模型重试", workbuddy.ai/docs/zh/workbuddy/
// From-Beginner-to-Expert-Guide/FAQ, 常见错误码说明).
const wbModelStateCode = 11133

// WorkBuddyModelState says p, a WorkBuddy account (isWorkBuddy), answered
// 400 with code 11133 (wbModelStateCode), in any envelope WorkBuddy or
// its plugin sends it: the top-level code, data's, error's, or error's
// internal_code. It ended a group at that member with four left, while
// the same model had answered the same session five minutes before
// (#8096, aEgoist). The group's next member is asked, as after any
// failure another member may answer (holdWriter.failed), and nobody rests
// (restAfterMarked): it is the model's moment, not the account's. Another
// vendor's 400 with the same code or words is its own, and still ends the
// route.
func WorkBuddyModelState(p provider.Provider, status int, body []byte) bool {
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

// OpenRouterSharedPool says an OpenRouter free model was refused by the
// provider's shared pool, rather than by OpenRouter's account-wide free tier.
func OpenRouterSharedPool(body []byte) bool {
	var reply struct {
		Error struct {
			Metadata struct {
				LimitSource string `json:"limit_source"`
			} `json:"metadata"`
		} `json:"error"`
	}
	return json.Unmarshal(body, &reply) == nil && reply.Error.Metadata.LimitSource == "upstream_provider_shared_pool"
}
