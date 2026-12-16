package provider

// What is left on an API key, as the vendor's own balance endpoint tells
// it: DeepSeek, Kimi, OpenRouter, StepFun, Command Code, Ollama Cloud,
// Xiaomi MiMo, Vercel AI Gateway,
// AiHubMix and Zhipu/Z.ai pay-as-you-go keys are known by their hosts
// (AiHubMix tells the whole account's to its access token, BalanceToken;
// SiliconFlow's query is gone, siliconFlowRetired);
// any other provider can name an endpoint and where the amount sits in its
// reply (BalanceURL, BalancePath), the way a relay's own usage query does,
// with {key} where it wants the key in the URL (withBalanceKey).

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
)

// balanceSource is where one provider's balance is asked and how the
// reply reads.
type balanceSource struct {
	url  string
	read func(body []byte) (string, error)
	// token, when set, is sent as the whole Authorization header in place
	// of the key's: the balance is the account's, not a key's
	token string
	// failed, when set, words a refusal the vendor is known to give in
	// place of the status and body as they came (nil when it isn't one)
	failed func(status int, body []byte) error
	// split, when set, reads what the balance is made of (granted and
	// topped up), told under it on the card
	split func(body []byte) []BalancePart
	// keyed, when set, reads the body in place of read, with the key the
	// balance was asked with, for a reply that needs another of the key's
	// reads to be understood
	keyed func(ctx context.Context, key string, body []byte) (string, error)
}

// balanceSourceOf is the provider's own endpoint when it named one, else
// the one its host is known to have.
func balanceSourceOf(p Provider) (balanceSource, bool) {
	p = keyQueryOf(p)
	if p.BalanceURL != "" {
		path := balancePathOf(p)
		// a token saved beside it (a new-api relay's access token, its
		// /api/user/self telling the account's quota) is asked with
		// instead of the key
		return balanceSource{p.BalanceURL, func(b []byte) (string, error) { return readBalancePath(b, path) }, p.BalanceToken, nil, nil, nil}, true
	}
	if src, ok := zhipuBalanceSource(p); ok {
		return src, true
	}
	hosts := []string{hostOf(p.Chat), hostOf(p.Responses), hostOf(p.Anthropic)}
	for _, h := range hosts {
		switch h {
		case "api.deepseek.com":
			return balanceSource{"https://api.deepseek.com/user/balance", readDeepSeek, "", nil, readDeepSeekSplit, nil}, true
		case "api.moonshot.cn":
			return balanceSource{"https://api.moonshot.cn/v1/users/me/balance", readMoonshot("¥"), "", nil, nil, nil}, true
		case "api.moonshot.ai":
			return balanceSource{"https://api.moonshot.ai/v1/users/me/balance", readMoonshot("$"), "", nil, nil, nil}, true
		case "openrouter.ai":
			return balanceSource{openRouterCredits, readOpenRouter, "", nil, readOpenRouterSplit, nil}, true
		case "ai-gateway.vercel.sh":
			return balanceSource{"https://ai-gateway.vercel.sh/v1/credits", readVercelCredits, "", nil, readVercelSplit, nil}, true
		case "api.siliconflow.cn":
			return balanceSource{"https://api.siliconflow.cn/v1/user/info", readSiliconFlow("¥"), "", siliconFlowGone("https://cloud.siliconflow.cn", " (余额充值 → 代金券)"), nil, nil}, true
		case "api.siliconflow.com":
			return balanceSource{"https://api.siliconflow.com/v1/user/info", readSiliconFlow("$"), "", siliconFlowGone("https://cloud.siliconflow.com", ""), nil, nil}, true
		case "api.stepfun.com":
			return balanceSource{"https://api.stepfun.com/v1/accounts", readStepFun("¥"), "", nil, nil, nil}, true
		case "api.stepfun.ai":
			return balanceSource{"https://api.stepfun.ai/v1/accounts", readStepFun("$"), "", nil, nil, nil}, true
		case "api.commandcode.ai":
			return balanceSource{"https://api.commandcode.ai/alpha/billing/credits", readCommandCode, "", nil, nil, cmdKeyBalance}, true
		case "api-inference.modelscope.cn":
			return balanceSource{modelScopeBalanceURL, readModelScope, "", nil, nil, nil}, true
		case "ollama.com":
			// the credits bought past the plan's allowance (#1888)
			return balanceSource{ollamaBalanceURL, readOllamaCredits, "", nil, nil, nil}, true
		case "api.xiaomimimo.com":
			return balanceSource{"https://api.xiaomimimo.com/v1/platform/balance", readXiaomiBalance, "", nil, nil, nil}, true
		case "aihubmix.com":
			if p.BalanceToken != "" {
				return balanceSource{"https://aihubmix.com/api/user/self", readAiHubMixAccount, p.BalanceToken, nil, nil, nil}, true
			}
			return balanceSource{aiHubMixKeyRemain, readAiHubMix, "", nil, nil, nil}, true
		}
	}
	return balanceSource{}, false
}

// aiHubMixKeyRemain is AiHubMix's query for what is left on a key
const aiHubMixKeyRemain = "https://aihubmix.com/dashboard/billing/remain"

// balancePathOf is the balance field of a provider that named its Balance
// URL.
func balancePathOf(p Provider) string {
	p = keyQueryOf(p)
	if strings.TrimSpace(p.BalancePath) != "" {
		return p.BalancePath
	}
	// a query whose reply is known, with its field left out (#881)
	switch path := balanceURLPath(p.BalanceURL); {
	case path == newAPIUserSelf:
		// new-api's account query: the quota, in new-api's units, as it
		// reports it
		return newAPIQuotaPath
	case path == newAPIKeyUsage:
		// new-api's (and one-api's) query for a key: what is left on it,
		// in the same units
		return newAPIKeyPath
	case path == sub2APIProfile:
		// a sub2api panel's profile, asked with its login JWT: dollars
		return "$data.balance"
	case path == sub2APIKeyUsage:
		// a sub2api panel's query for a key, asked with the key alone:
		// what is left, in dollars, whether the wallet's, the key's own
		// quota or its plan's
		return "$remaining"
	case strings.HasSuffix(path, creditGrants):
		// OpenAI's old credit query, which relays still answer: dollars
		return "$total_available"
	}
	return p.BalancePath
}

// BalanceQuery is the Balance URL and field the provider's balance is
// asked at, which differ from the saved ones for an account query left
// without its token (keyQueryOf).
func BalanceQuery(p Provider) (balanceURL, field string) {
	p = keyQueryOf(p)
	if u := probedBalanceURL(p); u != "" {
		// a relay added by hand, its query found (balance_probe.go)
		p.BalanceURL = u
		return u, balanceFieldRead(p, balancePathOf(p))
	}
	return p.BalanceURL, p.BalancePath
}

// TakesBalanceToken says the provider's vendor tells the account's balance
// to a token of its own (BalanceToken), which the editor then asks for.
func TakesBalanceToken(p Provider) bool {
	if p.BalanceURL != "" {
		return true
	}
	for _, h := range []string{hostOf(p.Chat), hostOf(p.Responses), hostOf(p.Anthropic)} {
		if h == "aihubmix.com" {
			return true
		}
	}
	return false
}

// money is an amount with its currency's sign in front: "¥12.34".
func money(sign string, v float64) string {
	return sign + strconv.FormatFloat(v, 'f', 2, 64)
}

func currencySign(code string) string {
	switch strings.ToUpper(code) {
	case "CNY", "RMB":
		return "¥"
	case "USD":
		return "$"
	case "":
		return ""
	}
	return strings.ToUpper(code) + " "
}

// number reads an amount given as a JSON number or as a string of one.
func number(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

// Split labels: what a balance is made of, each a key the GUI words in
// the user's language (the TUI and CLI say it in English).
const (
	SplitGranted = "Granted"
	SplitTopUp   = "Topped up"
	// SplitGrants is a part the vendor's API doesn't tell: OpenRouter's
	// grants (readOpenRouterSplit), with no amount and why as its Error
	SplitGrants = "Grants not included"
	// SplitTokenPass is Vercel's Token Pass credit, spent before the
	// balance and not in it (readVercelSplit): a product's name, as is
	SplitTokenPass = "Token Pass"
)

// SplitWords is a balance's split on one line, in English, for the TUI
// and the CLI: "granted ¥10.00 · topped up ¥100.00".
func SplitWords(split []BalancePart) string {
	out := make([]string, 0, len(split))
	for _, p := range split {
		if p.Expires != nil {
			// through the last day it counts: "¥20.00 until Nov 13"
			out = append(out, p.Text+" until "+p.Expires.Add(-time.Second).Format("Jan 2"))
			continue
		}
		if p.Error != "" {
			// a part not told: "grants not included"
			out = append(out, strings.ToLower(strings.TrimSpace(p.Label+" "+p.Text)))
			continue
		}
		out = append(out, strings.ToLower(p.Label)+" "+p.Text)
	}
	return strings.Join(out, " · ")
}

// BalanceRepeated is whether q's Balance is what one of its windows has
// left, the same money told twice (FrankYa25198244 on X: a custom
// provider's balance beside the quota group read from it; Copilot's
// premium requests): a window's Limit less its Amount, or a wallet
// window's Balance, at the balance's decimals and in its currency when
// both name one. The TUI leaves such a balance out, as the GUI does
// (balanceRepeated, plugins/usage/page.js); routing reads it as before.
func BalanceRepeated(q SubscriptionQuota) bool {
	m := balanceFigure.FindStringSubmatch(q.Balance)
	if q.Error != "" || len(q.BalanceParts) > 0 || m == nil || balanceScaled.MatchString(m[4]) {
		return false
	}
	n, err := strconv.ParseFloat(strings.ReplaceAll(m[2], ",", "")+"."+cmp.Or(m[3], "0"), 64)
	if err != nil {
		return false
	}
	near := 0.5/math.Pow(10, float64(len(m[3]))) + 1e-9
	cur := map[string]string{"$": "USD", "¥": "CNY", "€": "EUR", "£": "GBP"}[strings.TrimSpace(m[1]+m[4])]
	for _, w := range q.Windows {
		left := math.NaN()
		if w.Balance != nil {
			left = *w.Balance
		} else if w.Limit > 0 && !w.Text && !w.Unlimited {
			left = w.Limit - w.Amount
		}
		money := w.Unit == "USD" || w.Unit == "CNY" || w.Unit == "EUR" || w.Unit == "GBP"
		if cur != "" && w.Unit == "requests" {
			// requests left are never money: OpenRouter's $0.00 beside
			// its free models' 50 of 50 used is no repeat (#4599)
			continue
		}
		if math.Abs(left-n) <= near && (cur == "" || !money || w.Unit == cur) {
			return true
		}
	}
	return false
}

var (
	balanceFigure = lazyre.New(`^([^\d-]*)(-?\d[\d,]*)(?:\.(\d+))?(\D*)$`)
	balanceScaled = lazyre.New(`^\s*(?i:[kmb]|万|亿)`)
)

// BalancePart is one amount of a balance field, for a card to show each
// of several on a line of its own, its label apart from its figure, rather
// than all of them run together: Percent is its share, 0 to 100, when it
// was asked as one ("%" after it), for a meter.
type BalancePart struct {
	Label   string   `json:"label,omitempty"`
	Text    string   `json:"text"`
	Percent *float64 `json:"percent,omitempty"`
	// Error is why the amount couldn't be read, its Text then "—", or
	// why the vendor tells none (OpenRouter's grants), its Text empty.
	Error string `json:"error,omitempty"`
	// Expires is when the part counts no more, for a balance typed with
	// credit that expires (key_balance_own.go); the GUI says in how many
	// days, its Label then empty
	Expires *time.Time `json:"expires,omitempty"`
}

// joinBalanceParts is the amounts on one line, as Balance tells them:
// "5h 0% · week 3.4% · $70.00".
func joinBalanceParts(parts []BalancePart) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p.Label != "" {
			out = append(out, p.Label+" "+p.Text)
		} else {
			out = append(out, p.Text)
		}
	}
	return strings.Join(out, " · ")
}

// Balance asks the vendor what is left on the provider's key in use. ok is
// false when there is no way to ask it. A key given limits and no quota of
// its own has what its fullest window has left: what it can spend now.
func Balance(ctx context.Context, p Provider) (amount string, ok bool, err error) {
	amount, ok, _, err = BalanceWithGroups(ctx, p)
	return amount, ok, err
}

// BalanceWithGroups is Balance, and the windows of p's quota groups as
// read (quota_groups.go), for the editor's check.
func BalanceWithGroups(ctx context.Context, p Provider) (amount string, ok bool, groups []QuotaWindow, err error) {
	amount, _, ok, groups, err = balanceWithAll(ctx, p)
	return amount, ok, groups, err
}

// BalanceUntold is Balance, and what the vendor's API leaves out of the
// amount (OpenRouter's grants), as the card says it under the figure.
func BalanceUntold(ctx context.Context, p Provider) (amount string, untold []BalancePart, ok bool, err error) {
	amount, split, ok, _, err := balanceWithAll(ctx, p)
	for _, s := range split {
		if s.Error != "" {
			untold = append(untold, s)
		}
	}
	return amount, untold, ok, err
}

func balanceWithAll(ctx context.Context, p Provider) (amount string, split []BalancePart, ok bool, groups []QuotaWindow, err error) {
	amount, _, split, ws, _, ok, err := balanceRead(ctx, p)
	for _, w := range ws {
		if w.Group {
			groups = append(groups, w)
		}
	}
	if !ok && errors.Is(err, errNoBalance) {
		// a relay added by hand whose balance was found nowhere: no
		// balance to ask, as with no Balance URL
		return "", nil, false, nil, nil
	}
	// a quota group is its own window, not what the key has left
	ws = slices.DeleteFunc(ws, func(w QuotaWindow) bool { return w.Group })
	if err == nil && amount == "" && len(ws) > 0 {
		left := ws[0].Limit - ws[0].Amount
		for _, w := range ws[1:] {
			left = min(left, w.Limit-w.Amount)
		}
		amount = money("$", max(0, left))
	}
	return amount, split, ok, groups, err
}

// balanceRead is what Balance reads, with the amounts of a balance field
// the user wrote each apart (nil for a vendor magpie reads itself), what a
// vendor's balance is made of when it tells that (split), and the
// key's own usage windows when its reply tells them (a sub2api key's
// limits, readSub2APIKeyLimits), and whether what it tells is the
// account's, the same to each of its keys (wide, balanceAccountWide).
func balanceRead(ctx context.Context, p Provider) (amount string, parts, split []BalancePart, ws []QuotaWindow, wide, ok bool, err error) {
	if !hasQuotaGroups(p) {
		return balanceReadMain(ctx, p, nil)
	}
	var seen balanceSeen
	amount, parts, split, ws, wide, ok, err = balanceReadMain(ctx, p, &seen)
	if err != nil && !errors.Is(err, errNoBalance) {
		// the query failing says nothing of what its groups hold
		return amount, parts, split, ws, wide, ok, err
	}
	if errors.Is(err, errNoBalance) {
		// no balance here, still the groups the user named
		amount, parts, split, ws, wide, err = "", nil, nil, nil, false, nil
	}
	gs, err := readQuotaGroups(ctx, p, seen)
	if err != nil {
		return "", nil, nil, nil, false, true, err
	}
	return amount, parts, split, append(ws, gs...), wide, true, nil
}

// balanceSeen is what balanceReadMain asked and was told, for the quota
// groups read beside it: the provider as asked, its query, and the reply.
type balanceSeen struct {
	p    Provider
	src  balanceSource
	body []byte
	set  bool
}

// balanceReadMain is balanceRead without the quota groups, telling seen
// (when not nil) what it asked and the reply.
func balanceReadMain(ctx context.Context, p Provider, seen *balanceSeen) (amount string, parts, split []BalancePart, ws []QuotaWindow, wide, ok bool, err error) {
	ctx = p.Via(ctx)
	p = keyQueryOf(p)
	// the editor's check asks with the form's headers as they are, a user
	// id typed as a header's name among them (userIDHeader)
	p.Headers = userIDHeader(p.Headers)
	src, ok := balanceSourceOf(p)
	if !ok && probesBalance(p) {
		// a relay added by hand: its balance where relays tell it, or
		// no card (balance_probe.go)
		u, found, probeErr := probeBalance(ctx, p)
		if probeErr != nil {
			return "", nil, nil, nil, false, true, probeErr
		}
		if !found {
			return "", nil, nil, nil, false, false, errNoBalance
		}
		p.BalanceURL = u
		src, ok = balanceSourceOf(p)
	}
	if !ok && p.Account == nil && p.Key != "" && openCodeZen(p) {
		// a balance the vendor keeps from the key: said so, not left out
		return "", nil, nil, nil, false, true, errOpenCodeNoBalance
	}
	if !ok || p.Account != nil || p.Key == "" {
		return "", nil, nil, nil, false, false, nil
	}
	if src.token != "" && p.BalanceURL != "" {
		switch balanceURLPath(p.BalanceURL) {
		case newAPIKeyUsage:
			return "", nil, nil, nil, false, true, errKeyUsageWithToken(p.BalanceURL)
		case sub2APIKeyUsage:
			return "", nil, nil, nil, false, true, errSub2APIKeyUsageWithToken(p.BalanceURL)
		}
	}
	method := http.MethodGet
	if p.BalanceURL != "" {
		// the method the user named goes with their own Balance URL only;
		// a vendor magpie knows is asked as it answers
		if method, err = balanceMethodOf(p.BalanceMethod); err != nil {
			return "", nil, nil, nil, false, true, err
		}
	}
	if seen != nil {
		seen.p, seen.src, seen.set = p, src, true
	}
	b, err := balanceAsk(ctx, p, src, src.url, method)
	if err != nil {
		return "", nil, nil, nil, false, true, err
	}
	if seen != nil {
		seen.body = b
	}
	if p.BalanceURL != "" {
		if sub2APIKeyLimits(p) {
			ws, _ = readSub2APIKeyLimits(b)
		}
		path, ownWide := balancePathOf(p), false
		if strings.TrimSpace(p.BalancePath) == "" && balanceURLPath(p.BalanceURL) == newAPIKeyUsage {
			// new-api's key query, as the key is: its own quota, or the
			// account's where the key has none of its own
			if path, ownWide, err = newAPIKeyField(b); err != nil {
				newAPIFieldsRead.Delete(newAPIFieldKey(p))
				return "", nil, nil, nil, false, true, err
			}
			newAPIFieldsRead.Store(newAPIFieldKey(p), path)
		}
		// the field the user wrote: its amounts each apart, as well
		if parts, err = readBalanceParts(b, path); err != nil {
			if len(ws) > 0 && strings.TrimSpace(p.BalancePath) == "" {
				// a key given limits and no quota of its own has no
				// "remaining": its windows are what it has left
				return "", nil, nil, ws, false, true, nil
			}
			return "", nil, nil, nil, false, true, err
		}
		return joinBalanceParts(parts), parts, nil, ws, ownWide || balanceAccountWide(p, src, b), true, nil
	}
	if src.keyed != nil {
		amount, err = src.keyed(ctx, p.Key, b)
	} else {
		amount, err = src.read(b)
	}
	if err == nil && src.split != nil {
		split = src.split(b)
	}
	if err == nil {
		ws = balanceWindowsOf(ctx, p, src)
	}
	return amount, nil, split, ws, balanceAccountWide(p, src, b), true, err
}

// balanceWindowsOf is what a vendor's balance query leaves to another of
// its reads, told as windows beside the balance once the balance was
// read: OpenRouter's free models' requests a day. Nothing when that read
// fails: the balance stands, and the window is unknown, never zero.
func balanceWindowsOf(ctx context.Context, p Provider, src balanceSource) []QuotaWindow {
	if src.url != openRouterCredits || p.BalanceURL != "" {
		return nil
	}
	b, err := balanceAsk(ctx, p, src, openRouterKey, http.MethodGet)
	if err != nil {
		return nil
	}
	w, ok := readOpenRouterFreeDaily(b, time.Now())
	if !ok {
		return nil
	}
	return []QuotaWindow{w}
}

// balanceAsk asks u with method as src, p's balance query, is asked: with
// its token when it has one, else with the key as a chat request carries
// it, and the provider's headers. The reply's body, or why it said no:
// a refusal, a failing status, too many asks.
func balanceAsk(ctx context.Context, p Provider, src balanceSource, u, method string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, withBalanceKey(u, p.Key, true), nil)
	if err != nil {
		return nil, err
	}
	if src.token != "" {
		// a named endpoint still gets the provider's headers, which is
		// where a new-api relay's New-Api-User goes
		if p.BalanceURL != "" || u != src.url {
			for k, v := range p.SentHeaders(ctx) {
				req.Header.Set(k, withBalanceKey(v, p.Key, false))
			}
		}
		req.Header.Set("Authorization", balanceAuthorization(src.token))
	} else {
		for k, v := range AuthHeaders(p, Chat) {
			req.Header.Set(k, v)
		}
		for k, v := range p.SentHeaders(ctx) {
			req.Header.Set(k, withBalanceKey(v, p.Key, false))
		}
	}
	req.Header.Set("Accept", "application/json")
	if err := balanceReadLimits.take(ctx, req.URL.String()); err != nil {
		return nil, err
	}
	res, err := Keyed(http.DefaultClient).Do(req)
	if err != nil {
		if k := url.QueryEscape(p.Key); k != "" && strings.Contains(err.Error(), k) {
			// the URL in the error has the key in it: not shown on a card
			return nil, errors.New(strings.ReplaceAll(err.Error(), k, Mask(p.Key)))
		}
		return nil, err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode == http.StatusTooManyRequests {
		if err := balanceReadLimits.rateLimited(req.URL.String(), res.Header.Get("Retry-After"), b); err != nil {
			return nil, err
		}
	} else {
		balanceReadLimits.clear(req.URL.String())
	}
	if msg, refused := balanceRefusal(b); refused {
		// said as the relay says it, whatever the status: not a field
		// missing from a reply that was never the balance
		msg = newAPIUserHint(msg)
		if res.StatusCode >= 300 {
			msg = res.Status + ": " + msg
		}
		return nil, errors.New(msg)
	}
	if res.StatusCode >= 300 && src.failed != nil {
		if err := src.failed(res.StatusCode, b); err != nil {
			return nil, err
		}
	}
	if res.StatusCode >= 300 {
		// what a JSON reply says, on one line; a page of HTML says nothing
		msg := strings.Join(strings.Fields(string(b)), " ")
		if !strings.HasPrefix(msg, "{") {
			return nil, errors.New(res.Status)
		}
		if r := []rune(msg); len(r) > 200 {
			msg = string(r[:200]) + "…"
		}
		return nil, fmt.Errorf("%s: %s", res.Status, msg)
	}
	return b, nil
}

// balanceAccountWide says what a balance query told is the account's,
// the same whichever of the account's keys asks, rather than the key's
// own (mimi on Discord: three keys of one site each showed its $8.39).
// It goes by what was asked, never the vendor's name: an account query
// asked with its token; a vendor's own query magpie knows (DeepSeek's
// /user/balance, Moonshot's /users/me/balance, OpenRouter's /credits,
// SiliconFlow's, StepFun's, Command Code's, Ollama's and Vercel AI
// Gateway's /v1/credits, the team's), all but
// AiHubMix's /dashboard/billing/remain, which tells the key's own; and a
// sub2api key's /v1/usage when the key has no quota or limits of its own
// (mode "unrestricted"), which tells the user's wallet or the group's
// subscription. new-api's /api/usage/token and any other query the user
// named are a key's own.
func balanceAccountWide(p Provider, src balanceSource, body []byte) bool {
	if src.token != "" {
		return true
	}
	if p.BalanceURL == "" {
		return src.url != aiHubMixKeyRemain
	}
	if !sub2APIKeyLimits(p) {
		return false
	}
	var r struct {
		Mode string `json:"mode"`
	}
	return json.Unmarshal(body, &r) == nil && r.Mode == "unrestricted"
}

// balanceMethodOf is the HTTP method a Balance URL is asked with: GET
// when none is named, else GET or POST in any case. Another is an error,
// never a GET in its place.
func balanceMethodOf(m string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(m)) {
	case "", http.MethodGet:
		return http.MethodGet, nil
	case http.MethodPost:
		return http.MethodPost, nil
	}
	return "", fmt.Errorf("the balance method %q is neither GET nor POST", m)
}

// balanceKeyNames are what a Balance URL or a header's value names the
// key by, for a vendor that wants it somewhere of its own, in the query
// most often (…/balance?key={key}) or a header (Authorization: Bearer
// {token}): each key the provider has on is put in its own ask, so each
// card tells that key's balance. Any case, in one or two braces or as
// ${…}: {key}, {apiKey}, {api_key}, {API_KEY}, {token}, {{key}}, ${API_KEY}.
// {token} is the key too: it is what a vendor's own error names the value
// in "Authorization: Bearer {token}" (lx_78654 on Discord, whose header
// went with "{token}" in it as written, and the vendor refused it).
var balanceKeyNames = lazyre.New(`(?i)\$?\{\{?\s*(?:key|api[_-]?key|token)\s*\}?\}`)

// withBalanceKey is s with the key in place of its names, escaped for a
// URL's query when inURL.
func withBalanceKey(s, key string, inURL bool) string {
	if inURL {
		key = url.QueryEscape(key)
	}
	return balanceKeyNames.ReplaceAllLiteralString(s, key)
}

// keyNotToken is p without a balance token that is only its own key
// pasted there: the query is asked as with no token, the key as a Bearer
// the way a chat request sends it, not the key bare in Authorization as
// a new-api access token goes, which a vendor that wants "Bearer <key>"
// refuses (lx_78654 on Discord).
func keyNotToken(p Provider) Provider {
	t := strings.TrimSpace(p.BalanceToken)
	if len(t) > 7 && strings.EqualFold(t[:7], "bearer ") {
		t = strings.TrimSpace(t[7:])
	}
	if t != "" && t == strings.TrimSpace(p.Key) {
		p.BalanceToken = ""
	}
	return p
}

// hasBalanceSource says magpie knows where p's balance is asked.
func hasBalanceSource(p Provider) bool {
	_, ok := balanceSourceOf(p)
	return ok
}

// cardParts are the amounts a balance's card shows each apart, the
// percent a meter: several, or one asked as a percent; nil for one amount
// alone, the figure as it always was.
func cardParts(parts []BalancePart) []BalancePart {
	if len(parts) > 1 || len(parts) == 1 && parts[0].Percent != nil {
		return parts
	}
	return nil
}

// balanceAuthorization is a balance token as its Authorization header: a
// new-api access token goes as it is, a JWT (a sub2api panel's login token)
// as a bearer, as does anything pasted with its scheme already in front.
func balanceAuthorization(token string) string {
	if strings.Contains(token, " ") {
		return token
	}
	if strings.HasPrefix(token, "eyJ") && strings.Count(token, ".") == 2 {
		return "Bearer " + token
	}
	return token
}
