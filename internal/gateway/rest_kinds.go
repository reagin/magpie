package gateway

import (
	"bytes"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider/catalog"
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

// creditSoon: an out-of-credit refusal that says it can pass soon, or
// that a smaller request would: OpenRouter's in-flight budget (a 402
// with Retry-After, "a wait-and-retry case", openrouter.ai/docs/
// api-reference/errors), its "requires more credits, or fewer
// max_tokens … can only afford N" (the request's size, not the balance
// spent), and a vendor's "try again in 30 seconds" or "1 分钟后重试".
// These rest creditRest, as before; they don't climb creditLadder.
var creditSoon = lazyre.New(`(?i)openrouter_in_flight_budget|can only afford|fewer max_tokens|(?:try again|retry)(?: after| in)?\s*\d|\d+\s*(?:秒|分钟|小时)[后後]`)

// creditBackoff is the rest of a key (c, no subscription account) out of
// credit, rested by id: the vendor's own time when it names one (a
// Retry-After, a reset in its body or headers), creditRest when it says
// it can pass soon (creditSoon), else the next rung of creditLadder —
// the same rung while the last rest still runs (the lone key asked all
// the same), one up once it has ended. n is the rung, 0 off the ladder.
func creditBackoff(id string, header http.Header, body []byte, now time.Time) (d time.Duration, by string, n int, guessed bool) {
	if w := resetsAt(body, now); w > 0 {
		return min(w, longestMonthly), "resets", 0, false
	}
	if w := resetsNoted(header, now); w > 0 {
		return min(w, longestMonthly), "resets", 0, false
	}
	if retryAfter(header, now) > 0 || creditSoon.Match(wordsOf(body)) {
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

// pointsSpent: AStudio's (iFlytek Astron Studio) 429 for an account
// whose points are spent, "Astron points exhausted" (煮酒 on Discord: on
// DeepSeek, GLM-5.2 and Auto, which spend 通用积分). It names no credit or
// quota, so it read as a rate limit: the account was asked again and
// again, the request held for the provider's patience, and the agent told
// it was rate limited. Points are the account's money, as a wallet's
// balance is (creditWords, brokeWords). Only Astron's words: "points
// exhausted" alone is also a rate limiter's (rate-limiter-flexible counts
// requests as points), which a moment does mend.
const pointsSpent = `\bastron points exhausted\b`

// allowanceSpent: words saying an allowance is used up, in either order
// ("You've used this period's free allowance", "allowance exhausted"),
// for usedUpWords and plannedWords. "Allowance" alone is no refusal: a
// reply's word for what a plan includes.
const allowanceSpent = `(?:used|exhausted|exceeded|reached|spent|run out of)\b[^.]{0,40}\ballowance|\ballowance\b[^.]{0,24}\b(?:used|exhausted|exceeded|reached|spent|run out|depleted)`

var (
	// creditWords: the account or key has no money left.
	creditWords = lazyre.New(`(?i)insufficient.?(balance|credit|fund)|balance|credit|billing|payment|arrear|overdue|suspended|` + pointsSpent + `|余额|欠费|充值|账户.*(不足|停)`)
	// brokeWords: a 429 that says the balance itself is spent, as Zhipu
	// answers a GLM Coding Plan's key at the pay-as-you-go endpoint (1113
	// "余额不足或无可用资源包，请充值") — out of credit, not a rate limit;
	// WorkBuddy's 429 14018 "Credits exhausted. Please visit the link
	// below to purchase add-on packs…" too (Creat.wu on Discord), and
	// OpenAI's 429 credit_balance_exhausted for an organization whose
	// prepaid API credits are spent: its underscores kept "credits
	// exhausted" from matching, so it read as a rate limit and the same
	// key was asked again rather than the next account. AStudio's model
	// gateway (iFlytek) answers 429 "Astron points exhausted" for an
	// account whose points (通用积分, or 星火积分 for Spark) are spent
	// (pointsSpent)
	brokeWords = lazyre.New(`(?i)insufficient.?(balance|credit|fund)|\bcredits? (are )?exhausted\b|credit.?balance.?exhausted|` + pointsSpent + `|余额不足|欠费|请充值`)
	// quotaWords: it has used up what its plan allows for now. The budget's
	// words needn't sit beside each other: LiteLLM's spent key answers 429
	// "Budget has been exceeded! Key=… (sk-…), Current cost: …, Max budget:
	// …" (#5111, wuxiaoqiang12) — its "has been" broke the pair, and read
	// as a plain rate limit the key was asked again every half an hour, the
	// user's quota-rest never read
	usedUpWords = lazyre.New(`(?i)quota|usage.?limit|out of budget|budget.{0,32}(exceeded|exhausted)|limit.?reached|(?:hit|reached) your .*limit|limit.{0,24}resets|exceeded.*(plan|limit)|` + allowanceSpent + `|额度|用量|套餐|上限`)
	// rateWords: a 429 that is a short rate limit — requests or tokens per
	// minute — which usedUpWords took for a used-up plan ("Rate limit
	// exceeded", "reached"): as magpie words an upstream error, with
	// "rate_limit_error" for its type, every such 429 was, and rested a
	// quarter of an hour rather than a minute (#153).
	// "Frequency limit" is the English of 频率 (zoecats on Discord).
	rateWords = lazyre.New(`(?i)rate.?limit|frequency.?limit|too many requests|per.?(second|sec|minute|min)\b|\b[rt]pm\b|频率|太频繁|过于频繁|速率`)
	// concurrentWords: a refusal for too many requests in flight at once,
	// not a plan's usage window spent. Kimi Code answers 403
	// access_terminated_error "You've reached your concurrent request
	// limit. Please wait for your ongoing requests to finish and try
	// again.", whose "reached your … limit" matched usedUpWords and rested
	// the account for quotaRest instead of retrying or failing over as a
	// rate limit does once a request in flight finishes.
	concurrentWords = lazyre.New(`(?i)concurrent.?(?:requests?|calls?|connections?).?limit|concurrency.?limit|too many concurrent|并发(?:请求|数)?(?:过多|过高|超限|达到上限|限制)`)
	// concurrentLongWords: quota or longer-window words beside such a
	// refusal, which make it a plan's window rather than a cap on requests
	// in flight (without plannedWords' "(?:hit|reached) your .*limit",
	// which the concurrency refusals say themselves).
	concurrentLongWords = lazyre.New(`(?i)usage.?limit|limit.{0,24}resets|per.?(hour|day|week|month)|\bhours?\b|hourly|daily|weekly|monthly|\b[rt]p[dh]\b|quota|allowance|额度|用量|套餐|限额已用完|小时|每天|每日|每周|每月`)
	// plannedWords: a 429 that says the plan's own allowance is used, rate
	// words or not — a day's free requests, say, or a sub2api key's own
	// 5-hour, day or 7-day limit ("api key 7天限额已用完", sent as
	// rate_limit_exceeded). 使用上限 is "usage limit" in Chinese: Zhipu's
	// 1308 and 1310 say "已达到 5 小时的使用上限", "已达到每周/每月使用上限"
	// under rate_limit_error (#3013).
	// An allowance said used up is one too (allowanceSpent): Token
	// Harbor's free model answers 429 "You've used this period's free
	// allowance. Your next rolling 7-day period starts on 8 Dec 2026 at
	// 12:56 UTC." (Boss_Xiaoyin on X), which named no quota and read as a
	// minute's rate limit, the key asked again every minute for a week.
	plannedWords = lazyre.New(`(?i)quota|usage.?limit|(?:hit|reached) your .*limit|limit.{0,24}resets|per.?(day|week|month)|daily|weekly|monthly|` + allowanceSpent + `|额度|用量|使用上限|套餐|限额已用完`)
	// minuteWords: a 429 that names a window of a minute or less, or the
	// rate itself — tokens or requests per minute, TPM, RPM — which some
	// vendors call a quota all the same: Gemini's "You exceeded your
	// current quota … quotaId GenerateContentPaidTierInputTokensPerModel
	// PerMinute … Please retry in 33s", Vertex's "Quota exceeded for
	// …requests_per_minute_per_project…", Azure's "exceeded token rate
	// limit". Read as a used-up plan, each rested the quarter of an hour
	// of a quota that says nothing of when, with balance left
	// (monater.114514 on Discord). A longer window named beside it
	// (longWords) is still the plan's.
	minuteWords = lazyre.New(`(?i)per.?(second|minute)|per.?(sec|min)\b|\b[rt]p[ms]\b|(token|call|request) rate limit|每分钟|每秒`)
	// longWords: a window longer than a minute, or a plan's own limit,
	// named in a 429 — what minuteWords' rate limit is not.
	longWords = lazyre.New(`(?i)usage.?limit|(?:hit|reached) your .*limit|limit.{0,24}resets|per.?(hour|day|week|month)|\bhours?\b|hourly|daily|weekly|monthly|\b[rt]p[dh]\b|额度已用|用量|套餐|限额已用完|小时|每天|每日|每周|每月`)
	// urlWords: a link in an error, whose words are its path, not what the
	// vendor said: Azure's rate limit points to aka.ms/oai/quotaincrease
	urlWords = lazyre.New(`https?://\S+`)
	// resetsWords: Claude Code's "usage limit reached|<when it resets>".
	resetsWords = lazyre.New(`(?i)limit reached\|(\d{10})\b`)
	// resetsWhen: a 429 that says in words when the account is back, as
	// WorkBuddy's do in both its builds (#1669): "将在 2026-10-11 20:16:02
	// UTC+8重置", "your usage will reset at 2026-10-11 12:37:53 UTC+8, ...".
	// Volcengine Ark's monthly one writes its time as Go prints one, the
	// offset as four digits and the zone's name after it (#3251 CNife,
	// #3276 wyx1818): "It will reset at 2026-10-25 23:59:59 +0800 CST.";
	// the offset is read, the name (CST is more than one zone) isn't.
	// Only the reset phrasing right beside a whole date and time with its
	// offset is read, and the offset must be followed by what follows it
	// there (重置, or a comma or full stop), so a refusal cut short after
	// "UTC", "UTC+" or Ark's "+0800" isn't read as UTC: another vendor's
	// date in passing ("deprecated on …"), or one with no offset, is not a
	// reset time. The offset may sit in brackets, as WorkBuddy's China
	// build writes it since November (taoxiaoxin on Discord: "将在
	// 2026-11-06 17:13:04 (UTC+8) 重置"): unread, the refusal rested the
	// whole account a quarter of an hour as out of quota.
	resetsWhen = lazyre.New(`(?i)(?:\bresets? at|将在|将于)\s*(\d{4})-(\d{1,2})-(\d{1,2})[ T](\d{1,2}):(\d{2}):(\d{2})\s*[(（]?\s*(?:(?:UTC|GMT)([+-])(\d{1,2})(?::?(\d{2}))?|([+-])(\d{2})(\d{2}) (?-i:[A-Z]{2,5}))\s*[)）]?(?:\s*(?:重置|[,.;，。；]))`)
	// resetsDated: a refusal that writes when it is back as a date and a
	// time of day in UTC, the date in words or as digits: Token Harbor's
	// "Your next rolling 7-day period starts on 8 Dec 2026 at 12:56 UTC"
	// (Boss_Xiaoyin on X), "resets on December 8, 2026 at 12:56 UTC",
	// "renews on 2026-12-08 12:56 UTC". Only beside a word for coming
	// back (resets, renews, refreshes, or a period, window, allowance,
	// quota, limit or cycle that starts or begins), and only with UTC,
	// GMT or Z after the time, with or without an offset after it: a date
	// in passing, or a time with no zone, is no reset (resetsWhen). Like
	// resetsWhen, the zone must be followed by something (a full stop, a
	// quote), so a refusal cut short after "UTC" or in "UTC+8" is not read
	// as UTC.
	resetsDated = lazyre.New(`(?i)\b(?:resets?|renews?|refresh(?:es)?|(?:period|window|allowance|quota|limit|cycle)\s+(?:starts?|begins?))\s+(?:on|at)\s+(?:(?:mon|tue|wed|thu|fri|sat|sun)[a-z]*\.?,?\s+)?(?:(\d{1,2})\s+([a-z]{3,9})\.?,?\s+(\d{4})|([a-z]{3,9})\.?\s+(\d{1,2})(?:st|nd|rd|th)?,?\s+(\d{4})|(\d{4})-(\d{1,2})-(\d{1,2}))(?:\s*,?\s*at\s+|\s*,\s*|\s+|T)(\d{1,2}):(\d{2})(?::(\d{2}))?\s*(?:UTC|GMT|Z)\b(?:\s*([+-])(\d{1,2})(?::?(\d{2}))?)?[^\w+\-:]`)
	// monthlyWords: a refusal that says the allowance it used up is a
	// month's, as Ark's does ("You have exceeded the monthly usage quota")
	// and Zhipu's 1310 ("Weekly/Monthly Limit Exhausted"): the reset time
	// it writes can honestly be weeks off (longestSaid).
	monthlyWords = lazyre.New(`(?i)\bmonthly\b|月度|每月|本月`)
	// otherModels: a refusal that says the account's other models still
	// answer ("切换其他模型", "switch to the other models"): its limit is
	// the model's, and the model alone rests
	claudeFamilyWords = lazyre.New(`(?:hit|reached) your ([a-z][a-z0-9.]*) limit`)
	otherModels       = lazyre.New(`(?i)switch(?:ing)? to (?:the )?other models?|切换(?:到)?其他模型`)
	// paidModelOffered: a refusal of a free model's allowance that points
	// to the paid one on the same key: Token Harbor's "Use the paid model
	// 'deepseek-v4.1-flash' to keep going" (Boss_Xiaoyin on X). The free
	// model's allowance is spent, not the key: the free model alone rests.
	paidModelOffered = lazyre.New(`(?i)\b(?:use|switch to|try) (?:the|a) paid model\b`)
	// words of a window that counts every model of a Claude account
	claudeWindowWords = lazyre.New(`5.?hour|five.?hour|session|weekly|7.?day|seven.?day|usage limit|your limit|organization|overage|extra usage`)
	// modelCooling is a relay that pools credentials per model saying
	// those of the requested model cooled down: CLIProxyAPI's 429
	// model_cooldown, "All credentials for model model-a are cooling down
	// via provider upstream" (#3039, Welkon's relay), or OmniRoute's "All
	// credentials for the requested model are cooling down"
	modelCooling = lazyre.New(`(?i)credentials for (?:the requested )?model .{0,200}?cooling down`)
	// clineFreeLimit: Cline's refusal of a free model whose day's allowance
	// is used up, 429 "Daily free limit reached on model deepseek/deepseek-
	// v4-flash. Try again in 23h 59m", as its own clients read it (cline/
	// cline sdk/packages/llms/src/providers/errors.ts,
	// isClineFreeModelLimitMessage, which tells the user to pick another
	// model): the limit is that model's, and the model alone rests
	// (#1398, wuasakura)
	clineFreeLimit = lazyre.New(`(?i)free limit reached on model`)
	// tryAgainIn: how long Cline's free-model refusal says until it is
	// back ("Try again in 23h 59m"), in the units resetsInWords reads
	tryAgainIn = lazyre.New(`(?i)\btry again in (?:(\d+)\s*d(?:ays?)?\b\s*)?(?:(\d+)\s*h(?:ours?|rs?)?\b\s*)?(?:(\d+)\s*m(?:in(?:utes?|s)?)?\b)?`)
	// quotaCodes: a vendor's own code for a used-up allowance, which alone
	// makes a server error (5xx) one over the quota: Claude Code's resets
	// line, the ChatGPT backend's usage_limit_reached, Google's
	// RESOURCE_EXHAUSTED. A 5xx's words don't: a relay's 500 "当前模型 …
	// 负载已经达到上限，请稍后重试" is its load's limit, not the plan's (#1418).
	quotaCodes = lazyre.New(`(?i)limit reached\|\d{10}\b|usage_limit_reached|RESOURCE_EXHAUSTED`)
	// demandWords: a vendor saying it is too busy for anyone just now, in
	// whatever words and under whatever status: AutoClaw's 403 "We're
	// experiencing high demand right now. Please try again shortly, or
	// upgrade to a monthly subscription for priority access." (煮酒 on
	// Discord, 12-07), a model "at capacity", a server "busy" or
	// "overloaded", 服务器繁忙, 负载过高. Its moment passes; the account
	// isn't out of anything (demanded). Antigravity's "exhausted your
	// capacity on this model" is its quota, so capacity alone isn't one.
	demandWords = lazyre.New(`(?i)high demand|(?:heavy|high|unusually high|increased) (?:load|traffic|volume)|experiencing (?:high|heavy|unusually high|increased) (?:demand|load|traffic|volume)|(?:at|over) capacity|capacity (?:issues?|constraints?)|(?:servers?|service|system|model) (?:is |are )?(?:currently |temporarily )?(?:busy|overloaded)|\boverloaded\b|try again shortly|服务器?(?:繁忙|忙碌)|系统繁忙|负载(?:过高|较高|已满)|访问(?:量|人数)?过(?:多|大)`)
	// spentSaidWords say an account is out of what it pays for: its balance
	// (brokeWords) or its allowance used up, which a moment doesn't mend,
	// busy words beside them or not
	spentSaidWords = lazyre.New(`(?i)quota|usage.?limit|limit.?reached|(?:hit|reached) your .*limit|limit.{0,24}resets|out of budget|budget.{0,32}(exceeded|exhausted)|` + allowanceSpent + `|额度|用量|套餐|限额|使用上限`)
	// cutWords: a plugin's own error for the turn its upstream's stream
	// died mid-call: the model wrote its tool call as text, the text
	// stopped before the call was whole, and the plugin ends the turn as a
	// failure "the gateway can retry or fail over" — its words, shared by
	// the plugins that read text-form calls (magpie-community/plugins#38,
	// packages/trae and packages/qoder's CUT_SHORT; #2873). The Qoder
	// plugin's NAMELESS is one too: qfmodel began a native tool call and
	// never named it, twice, before anything of the reply was given — the
	// model's glitch, not the account's, and asked again it mostly answers
	// (magpie-community/plugins#579)
	cutWords = lazyre.New(`(?i)tool call, written as text, was cut short|native tool call has no name; it is not sent on as a tool`)
)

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

// reloopedError is a try's error once its reasoning was found stuck in a
// loop before it said anything, and it was let go for the request to ask
// again (#2436).
const reloopedError = "the model's reasoning was stuck in a loop before it said anything; asked again"

// proxyDown is the error Go gives when the proxy itself can't be reached,
// over HTTP (proxyconnect) or SOCKS (socks connect).
var proxyDown = lazyre.New(`proxyconnect |socks connect `)

// recordWords are Go's TLS words for a stream a box between mangled: a
// record that fails its MAC, or a header that is no record's. The connection
// is dead, and the vendor never read a request it could answer. netproxy's
// recordError reads the same words from an error to speak HTTP/1.1 to the
// host after one.
//
// A plugin's fetch says the same in Bun's words: from Bun 1.4.4 any TLS
// error on a connection, a record mangled mid-reply as much as a server
// that doesn't speak TLS, is "EPROTO: The TLS handshake failed. Does the
// server speak TLS on this port?", where 1.4.3 said ECONNRESET. A Devin
// reply broken off so (buaoye on Discord) rested the account as its own
// failure. Node says EPROTO for a TLS record error too; Go never does, so
// recordError needs no such word.
var recordWords = lazyre.New(`bad record MAC|received record with version|oversized record received|\bEPROTO\b`)

// wordsOf is catalog.Words: an error body as its words are matched, with
// the strings of a JSON body that escapes what isn't ASCII decoded (#1669),
// and without what a plugin adds of its own (pluginGloss).
func wordsOf(body []byte) []byte {
	w := catalog.Words(body)
	if bytes.Contains(w, pluginGloss) {
		w = bytes.ReplaceAll(w, pluginGloss, nil)
	}
	return w
}

// pluginGloss is what the AutoClaw plugin says of its own after AutoClaw's
// words, in a 401 or 403 whose sign-in it found good on the wallets route
// (magpie-community/plugins packages/autoclaw, keptRefusal): how it
// checked, not why AutoClaw refused. Its "credits" read as the account
// out of credit (creditWords) whatever AutoClaw had said: "We're
// experiencing high demand right now" rested each of 煮酒's three accounts
// half an hour "until someone tops it up", 4,618 credits left (Discord,
// 12-07). The words are matched without it; the error is shown whole.
var pluginGloss = []byte("while the credits route takes the same sign-in, so the account is not signed out")

// carriedStatus is the status an error a reply carried under a success
// status stands for: an `error` event, or a `{"error":{…}}` body, sent
// with HTTP 200, is read as streamStatus reads an error in a stream, so
// it fails as the same error would with its real status. Read as the
// 200 it came with, OpenAI's "Rate limit reached for gpt-6.1-sol … on
// tokens per min (TPM) … Please try again in 6ms." held usedUpWords'
// "limit reached" and rested the account as out of quota (monater on
// Discord), where its 429 is a minute's rate limit. The status the error
// object names for itself comes first (#4855: a plugin's in-stream frame
// is the only place its runtime can say one); words streamStatus doesn't
// know (its 502) keep the 200, and read as before; any other status is
// the reply's own.
func carriedStatus(status int, body []byte) int {
	if status < 200 || status >= 400 {
		return status
	}
	if said := namedStatus(body); said != 0 {
		return said
	}
	if said := streamStatus(string(wordsOf(body))); said != http.StatusBadGateway {
		return said
	}
	return status
}
