package failwords

import (
	"bytes"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// CreditSoon: an out-of-credit refusal that says it can pass soon, or
// that a smaller request would: OpenRouter's in-flight budget (a 402
// with Retry-After, "a wait-and-retry case", openrouter.ai/docs/
// api-reference/errors), its "requires more credits, or fewer
// max_tokens … can only afford N" (the request's size, not the balance
// spent), and a vendor's "try again in 30 seconds" or "1 分钟后重试".
// These rest creditRest, as before; they don't climb creditLadder.
var CreditSoon = lazyre.New(`(?i)openrouter_in_flight_budget|can only afford|fewer max_tokens|(?:try again|retry)(?: after| in)?\s*\d|\d+\s*(?:秒|分钟|小时)[后後]`)

// PointsSpent: AStudio's (iFlytek Astron Studio) 429 for an account
// whose points are spent, "Astron points exhausted" (煮酒 on Discord: on
// DeepSeek, GLM-5.2 and Auto, which spend 通用积分). It names no credit or
// quota, so it read as a rate limit: the account was asked again and
// again, the request held for the provider's patience, and the agent told
// it was rate limited. Points are the account's money, as a wallet's
// balance is (Credit, Broke). Only Astron's words: "points
// exhausted" alone is also a rate limiter's (rate-limiter-flexible counts
// requests as points), which a moment does mend.
const PointsSpent = `\bastron points exhausted\b`

// allowanceSpent: words saying an allowance is used up, in either order
// ("You've used this period's free allowance", "allowance exhausted"),
// for UsedUp and Planned. "Allowance" alone is no refusal: a
// reply's word for what a plan includes.
const allowanceSpent = `(?:used|exhausted|exceeded|reached|spent|run out of)\b[^.]{0,40}\ballowance|\ballowance\b[^.]{0,24}\b(?:used|exhausted|exceeded|reached|spent|run out|depleted)`

var (
	// Credit: the account or key has no money left.
	Credit = lazyre.New(`(?i)insufficient.?(balance|credit|fund)|balance|credit|billing|payment|arrear|overdue|suspended|` + PointsSpent + `|余额|欠费|充值|账户.*(不足|停)`)
	// Broke: a 429 that says the balance itself is spent, as Zhipu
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
	// (PointsSpent)
	Broke = lazyre.New(`(?i)insufficient.?(balance|credit|fund)|\bcredits? (are )?exhausted\b|credit.?balance.?exhausted|` + PointsSpent + `|余额不足|欠费|请充值`)
	// quotaWords: it has used up what its plan allows for now. The budget's
	// words needn't sit beside each other: LiteLLM's spent key answers 429
	// "Budget has been exceeded! Key=… (sk-…), Current cost: …, Max budget:
	// …" (#5111, wuxiaoqiang12) — its "has been" broke the pair, and read
	// as a plain rate limit the key was asked again every half an hour, the
	// user's quota-rest never read
	UsedUp = lazyre.New(`(?i)quota|usage.?limit|out of budget|budget.{0,32}(exceeded|exhausted)|limit.?reached|(?:hit|reached) your .*limit|limit.{0,24}resets|exceeded.*(plan|limit)|` + allowanceSpent + `|额度|用量|套餐|上限`)
	// Rate: a 429 that is a short rate limit — requests or tokens per
	// minute — which UsedUp took for a used-up plan ("Rate limit
	// exceeded", "reached"): as magpie words an upstream error, with
	// "rate_limit_error" for its type, every such 429 was, and rested a
	// quarter of an hour rather than a minute (#153).
	// "Frequency limit" is the English of 频率 (zoecats on Discord).
	Rate = lazyre.New(`(?i)rate.?limit|frequency.?limit|too many requests|per.?(second|sec|minute|min)\b|\b[rt]pm\b|频率|太频繁|过于频繁|速率`)
	// concurrentWords: a refusal for too many requests in flight at once,
	// not a plan's usage window spent. Kimi Code answers 403
	// access_terminated_error "You've reached your concurrent request
	// limit. Please wait for your ongoing requests to finish and try
	// again.", whose "reached your … limit" matched UsedUp and rested
	// the account for quotaRest instead of retrying or failing over as a
	// rate limit does once a request in flight finishes.
	concurrentWords = lazyre.New(`(?i)concurrent.?(?:requests?|calls?|connections?).?limit|concurrency.?limit|too many concurrent|并发(?:请求|数)?(?:过多|过高|超限|达到上限|限制)`)
	// concurrentLongWords: quota or longer-window words beside such a
	// refusal, which make it a plan's window rather than a cap on requests
	// in flight (without Planned' "(?:hit|reached) your .*limit",
	// which the concurrency refusals say themselves).
	concurrentLongWords = lazyre.New(`(?i)usage.?limit|limit.{0,24}resets|per.?(hour|day|week|month)|\bhours?\b|hourly|daily|weekly|monthly|\b[rt]p[dh]\b|quota|allowance|额度|用量|套餐|限额已用完|小时|每天|每日|每周|每月`)
	// Planned: a 429 that says the plan's own allowance is used, rate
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
	Planned = lazyre.New(`(?i)quota|usage.?limit|(?:hit|reached) your .*limit|limit.{0,24}resets|per.?(day|week|month)|daily|weekly|monthly|` + allowanceSpent + `|额度|用量|使用上限|套餐|限额已用完`)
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
	// URL: a link in an error, whose words are its path, not what the
	// vendor said: Azure's rate limit points to aka.ms/oai/quotaincrease
	URL = lazyre.New(`https?://\S+`)
	// resetsWords: Claude Code's "usage limit reached|<when it resets>".
	resetsWords = lazyre.New(`(?i)limit reached\|(\d{10})\b`)
	// ResetsWhen: a 429 that says in words when the account is back, as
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
	ResetsWhen = lazyre.New(`(?i)(?:\bresets? at|将在|将于)\s*(\d{4})-(\d{1,2})-(\d{1,2})[ T](\d{1,2}):(\d{2}):(\d{2})\s*[(（]?\s*(?:(?:UTC|GMT)([+-])(\d{1,2})(?::?(\d{2}))?|([+-])(\d{2})(\d{2}) (?-i:[A-Z]{2,5}))\s*[)）]?(?:\s*(?:重置|[,.;，。；]))`)
	// ResetsDated: a refusal that writes when it is back as a date and a
	// time of day in UTC, the date in words or as digits: Token Harbor's
	// "Your next rolling 7-day period starts on 8 Dec 2026 at 12:56 UTC"
	// (Boss_Xiaoyin on X), "resets on December 8, 2026 at 12:56 UTC",
	// "renews on 2026-12-08 12:56 UTC". Only beside a word for coming
	// back (resets, renews, refreshes, or a period, window, allowance,
	// quota, limit or cycle that starts or begins), and only with UTC,
	// GMT or Z after the time, with or without an offset after it: a date
	// in passing, or a time with no zone, is no reset (ResetsWhen). Like
	// ResetsWhen, the zone must be followed by something (a full stop, a
	// quote), so a refusal cut short after "UTC" or in "UTC+8" is not read
	// as UTC.
	ResetsDated = lazyre.New(`(?i)\b(?:resets?|renews?|refresh(?:es)?|(?:period|window|allowance|quota|limit|cycle)\s+(?:starts?|begins?))\s+(?:on|at)\s+(?:(?:mon|tue|wed|thu|fri|sat|sun)[a-z]*\.?,?\s+)?(?:(\d{1,2})\s+([a-z]{3,9})\.?,?\s+(\d{4})|([a-z]{3,9})\.?\s+(\d{1,2})(?:st|nd|rd|th)?,?\s+(\d{4})|(\d{4})-(\d{1,2})-(\d{1,2}))(?:\s*,?\s*at\s+|\s*,\s*|\s+|T)(\d{1,2}):(\d{2})(?::(\d{2}))?\s*(?:UTC|GMT|Z)\b(?:\s*([+-])(\d{1,2})(?::?(\d{2}))?)?[^\w+\-:]`)
	// Monthly: a refusal that says the allowance it used up is a
	// month's, as Ark's does ("You have exceeded the monthly usage quota")
	// and Zhipu's 1310 ("Weekly/Monthly Limit Exhausted"): the reset time
	// it writes can honestly be weeks off (longestSaid).
	Monthly = lazyre.New(`(?i)\bmonthly\b|月度|每月|本月`)
	// OtherModels: a refusal that says the account's other models still
	// answer ("切换其他模型", "switch to the other models"): its limit is
	// the model's, and the model alone rests
	ClaudeFamily = lazyre.New(`(?:hit|reached) your ([a-z][a-z0-9.]*) limit`)
	OtherModels  = lazyre.New(`(?i)switch(?:ing)? to (?:the )?other models?|切换(?:到)?其他模型`)
	// PaidModelOffered: a refusal of a free model's allowance that points
	// to the paid one on the same key: Token Harbor's "Use the paid model
	// 'deepseek-v4.1-flash' to keep going" (Boss_Xiaoyin on X). The free
	// model's allowance is spent, not the key: the free model alone rests.
	PaidModelOffered = lazyre.New(`(?i)\b(?:use|switch to|try) (?:the|a) paid model\b`)
	// words of a window that counts every model of a Claude account
	ClaudeWindow = lazyre.New(`5.?hour|five.?hour|session|weekly|7.?day|seven.?day|usage limit|your limit|organization|overage|extra usage`)
	// ModelCooling is a relay that pools credentials per model saying
	// those of the requested model cooled down: CLIProxyAPI's 429
	// model_cooldown, "All credentials for model model-a are cooling down
	// via provider upstream" (#3039, Welkon's relay), or OmniRoute's "All
	// credentials for the requested model are cooling down"
	ModelCooling = lazyre.New(`(?i)credentials for (?:the requested )?model .{0,200}?cooling down`)
	// ClineFreeLimit: Cline's refusal of a free model whose day's allowance
	// is used up, 429 "Daily free limit reached on model deepseek/deepseek-
	// v4-flash. Try again in 23h 59m", as its own clients read it (cline/
	// cline sdk/packages/llms/src/providers/errors.ts,
	// isClineFreeModelLimitMessage, which tells the user to pick another
	// model): the limit is that model's, and the model alone rests
	// (#1398, wuasakura)
	ClineFreeLimit = lazyre.New(`(?i)free limit reached on model`)
	// TryAgainIn: how long Cline's free-model refusal says until it is
	// back ("Try again in 23h 59m"), in the units resetsInWords reads
	TryAgainIn = lazyre.New(`(?i)\btry again in (?:(\d+)\s*d(?:ays?)?\b\s*)?(?:(\d+)\s*h(?:ours?|rs?)?\b\s*)?(?:(\d+)\s*m(?:in(?:utes?|s)?)?\b)?`)
	// QuotaCodes: a vendor's own code for a used-up allowance, which alone
	// makes a server error (5xx) one over the quota: Claude Code's resets
	// line, the ChatGPT backend's usage_limit_reached, Google's
	// RESOURCE_EXHAUSTED. A 5xx's words don't: a relay's 500 "当前模型 …
	// 负载已经达到上限，请稍后重试" is its load's limit, not the plan's (#1418).
	QuotaCodes = lazyre.New(`(?i)limit reached\|\d{10}\b|usage_limit_reached|RESOURCE_EXHAUSTED`)
	// Demand: a vendor saying it is too busy for anyone just now, in
	// whatever words and under whatever status: AutoClaw's 403 "We're
	// experiencing high demand right now. Please try again shortly, or
	// upgrade to a monthly subscription for priority access." (煮酒 on
	// Discord, 12-07), a model "at capacity", a server "busy" or
	// "overloaded", 服务器繁忙, 负载过高. Its moment passes; the account
	// isn't out of anything (demanded). Antigravity's "exhausted your
	// capacity on this model" is its quota, so capacity alone isn't one.
	Demand = lazyre.New(`(?i)high demand|(?:heavy|high|unusually high|increased) (?:load|traffic|volume)|experiencing (?:high|heavy|unusually high|increased) (?:demand|load|traffic|volume)|(?:at|over) capacity|capacity (?:issues?|constraints?)|(?:servers?|service|system|model) (?:is |are )?(?:currently |temporarily )?(?:busy|overloaded)|\boverloaded\b|try again shortly|服务器?(?:繁忙|忙碌)|系统繁忙|负载(?:过高|较高|已满)|访问(?:量|人数)?过(?:多|大)`)
	// SpentSaid say an account is out of what it pays for: its balance
	// (Broke) or its allowance used up, which a moment doesn't mend,
	// busy words beside them or not
	SpentSaid = lazyre.New(`(?i)quota|usage.?limit|limit.?reached|(?:hit|reached) your .*limit|limit.{0,24}resets|out of budget|budget.{0,32}(exceeded|exhausted)|` + allowanceSpent + `|额度|用量|套餐|限额|使用上限`)
	// Cut: a plugin's own error for the turn its upstream's stream
	// died mid-call: the model wrote its tool call as text, the text
	// stopped before the call was whole, and the plugin ends the turn as a
	// failure "the gateway can retry or fail over" — its words, shared by
	// the plugins that read text-form calls (magpie-community/plugins#38,
	// packages/trae and packages/qoder's CUT_SHORT; #2873). The Qoder
	// plugin's NAMELESS is one too: qfmodel began a native tool call and
	// never named it, twice, before anything of the reply was given — the
	// model's glitch, not the account's, and asked again it mostly answers
	// (magpie-community/plugins#579)
	Cut = lazyre.New(`(?i)tool call, written as text, was cut short|native tool call has no name; it is not sent on as a tool`)
)

// ProxyDown is the error Go gives when the proxy itself can't be reached,
// over HTTP (proxyconnect) or SOCKS (socks connect).
var ProxyDown = lazyre.New(`proxyconnect |socks connect `)

// RecordWords are Go's TLS words for a stream a box between mangled: a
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
var RecordWords = lazyre.New(`bad record MAC|received record with version|oversized record received|\bEPROTO\b`)

// Of is catalog.Words: an error body as its words are matched, with
// the strings of a JSON body that escapes what isn't ASCII decoded (#1669),
// and without what a plugin adds of its own (pluginGloss).
func Of(body []byte) []byte {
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
// out of credit (Credit) whatever AutoClaw had said: "We're
// experiencing high demand right now" rested each of 煮酒's three accounts
// half an hour "until someone tops it up", 4,618 credits left (Discord,
// 12-07). The words are matched without it; the error is shown whole.
var pluginGloss = []byte("while the credits route takes the same sign-in, so the account is not signed out")
