package plugin

import (
	"context"
	"time"
)

// Checked is what trying an account gave: the model ids the plugin lists
// for it, its usage read (nil when the plugin tells none), and why its
// models hook said the vendor refused the sign-in, if it did.
type Checked struct {
	Models  []string `json:"models"`
	Usage   *Usage   `json:"usage"`
	Refused string   `json:"refused"`
}

// Check tries one of provider's accounts as a request would — its auth
// loader, then its models as the plugin lists them for it — and reads its
// usage, which asks the vendor of the account itself. It fails when the
// plugin reached none of the places it asked (the vendor offline): a
// models hook falling back to a list it keeps proves nothing.
func Check(ctx context.Context, provider, account string) (Checked, error) {
	var r Checked
	if err := Call(ctx, "check", map[string]any{"provider": provider, "account": account, "proxy": proxyOf(ctx)}, &r); err != nil {
		return Checked{}, err
	}
	return r, nil
}

// Usage is how much of its allowance one account has used, as the
// plugin's auth.usage tells it (host.js has the shape).
type Usage struct {
	Plan    string        `json:"plan"`
	Until   string        `json:"until"` // RFC 3339, "" when not told
	Renew   string        `json:"renew"`
	Balance string        `json:"balance"`
	Error   string        `json:"error"`
	User    string        `json:"user"`
	SignIn  string        `json:"signIn"` // "expired", "kept", "renewed" or ""
	Windows []UsageWindow `json:"windows"`
	Resets  *UsageResets  `json:"resets"`
	// Actions are the buttons the account's card shows, which the plugin
	// runs on the user's click (AccountAction); none when it has no
	// auth.action
	Actions []UsageAction `json:"actions,omitempty"`
	// NotRead says the plugin made no usage request (agy-cli's usageCmdOnly
	// when the agy it runs has no `agy usage`, or the app's gateway is on),
	// rather than a read that failed or an empty quota.
	NotRead bool `json:"notRead,omitempty"`
}

// UsageAction is a button a plugin's usage card shows: ID is what the
// plugin is asked to run, Label what the button says, and Confirm, when
// set, the question the user answers before it runs. Labels and Confirms
// are the same words in the window's other languages, by language code.
type UsageAction struct {
	ID       string            `json:"id"`
	Label    string            `json:"label"`
	Confirm  string            `json:"confirm,omitempty"`
	Labels   map[string]string `json:"labels,omitempty"`
	Confirms map[string]string `json:"confirms,omitempty"`
}

// ActionResult is what came of a card action: Message is the plugin's
// word on it (Messages the same in other languages), URL an https page
// to open in the browser after the click (the vendor's own, for what
// magpie doesn't do).
type ActionResult struct {
	Message  string            `json:"message"`
	Messages map[string]string `json:"messages,omitempty"`
	URL      string            `json:"url"`
}

// AccountAction runs the card action id for provider's account, as the
// plugin's auth.action does it. Only an id the account's last usage
// reading named runs; it is the user's click, never magpie's own.
func AccountAction(ctx context.Context, provider, account, id string) (ActionResult, error) {
	var r ActionResult
	err := Call(ctx, "action", map[string]any{"provider": provider, "account": account, "id": id, "proxy": proxyOf(ctx)}, &r)
	return r, err
}

// UsageResets are the rate-limit resets an account may spend.
type UsageResets struct {
	Count    int    `json:"count"`
	Until    string `json:"until"`
	ByWindow bool   `json:"byWindow"`
	FiveHour int    `json:"fiveHour"`
	Weekly   int    `json:"weekly"`
	Team     bool   `json:"team"` // a team plan's, not the person's own
	Each     []struct {
		Until  string `json:"until"` // RFC 3339, "": it never runs out
		Window string `json:"window"`
	} `json:"each"`
}

type UsageWindow struct {
	Name      string   `json:"name"`
	Used      *float64 `json:"used"`     // percent; nil when the plugin didn't say
	ResetsAt  string   `json:"resetsAt"` // RFC 3339
	ResetSecs int64    `json:"resetSecs"`
	Display   string   `json:"display"`
	Amount    float64  `json:"amount"` // of Limit, in Unit: the window's own count, used
	Limit     float64  `json:"limit"`
	Unit      string   `json:"unit"`
	Span      float64  `json:"span"` // seconds
	Model     string   `json:"model"`
	Models    []string `json:"models"`
	NotModels []string `json:"notModels"`
	Aside     bool     `json:"aside"`
	// Pool is the group of models that share one allowance, and Family the
	// model family a per-model window belongs to, as Antigravity's quota
	// says them (QuotaWindow.Pool, QuotaWindow.Family)
	Pool   string `json:"pool"`
	Family string `json:"family"`
	// RunsOutAt (RFC 3339) is when the soonest credits left in the window
	// are lost, and RunsOut how many, when the vendor's credits expire
	// apart from the window's reset (WorkBuddy's packages)
	RunsOutAt string  `json:"runsOutAt"`
	RunsOut   float64 `json:"runsOut"`
	// Outlasts is how much of what is left, in Unit, outlasts the
	// window's reset (provider.QuotaWindow.Outlasts)
	Outlasts float64 `json:"outlasts"`
	// Credits: used up, the window doesn't stop the account, which goes on
	// past it on credits it holds and its vendor spends after the
	// window's (a Kiro trial's). Sent with Aside, which a magpie that
	// doesn't know it goes by (provider.QuotaWindow.Credits).
	Credits bool `json:"credits"`
	// Balance is how much is left in Unit, a prepaid wallet's reading,
	// with no share to tell (#3950); nil when the plugin didn't say.
	Balance *float64 `json:"balance"`
	// BalanceText is what a window with a Balance says in place of
	// magpie's "6,291 积分 left": the plugin's own words for the figure,
	// which still goes for routing (#9532). Ignored with no Balance.
	BalanceText string `json:"balanceText"`
	// Marker is a share used, 0 to 100, the meter draws a line at: a
	// position the vendor names on the window's allowance (#9314). Nil
	// draws none.
	Marker *float64 `json:"marker"`
}

// Checkin is what came of an account's daily check-in, as the plugin's
// auth.checkin said: Outcome is one of claimed, done, ineligible,
// inactive, captcha and failed. Until (RFC 3339, "" when not told) is when
// the vendor's own day turns and the answer stops holding: Qoder's daily
// credits open at 10:00 UTC+8, not at Beijing midnight.
type Checkin struct {
	Outcome string  `json:"outcome"`
	Credit  float64 `json:"credit"`
	Streak  int     `json:"streak"`
	Message string  `json:"message"`
	Until   string  `json:"until"`
}

// AccountCheckin asks the plugin to check account of provider in for the
// day.
func AccountCheckin(ctx context.Context, provider, account string) (Checkin, error) {
	var c Checkin
	err := Call(ctx, "checkin", map[string]any{"provider": provider, "account": account, "proxy": proxyOf(ctx)}, &c)
	return c, err
}

// OutsideCall is one call an account made outside magpie, as the plugin's
// auth.calls said it: RID is the vendor's id of it, T its time (epoch ms),
// In the input tokens with the cache apart, Cost its USD price as the
// vendor gave it (nil when not said), Session the conversation it was in.
// Own is a call the plugin made for magpie's gateway, listed only so magpie
// knows the account's listing of it is counted here (plugins#1835).
type OutsideCall struct {
	RID        string   `json:"rid"`
	T          int64    `json:"t"`
	Model      string   `json:"model"`
	In         int64    `json:"in"`
	Out        int64    `json:"out"`
	CacheRead  int64    `json:"cache_read"`
	CacheWrite int64    `json:"cache_write"`
	Cost       *float64 `json:"cost"`
	Session    string   `json:"session"`
	Own        bool     `json:"own"`
}

// AccountCalls asks the plugin for account's calls of provider made
// outside magpie, from since on.
func AccountCalls(ctx context.Context, provider, account string, since time.Time) ([]OutsideCall, error) {
	var r struct {
		Calls []OutsideCall `json:"calls"`
	}
	err := Call(ctx, "calls", map[string]any{"provider": provider, "account": account, "proxy": proxyOf(ctx), "since": since.UnixMilli()}, &r)
	return r.Calls, err
}

// AccountUsage asks the plugin for account's usage of provider.
func AccountUsage(ctx context.Context, provider, account string) (Usage, error) {
	return accountUsage(ctx, provider, account, false, false, false)
}

// AccountUsagePrintOnly is AccountUsage with printOnly in the hook's
// options: agy-cli reads with `agy -p /usage` alone then, never agy acp
// or agy's TUI (plugins#1824). magpie asks so for the one reading of agy's
// usage the user asks for; a plugin that doesn't know it reads as usual.
func AccountUsagePrintOnly(ctx context.Context, provider, account string) (Usage, error) {
	return accountUsage(ctx, provider, account, true, false, false)
}

// AccountUsageCmdOnly is AccountUsagePrintOnly with usageCmdOnly in the
// hook's options too: magpie's own ten-minute auto-read of the account agy
// is on (agy_auto_read.go). agy-cli checks the agy it actually runs (its
// own copy in magpie-agy-cli included) and runs `agy usage` alone, or
// answers Usage{NotRead: true} with no command run whenever that agy lacks
// `agy usage`, is missing or of unknown version, or sits behind the
// Antigravity app's gateway.
func AccountUsageCmdOnly(ctx context.Context, provider, account string) (Usage, error) {
	return accountUsage(ctx, provider, account, true, false, true)
}

// AccountUsageAsked is AccountUsagePrintOnly with asked in the hook's
// options too: the user started this read (a refresh they pressed or
// ran), not magpie by itself. agy-cli lets agy renew an ended sign-in
// then, which can open Google's sign-in page, and never on a read magpie
// makes by itself (plugins#1923). A plugin that doesn't know it reads as
// usual.
func AccountUsageAsked(ctx context.Context, provider, account string) (Usage, error) {
	return accountUsage(ctx, provider, account, true, true, false)
}

func accountUsage(ctx context.Context, provider, account string, printOnly, asked, usageCmdOnly bool) (Usage, error) {
	var u Usage
	params := map[string]any{"provider": provider, "account": account, "proxy": proxyOf(ctx)}
	if printOnly {
		params["printOnly"] = true
	}
	if asked {
		params["asked"] = true
	}
	if usageCmdOnly {
		params["usageCmdOnly"] = true
	}
	err := Call(ctx, "usage", params, &u)
	return u, err
}
