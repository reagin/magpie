package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/opencode"
)

// deepSeekAmount is one currency of a DeepSeek account: its total, and
// the granted (赠送) and topped-up (充值) amounts it is made of, when the
// reply tells them.
type deepSeekAmount struct {
	code                   string
	total, granted, topped float64
	split                  bool
}

// deepSeekAmounts: {"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"110.00","granted_balance":"10.00","topped_up_balance":"100.00"}]}
func deepSeekAmounts(b []byte) ([]deepSeekAmount, error) {
	var r struct {
		Infos []struct {
			Currency string `json:"currency"`
			Total    any    `json:"total_balance"`
			Granted  any    `json:"granted_balance"`
			Topped   any    `json:"topped_up_balance"`
		} `json:"balance_infos"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	var amts []deepSeekAmount
	for _, in := range r.Infos {
		v, ok := number(in.Total)
		if !ok {
			continue
		}
		a := deepSeekAmount{code: strings.ToUpper(in.Currency), total: v}
		g, gok := number(in.Granted)
		t, tok := number(in.Topped)
		if gok && tok {
			a.granted, a.topped, a.split = g, t, true
		}
		amts = append(amts, a)
	}
	if len(amts) == 0 {
		return nil, errors.New("no balance in the reply")
	}
	// DeepSeek lists an account's currencies (CNY, USD) in an order that
	// changes from one read to the next (gakki on Discord), so they are
	// put in one of magpie's own: a currency with money left first, then
	// by its code. The first is the one the trend follows and an alert
	// reads (balanceSeries, BalanceNumber), so it mustn't swap places
	// between reads either.
	slices.SortStableFunc(amts, func(a, b deepSeekAmount) int {
		if (a.total > 0) != (b.total > 0) {
			if a.total > 0 {
				return -1
			}
			return 1
		}
		return strings.Compare(a.code, b.code)
	})
	return amts, nil
}

func readDeepSeek(b []byte) (string, error) {
	amts, err := deepSeekAmounts(b)
	if err != nil {
		return "", err
	}
	parts := make([]string, len(amts))
	for i, a := range amts {
		parts[i] = money(currencySign(a.code), a.total)
	}
	return strings.Join(parts, " · "), nil
}

// readXiaomiBalance reads a pay-as-you-go MiMo account's balance:
//
//	{"balance_infos":[{"currency":"CNY","total_available":"500.50"}]}
func readXiaomiBalance(b []byte) (string, error) {
	var r struct {
		Infos []struct {
			Currency string `json:"currency"`
			Total    any    `json:"total_available"`
		} `json:"balance_infos"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", err
	}
	parts := make([]string, 0, len(r.Infos))
	for _, in := range r.Infos {
		total, ok := number(in.Total)
		if !ok {
			continue
		}
		parts = append(parts, money(currencySign(in.Currency), total))
	}
	if len(parts) == 0 {
		return "", errors.New("no balance in the reply")
	}
	return strings.Join(parts, " · "), nil
}

// readDeepSeekSplit is what each currency's balance is made of: the
// granted credit apart from the money topped up (wwcraft_ on Discord),
// for a currency that has some granted. One with none granted is all
// topped up, its total already that, so it adds nothing.
func readDeepSeekSplit(b []byte) []BalancePart {
	amts, err := deepSeekAmounts(b)
	if err != nil {
		return nil
	}
	var out []BalancePart
	for _, a := range amts {
		if !a.split || a.granted == 0 {
			continue
		}
		sign := currencySign(a.code)
		out = append(out, BalancePart{Label: SplitGranted, Text: money(sign, a.granted)}, BalancePart{Label: SplitTopUp, Text: money(sign, a.topped)})
	}
	return out
}

// readMoonshot: {"code":0,"data":{"available_balance":49.58,…},"status":true}
func readMoonshot(sign string) func([]byte) (string, error) {
	return func(b []byte) (string, error) {
		var r struct {
			Data struct {
				Available any `json:"available_balance"`
			} `json:"data"`
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return "", err
		}
		v, ok := number(r.Data.Available)
		if !ok {
			return "", errors.New("no balance in the reply")
		}
		return money(sign, v), nil
	}
}

// readOpenRouter: {"data":{"total_credits":20,"total_usage":3.5}}, in dollars.
func readOpenRouter(b []byte) (string, error) {
	var r struct {
		Data struct {
			Credits any `json:"total_credits"`
			Usage   any `json:"total_usage"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", err
	}
	credits, ok := number(r.Data.Credits)
	if !ok {
		return "", errors.New("no credits in the reply")
	}
	used, _ := number(r.Data.Usage)
	return money("$", credits-used), nil
}

// OpenRouter's account credits, and the asking key's own reads (its
// limits, and the free models' requests a day) at /key, with the same key.
const (
	openRouterCredits = "https://openrouter.ai/api/v1/credits"
	openRouterKey     = "https://openrouter.ai/api/v1/key"
)

// readOpenRouterFreeDaily reads the free models' requests a day from
// OpenRouter's /key (leon38998 on Discord, #4599):
// {"data":{…,"free_model_daily_requests":{"used":12,"limit":50,
// "remaining":38}}}, "requests recorded so far in the current UTC day",
// "allowed per UTC day" (openrouter.ai/docs/api_reference/limits). 50 a
// day before 10 credits are bought, 1000 after; the requests are those to
// a model whose id ends in ":free". It is a window of its own, in
// requests, beside the dollar balance, starting again at 00:00 UTC. Used
// may pass the limit (the docs' own example has 1004 of 1000): the count
// is told as it is, the share held at 100%. Its numbers may come as
// strings. No field, or a limit that isn't one, is no window: unknown,
// never zero. Using it up stops the free models only, so it is Aside.
func readOpenRouterFreeDaily(b []byte, now time.Time) (QuotaWindow, bool) {
	var r struct {
		Data struct {
			Free *struct {
				Used      any `json:"used"`
				Limit     any `json:"limit"`
				Remaining any `json:"remaining"`
			} `json:"free_model_daily_requests"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &r) != nil || r.Data.Free == nil {
		return QuotaWindow{}, false
	}
	limit, ok := number(r.Data.Free.Limit)
	if !ok || limit <= 0 || math.IsInf(limit, 0) || math.IsNaN(limit) {
		return QuotaWindow{}, false
	}
	used, ok := number(r.Data.Free.Used)
	if !ok {
		left, ok := number(r.Data.Free.Remaining)
		if !ok {
			return QuotaWindow{}, false
		}
		used = limit - left
	}
	used = max(0, used)
	reset := now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	return QuotaWindow{
		Name:     "Free models",
		Span:     24 * time.Hour,
		Used:     min(100, used/limit*100),
		Amount:   used,
		Limit:    limit,
		Unit:     "requests",
		ResetsAt: &reset,
		Aside:    true,
	}, true
}

// vercelCredits is Vercel AI Gateway's /v1/credits, asked with the key as
// Bearer (vercel.com/docs/ai-gateway/sdks-and-apis/rest-api, Credits;
// leon38998 on Discord): {"balance":"95.50","token_pass":{"remaining":
// "12.34","resets_at":"2026-12-01T00:00:00.000Z"},"total_used":"4.50"},
// its amounts in US dollars and as strings. balance is what is left of
// the team's AI Gateway credits, Token Pass credit not in it; token_pass
// is null with no pass, and its remaining null when Vercel can't read it.
type vercelCredits struct {
	Balance   any `json:"balance"`
	TokenPass *struct {
		Remaining any `json:"remaining"`
	} `json:"token_pass"`
}

// readVercelCredits is the team's AI Gateway credits left, in dollars. A
// reply without a balance that reads as a number is an error, never $0.
func readVercelCredits(b []byte) (string, error) {
	var r vercelCredits
	if err := json.Unmarshal(b, &r); err != nil {
		return "", err
	}
	v, ok := number(r.Balance)
	if !ok || math.IsInf(v, 0) || math.IsNaN(v) {
		return "", errors.New("no balance in the reply")
	}
	return money("$", v), nil
}

// readVercelSplit is the Token Pass credit left beside the balance, which
// leaves it out: Vercel spends the pass first and the credits after it
// (vercel.com/docs/ai-gateway/token-pass: when the pass's credit runs
// out, requests "fall back to your AI Gateway credits"). No pass, or a
// remaining Vercel couldn't read, adds nothing.
func readVercelSplit(b []byte) []BalancePart {
	if _, err := readVercelCredits(b); err != nil {
		return nil
	}
	var r vercelCredits
	if json.Unmarshal(b, &r) != nil || r.TokenPass == nil {
		return nil
	}
	v, ok := number(r.TokenPass.Remaining)
	if !ok || math.IsInf(v, 0) || math.IsNaN(v) {
		return nil
	}
	return []BalancePart{{Label: SplitTokenPass, Text: money("$", v)}}
}

// openRouterNoGrants is why an OpenRouter balance leaves its grants out.
const openRouterNoGrants = "OpenRouter's API doesn't report grants, so this is the credits purchased less what was used"

// readOpenRouterSplit says what an OpenRouter balance leaves out: the
// grants an account has (a newsletter's credit, a promotion's) beside the
// credits bought. /credits tells only total_credits, "Total credits
// purchased", and total_usage (openrouter.ai/docs, Get remaining
// credits), and /key no grant either, so the balance is the purchased
// credits left, which OpenRouter's own Credits page shows apart from its
// grants ("$5.79 purchased • $100.00 in grants", iamai_omni on X). The
// card says so under the figure rather than passing it off as all that is
// left.
func readOpenRouterSplit(b []byte) []BalancePart {
	if _, err := readOpenRouter(b); err != nil {
		return nil
	}
	return []BalancePart{{Label: SplitGrants, Error: openRouterNoGrants}}
}

// readSiliconFlow: {"code":20000,"data":{"totalBalance":"88.88",…}}
func readSiliconFlow(sign string) func([]byte) (string, error) {
	return func(b []byte) (string, error) {
		var r struct {
			Data struct {
				Total any `json:"totalBalance"`
			} `json:"data"`
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return "", err
		}
		v, ok := number(r.Data.Total)
		if !ok {
			return "", errors.New("no balance in the reply")
		}
		return money(sign, v), nil
	}
}

// siliconFlowGone words SiliconFlow's answer to /v1/user/info since it
// retired the query on 2026-08-14 (410, {"code":20092,"message":"This
// endpoint is deprecated and is no longer available.","data":null}, #1094):
// it has no API for the balance in its place yet (its release notes of
// 2026-08-11 promise an account-level one "in due course", and none is
// listed up to 2026-11), and the balance given before 2025-12 is a voucher
// now, so both are read on the console, where the card's button opens
// (siliconFlowRetired). A key refused for itself (401 30014) is still
// said as it came.
func siliconFlowGone(console, where string) func(int, []byte) error {
	return func(status int, b []byte) error {
		var r struct {
			Code int `json:"code"`
		}
		_ = json.Unmarshal(b, &r)
		if status != http.StatusGone && r.Code != 20092 {
			return nil
		}
		return siliconFlowRetired{console, where}
	}
}

// siliconFlowRetired is SiliconFlow's retired balance query: not a read
// that failed for now, so its card says where the balance is shown and
// opens that console (SeeAt), and keeps no balance read before the query
// went (nam.haid on Discord: every SiliconFlow card said only
// "Allowance unavailable").
type siliconFlowRetired struct{ console, where string }

func (e siliconFlowRetired) Error() string {
	return "SiliconFlow retired its balance query (/v1/user/info) and has no API for it in its place yet; the balance and vouchers are on " + e.console + e.where
}

// zhipuBalanceSource is Zhipu's (BigModel's) and Z.ai's account report,
// /api/biz/account/query-customer-account-report on the API's own host,
// which their consoles read and which takes the API key as a Bearer: it
// is not in docs.bigmodel.cn, so a reply in another shape is said as
// unread, never as a balance. Asked with a GLM Coding Plan's endpoints it
// isn't: the plan's windows are that key's card (planQuotaSourceOf), and
// its cash balance, ¥0 for most, would be noise beside them. nam.haid on
// Discord: a Zhipu key had no card at all.
func zhipuBalanceSource(p Provider) (balanceSource, bool) {
	host, payg := "", false
	for _, base := range []string{p.Chat, p.Responses, p.Anthropic} {
		h := hostOf(base)
		if !zhipuHost(h) {
			continue
		}
		if strings.Contains(base, "/api/coding/") {
			return balanceSource{}, false
		}
		host = strings.ToLower(h)
		payg = payg || basePath(strings.TrimRight(strings.TrimSpace(base), "/")) == zhipuPaygPath
	}
	if host == "" {
		return balanceSource{}, false
	}
	sign := "¥"
	if host == "api.z.ai" {
		sign = "$"
	}
	u := "https://" + host + zhipuAccountReport
	return balanceSource{u, readZhipuBalance(u, sign, payg), "", nil, nil, nil}, true
}

// zhipuAccountReport is the account report's path on both hosts.
const zhipuAccountReport = "/api/biz/account/query-customer-account-report"

// readZhipuBalance reads the account report, as BigModel and Z.ai answer
// it to a key (asked 2026-11-03):
//
//	{"code":200,"msg":"操作成功","data":{"balance":0E-9,"rechargeAmount":0.000000,
//	  "giveAmount":0.000000,"totalSpendAmount":0E-9,"todaySpendAmount":null,
//	  "availableBalance":0E-9,"frozenBalance":0E-9,"creditBalance":null,
//	  "availableCreditBalance":null,"creditStatus":"NOT_OPEN",…},"success":true}
//
// availableBalance being what is left to spend, the frozen part taken
// out. A refusal comes 200 too, in the platform's envelope ({"code":1000,
// "msg":"身份验证失败。","success":false}): a refused key is said as one
// (zhipuRefused), any other code with its words. Asked at only the
// Anthropic endpoint, which a Coding Plan's key shares, an account that
// was never paid or given anything has no card (errNoBalance); at the
// pay-as-you-go endpoint its ¥0.00 is the balance it has.
func readZhipuBalance(u, sign string, payg bool) func([]byte) (string, error) {
	return func(b []byte) (string, error) {
		if code, msg, ok := zhipuEnvelope(b); ok {
			if ZhipuKeyRefused(code) {
				return "", zhipuRefused(u, zhipuKeyRefusal{msg})
			}
			if msg == "" {
				msg = "refused"
			}
			return "", fmt.Errorf("%s answered the balance read with code %d: %s", zhipuVendor(u), code, msg)
		}
		var r struct {
			Data *struct {
				Available any `json:"availableBalance"`
				Balance   any `json:"balance"`
				Recharged any `json:"rechargeAmount"`
				Given     any `json:"giveAmount"`
			} `json:"data"`
		}
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		if err := d.Decode(&r); err != nil {
			return "", err
		}
		if r.Data == nil {
			return "", fmt.Errorf("%s's account report has no data in it", zhipuVendor(u))
		}
		v, ok := number(r.Data.Available)
		if !ok {
			return "", fmt.Errorf("%s's account report has no availableBalance in it", zhipuVendor(u))
		}
		if !payg {
			bal, _ := number(r.Data.Balance)
			paid, _ := number(r.Data.Recharged)
			given, _ := number(r.Data.Given)
			if v == 0 && bal == 0 && paid == 0 && given == 0 {
				return "", errNoBalance
			}
		}
		return money(sign, v), nil
	}
}

// zhipuVendor names the vendor of a Zhipu or Z.ai URL.
func zhipuVendor(u string) string {
	if hostOf(u) == "api.z.ai" {
		return "Z.ai"
	}
	return "Zhipu"
}

// readStepFun: {"object":"account","type":"prepaid","balance":26.00,
// "total_cash_balance":0.00,"total_voucher_balance":26.00}, balance being
// what is left to spend, vouchers included, and the totals what was ever
// paid in and given. A Step Plan key tells it too: the plan's key is the
// account's, and the account's balance is what it spends past the plan.
func readStepFun(sign string) func([]byte) (string, error) {
	return func(b []byte) (string, error) {
		var r struct {
			Balance any `json:"balance"`
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return "", err
		}
		v, ok := number(r.Balance)
		if !ok {
			return "", errors.New("no balance in the reply")
		}
		return money(sign, v), nil
	}
}

// modelScopeBalanceURL is ModelScope's 魔粒 balance in its OpenAPI
// (modelscope.cn/.well-known/openapi.json, GET /magicubes/balance), asked
// with the same API token API-Inference takes, as a Bearer (jiabubu on
// Discord). The page's daily list (/magicubes/transactions) is not in the
// OpenAPI, so what is spent a day is the card's own trend.
const modelScopeBalanceURL = "https://modelscope.cn/openapi/v1/magicubes/balance"

// readModelScope: {"success":true,"data":{"total_balance":1500,
// "available_balance":1300,"frozen_amount":200},"request_id":"…"}, in 魔粒.
// What can be spent is available_balance: the total holds what running
// tasks have frozen. A refusal ({"success":false,"message":…}) is told
// by balanceRefusal before this.
func readModelScope(b []byte) (string, error) {
	var r struct {
		Data struct {
			Available any `json:"available_balance"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", err
	}
	v, ok := number(r.Data.Available)
	if !ok {
		return "", errors.New("no balance in the reply")
	}
	return strconv.FormatFloat(v, 'f', -1, 64) + " 魔粒", nil
}

// readAiHubMix: {"object":"list","total_usage":12.5}, what is left on the
// key in dollars, despite the name. A key without a limit has no balance
// of its own: AiHubMix answered it -1 of its units ($1 is 500000 of them),
// and now 100000000 dollars (#7434). The account's balance is told only to
// the account's management key (readAiHubMixAccount), not to a key.
func readAiHubMix(b []byte) (string, error) {
	var r struct {
		Remain any `json:"total_usage"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", err
	}
	v, ok := number(r.Remain)
	if !ok {
		return "", errors.New("no balance in the reply")
	}
	if v < 0 || v == 100_000_000 {
		return "", errors.New("this key has no limit: add the account's management key (AiHubMix → Developer → Management Key) in this provider's settings to see the account's balance, or give the API key a limit in AiHubMix's console")
	}
	return money("$", v), nil
}

// readCommandCode reads the dollars left on a Command Code key's account
// (see cmdCredits): bought and free credits, and the month's only on a
// known dollar plan. Go, GOAT and Pro spend usage-value credits instead
// of dollars, and a plan cmdPlans doesn't list has no known dollar value
// for its month either.
func readCommandCode(b []byte) (string, error) {
	var c cmdCredits
	if err := json.Unmarshal(b, &c); err != nil {
		return "", err
	}
	return cmdBalanceOf(c)
}

func cmdBalanceOf(c cmdCredits) (string, error) {
	_, monthly, units := cmdPlanOf(c.Credits.PlanID)
	if left, _ := number(c.Credits.Monthly); left != 0 && (monthly == 0 || units) {
		c.Credits.Monthly = nil
	}
	_, left, ok := cmdLeft(c)
	if !ok {
		return "", errors.New("no balance in the reply")
	}
	return money("$", left), nil
}

// errCmdPlanUnread: a month of credits whose plan, and so whose unit, can't
// be told. The month is neither added nor dropped: Balance answers with
// this, and the card keeps its last good amount.
var errCmdPlanUnread = errors.New("the plan couldn't be read, so the month's credits have no known unit")

// cmdKeyBalance is the keyed preset's balance (balanceSource.keyed). The
// credits reply usually leaves the plan out, so a month left is told by the
// key's plan, the one its windows read (cmdKeyPlan); a month of zero needs
// no plan.
func cmdKeyBalance(ctx context.Context, key string, b []byte) (string, error) {
	var c cmdCredits
	if err := json.Unmarshal(b, &c); err != nil {
		return "", err
	}
	if monthly, ok := number(c.Credits.Monthly); ok && monthly > 0 && c.Credits.PlanID == "" {
		id, _, known := cmdKeyPlan(ctx, key)
		if !known {
			return "", errCmdPlanUnread
		}
		c.Credits.PlanID = id
	}
	return cmdBalanceOf(c)
}

// readAiHubMixAccount: {"success":true,"data":{"quota":2500000,…}}, the
// account's balance in AiHubMix's units, $1 to 500000 of them.
func readAiHubMixAccount(b []byte) (string, error) {
	var r struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    struct {
			Quota any `json:"quota"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", err
	}
	if !r.Success {
		if r.Message == "" {
			r.Message = "AiHubMix didn't take the access token"
		}
		return "", errors.New(r.Message)
	}
	v, ok := number(r.Data.Quota)
	if !ok {
		return "", errors.New("no balance in the reply")
	}
	return money("$", v/500000), nil
}

// OpenCodeConsole is where OpenCode shows a workspace's credits: the
// Credits card on the console's Overview, to its owners and admins.
const OpenCodeConsole = "https://opencode.ai/console"

// errOpenCodeNoBalance is a Zen key's balance, which OpenCode tells no
// key: Zen's routes (/zen/v1, the inference API's /inference/v1) have no
// usage or balance query, only Go's /zen/go/v1/usage, which tells Go's
// windows and not the credits (proxyInference's paths in sst/opencode's
// packages/console/app/src/lib/inference-proxy.ts; /zen/v1/usage and
// /inference/v1/usage answer 404), and its docs give the balance only on
// the console's Credits card (console/billing.mdx, "Check your balance").
// The card used to be left out unsaid (ttmrmx on X).
var errOpenCodeNoBalance = errors.New("OpenCode tells no API key its balance: Zen's pay-as-you-go credits are shown only in the OpenCode console (" + OpenCodeConsole + ", Overview → Credits, to the workspace's owners and admins)")

// openCodeZen says p is at OpenCode Zen, whose credits OpenCode keeps from
// the key, and not at Go, whose windows are its card (planQuotaSourceOf).
func openCodeZen(p Provider) bool {
	zen := false
	for _, b := range []string{p.Chat, p.Responses, p.Anthropic} {
		switch opencode.Gateway(b) {
		case "go":
			return false
		case "zen":
			zen = true
		}
	}
	return zen
}
