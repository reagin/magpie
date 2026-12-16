package gateway

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

// capHold is how an account is held at its usage cap: the cap of the
// fullest window at or past its own cap, that window's share used, and when the last such window
// renews (zero when one doesn't say). noCredits: it is a Codex account
// held at 100% as it is set not to spend its credits (cap is 100 then),
// or with extra a Claude account as it is set not to spend extra usage
// (provider.ClaudeExtraUsage) or its extra usage is at its cap.
type capHold struct {
	cap  float64
	used float64
	// amount: held at a window's fixed amount (provider.CapHold.Amount),
	// count of it used, in unit
	amount, count float64
	unit          string
	back          time.Time
	noCredits     bool
	extra         bool
	// unread: held by a careful provider as its usage can't be told, why
	// (carefulDoubt), cap then the account's own
	unread string
	// turn: held short of cap, as a turn there is taken to spend this
	// many points, and those come back no reading has yet (nearCapHeld);
	// ahead of it what those are taken to spend
	turn, ahead float64
	// spend: a key held at the spend cap set on it (provider.SpendCap),
	// cap then 100 and used the share of it spent
	spend *spendHold
	// window: the window holding it (provider.CapHold.Window), own when
	// the cap there is that window's own; spends: what the account is
	// set to spend past its vendor's 100% ("credits", "extra usage"),
	// which a cap below 100 holds it before
	window string
	own    bool
	spends string
}

// spendHold is how a key is held at its spend cap: the cap, what magpie
// counted spent in its period, and the period (its start for one in all).
// amount and cur are the cap as the user typed it and its currency, so a
// cap set in yuan is told in yuan; rate is the yuan a dollar counted at.
type spendHold struct {
	usd, spent float64
	period     string
	since      time.Time
	amount     float64
	cur        string
	rate       float64
	// budget: the provider's budget, not a key's spend cap
	// (provider_budget.go); flight what requests under way are held at
	// in it, unread that what it spent can't be read
	budget, unread bool
	flight         float64
}

// spendHeld is how the key k of p is held at the spend cap set on it at
// now, nil when it has none or is below it.
func spendHeld(p provider.Provider, k provider.KeyAccount, now time.Time) *capHold {
	sc, ok := p.KeySpendCap(provider.KeyID(k.Key))
	if !ok {
		return nil
	}
	start, reset := sc.Window(now)
	spent := usage.KeySpent(provider.KeyID(k.Key), start)
	if spent < sc.USD {
		return nil
	}
	amount, cur := sc.Amount()
	sp := &spendHold{usd: sc.USD, spent: spent, period: sc.Period, since: start}
	if sc.CNY != nil {
		// a cap typed in yuan is told in yuan, at the rate it was set at
		sp.amount, sp.cur, sp.rate = amount, cur, sc.Rate
	}
	return &capHold{cap: 100, used: 100 * spent / sc.USD, back: reset, spend: sp}
}

// keyCapHeld is how the key k of p is held at the usage cap set on it (the
// share of its own windows, provider/account_caps.go) for model at now, nil
// when nothing holds it. A key whose windows aren't known (not read yet, or
// the read failed) is not held: unknown is not spent.
func keyCapHeld(p provider.Provider, k provider.KeyAccount, model string, now time.Time) *capHold {
	h := p.KeyCapHeld(k, model, now, keyAllowance)
	if h == nil {
		return nil
	}
	return &capHold{cap: h.Cap, used: h.Used, back: h.Back, amount: h.Amount, count: h.Count, unit: h.Unit, window: h.Window, own: h.Own}
}

// capsSet is p with the usage caps the user set holding it, for a request
// that passes them (provider.Provider.CapsPassed): what they would hold.
func capsSet(p provider.Provider) provider.Provider {
	p.CapsPassed = false
	return p
}

// capHeld is how the account acct of p is held at its usage cap for
// model at now — a window at or past its own cap, else the account's — or
// at 100% as a Codex account set not to spend its credits or a Claude
// account not to spend extra usage; nil when
// nothing holds it or every window is below its share. Its windows
// are those last read (allowances), as smart routing weighs them.
func capHeld(p, acct provider.Provider, model string, now time.Time) *capHold {
	if acct.Account == nil {
		return nil
	}
	a := acct.Account
	caps := provider.HoldCaps(p, a.Agent, a.User)
	if a.Agent == "codex" && codex.FreeOnChatGPT(model, a.Plan) {
		// a call ChatGPT counts in no window spends nothing a usage cap
		// keeps (#1593); credits set not to be spent still hold it at
		// 100%, as nothing says the backend answers it there
		caps = provider.WindowCaps{Credits: caps.Credits}
	}
	if !caps.Holds() {
		return nil
	}
	al, known := allowances(a.UsageAgent())[a.User]
	m := acct.OwnModelID(model)
	h := al.CapHeld(m, caps, now)
	if h == nil {
		if p.CapCareful {
			// what can't be told is not spent (plugins#349)
			if why := carefulDoubt(a, al, known, m, caps, now); why != "" {
				used, _ := al.For(m, now)
				return &capHold{cap: capShare(caps), used: used, unread: why}
			}
		}
		return nil
	}
	return capHoldOf(h, a, caps)
}

// cappedError says why a request for model went nowhere when every account
// that could take it is held at its usage cap, as the vendor's own refusal
// would when all are used up; the soonest one is back is the wait.
func cappedError(model string, ws []Weighed, now time.Time) (string, time.Time) {
	held, soonest := heldReasons(ws, now)
	if budgetOnly(ws) {
		if budgetUnreadOnly(ws) {
			return fmt.Sprintf("budget unknown: every provider that serves %q has a budget set on it in magpie that can't be checked right now — %s. magpie reads its usage again in a minute; %s", model, strings.Join(held, "; "), budgetAdvice), soonest
		}
		return fmt.Sprintf("budget reached: every provider that serves %q has spent a budget set on it in magpie — %s. The spend is magpie's local estimate. magpie uses the provider again once that period renews; %s", model, strings.Join(held, "; "), budgetAdvice), soonest
	}
	if slices.ContainsFunc(ws, func(w Weighed) bool { return w.Capped > 0 && w.Budget }) {
		msg, _ := cappedError(model, slices.DeleteFunc(slices.Clone(ws), func(w Weighed) bool { return w.Budget }), now)
		var budgets []string
		for _, w := range ws {
			if w.Capped > 0 && w.Budget {
				r, _ := heldReasons([]Weighed{w}, now)
				budgets = append(budgets, r...)
			}
		}
		return msg + "; and " + strings.Join(budgets, "; ") + " (to use it, " + budgetAdvice + ")", soonest
	}
	if spendOnly(ws) {
		again := "once that period renews"
		if soonest.IsZero() {
			again = "once its cap is raised"
		}
		return fmt.Sprintf("spend cap reached: every key that serves %q has spent the spend cap set on it in magpie — %s. magpie uses it again %s; %s", model, strings.Join(held, "; "), again, spendAdvice), soonest
	}
	capped, noCredits := heldBy(ws)
	if slices.ContainsFunc(ws, func(w Weighed) bool { return w.SpendCap > 0 }) {
		msg, _ := cappedError(model, slices.DeleteFunc(slices.Clone(ws), func(w Weighed) bool { return w.SpendCap > 0 }), now)
		var spends []string
		for _, w := range ws {
			if w.SpendCap > 0 {
				r, _ := heldReasons([]Weighed{w}, now)
				spends = append(spends, r...)
			}
		}
		return msg + "; and " + strings.Join(spends, "; ") + " (to use it, " + spendAdvice + ")", soonest
	}
	if unread(ws) {
		return fmt.Sprintf("usage cap reached: every account that serves %q is held at the usage cap set on it in magpie, or held as its usage can't be told right now — %s. magpie reads it again at the next request and uses it once it is under its cap; %s, or turn off Check usage near the cap (Providers → the provider's accounts, or magpie provider pool <id> --careful off)", model, strings.Join(held, "; "), heldAdvice(ws)), soonest
	}
	switch {
	case !noCredits:
		return fmt.Sprintf("usage cap reached: every account that serves %q is held at the usage cap set on it in magpie — %s. magpie uses it again once that window renews; %s", model, strings.Join(held, "; "), heldAdvice(ws)), soonest
	case !capped:
		return fmt.Sprintf("usage limit reached: every account that serves %q has used up its allowance and is set in magpie not to spend %s — %s. magpie uses it again once that window renews; %s", model, notSpent(ws), strings.Join(held, "; "), heldAdvice(ws)), soonest
	}
	return fmt.Sprintf("usage limit reached: every account that serves %q is held by magpie — %s. magpie uses it again once that window renews; %s", model, strings.Join(held, "; "), heldAdvice(ws)), soonest
}

// checkpointCappedError is cappedError for a request whose native
// compaction only the account that sealed it can read (#1099), when that
// one is held: the other accounts that serve model weren't tried for it,
// not because they are held too (#2517).
func checkpointCappedError(model string, cp checkpointWriter, ws []Weighed, now time.Time) (string, time.Time) {
	held, soonest := heldReasons(ws, now)
	return fmt.Sprintf("usage limit reached on the one account this conversation can go to — %s. The conversation was compacted natively by %s, and only that key or account can read the compaction it sealed, so magpie doesn't send it to another account that serves %q, which would refuse it; the routing mode and how conversations stay don't change that. magpie uses it again once that window renews; %s, or start a new conversation", strings.Join(held, "; "), provider.RestShown(cp.Who), model, heldAdvice(ws)), soonest
}

// heldReasons is what holds each account of ws held at a share, and the
// soonest one is back.
func heldReasons(ws []Weighed, now time.Time) ([]string, time.Time) {
	var held []string
	var soonest time.Time
	for _, w := range ws {
		if w.Capped == 0 {
			continue
		}
		of := "a usage window"
		if w.CapWindow != "" {
			of = "its " + strconv.Quote(w.CapWindow) + " window"
		}
		s := fmt.Sprintf("%s (%s) is at %s%% of %s, past its %s%% cap", w.Name, w.shown(), capUsedText(w.Used, w.Capped), of, provider.FormatCap(w.Capped))
		if w.CapTurn > 0 && w.Used < w.Capped {
			s = fmt.Sprintf("%s (%s) is at %s%% of %s, and its next turn would take it past its %s%% cap: %s", w.Name, w.shown(), capUsedText(w.Used, w.Capped), of, provider.FormatCap(w.Capped), capTurnWhy(w.CapTurn, w.CapAhead))
		}
		s += capSpendsSaid(w)
		if w.CapAmount > 0 {
			s = fmt.Sprintf("%s (%s) has used %s %s of a usage window, past its cap of %s", w.Name, w.shown(), amountText(w.CapCount), w.CapUnit, amountText(w.CapAmount))
		}
		if w.SpendCap > 0 {
			capText, spentText := usd(w.SpendCap), usd(w.Spent)
			if w.SpendCur == "cny" {
				capText = moneyIn(w.SpendAmount, "cny")
				if w.SpendRate > 0 {
					spentText = moneyIn(w.Spent*w.SpendRate, "cny")
				}
			}
			s = fmt.Sprintf("%s (%s) has spent %s of the %s spend cap set on it %s, as magpie's usage prices its calls", w.Name, w.shown(), spentText, capText, spendPeriod(w.SpendPeriod, w.SpendSince, now))
			if w.Budget {
				s = budgetReason(w)
			}
		}
		if w.NoCredits {
			s = fmt.Sprintf("%s (%s) has used up a usage window and is set not to spend its credits", w.Name, w.shown())
			if w.ExtraUsage {
				s = fmt.Sprintf("%s (%s) has used up a usage window and is set not to spend extra usage", w.Name, w.shown())
			}
		}
		if w.Unread != "" {
			s = fmt.Sprintf("%s (%s) is held, as %s and its provider is set to check usage near the cap", w.Name, w.shown(), w.Unread)
		}
		if w.CapBack != nil {
			s += ", until " + failwords.HeldClock(*w.CapBack, now)
			if soonest.IsZero() || w.CapBack.Before(soonest) {
				soonest = *w.CapBack
			}
		}
		held = append(held, s)
	}
	return held, soonest
}

// spendAdvice is how to go on past a key's spend cap.
const spendAdvice = "raise or lift the key's spend cap in magpie (Providers → the key's spend cap, or magpie provider spend-cap), or add a fallback"

// spendOnly says whether every one of ws held is held at a key's spend
// cap.
func spendOnly(ws []Weighed) bool {
	n := 0
	for _, w := range ws {
		if w.Capped == 0 {
			continue
		}
		if w.SpendCap == 0 {
			return false
		}
		n++
	}
	return n > 0
}

// capTurnWhy says why an account near its cap is held short of it by
// turn points (Weighed.CapTurn): what a turn there has spent, and what
// turns its reading doesn't have yet are taken to spend (ahead, of turn).
func capTurnWhy(turn, ahead float64) string {
	var why []string
	if own := turn - ahead; own > 0.005 {
		why = append(why, "a turn there has spent up to "+pointsText(own))
	}
	if ahead > 0 {
		why = append(why, "turns its last reading doesn't have yet are taken to spend "+pointsText(ahead))
	}
	return strings.Join(why, ", and ")
}

// pointsText is v points of a usage window.
func pointsText(v float64) string {
	if t := amountText(v); t != "1" {
		return t + " points"
	}
	return "1 point"
}

// amountText is a window's count as a cap at a fixed amount says it: whole
// when it is, else to two places.
func amountText(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}

// usd is an amount in dollars as a spend cap is told: cents kept.
func usd(v float64) string {
	return "$" + strconv.FormatFloat(math.Floor(v*100+0.5)/100, 'f', 2, 64)
}

// moneyIn is an amount in cur ("cny" or "usd") as a spend cap is told:
// cents kept.
func moneyIn(v float64, cur string) string {
	sign := "$"
	if cur == "cny" {
		sign = "¥"
	}
	return sign + strconv.FormatFloat(math.Floor(v*100+0.5)/100, 'f', 2, 64)
}

// spendPeriod is the period a spend cap counts over, as a reason tells it.
func spendPeriod(period string, since *time.Time, now time.Time) string {
	switch period {
	case provider.SpendMonth:
		return "for this month"
	case provider.SpendTotal:
		if since == nil || since.IsZero() {
			return "in all"
		}
		return "in all since " + since.In(now.Location()).Format("Jan 2 2006")
	}
	return "for today"
}

// heldAdvice is how to go on now past what heldBy says holds, by what
// ws holds back from being spent: a Codex account's credits, a Claude
// account's extra usage, or both.
func heldAdvice(ws []Weighed) string {
	capped, noCredits := heldBy(ws)
	if !noCredits {
		return capAdvice(ws)
	}
	credits, extra := heldSpends(ws)
	var let []string
	if credits {
		let = append(let, "if an account holds credits, let it spend them (Usage → the account's Use credits, or magpie quota credits <account> on)")
	}
	if extra {
		let = append(let, "let a Claude account spend extra usage (Providers → Claude → Advanced → Spend extra usage on, or magpie settings set claudeNoExtraUsage off) or lift the cap on its Usage credits")
	}
	if !capped {
		return "to go on now, " + strings.Join(let, ", or ")
	}
	return "to go on now, " + capAdvice(ws) + ", or " + strings.Join(let, ", or ")
}

// heldSpends says what the accounts of ws held at 100% are held from
// spending: a Codex account's credits, a Claude account's extra usage.
func heldSpends(ws []Weighed) (credits, extra bool) {
	for _, w := range ws {
		if w.Capped > 0 && w.NoCredits {
			credits, extra = credits || !w.ExtraUsage, extra || w.ExtraUsage
		}
	}
	return credits, extra
}

// notSpent names what heldSpends says ws's accounts don't spend.
func notSpent(ws []Weighed) string {
	switch credits, extra := heldSpends(ws); {
	case extra && credits:
		return "its credits or extra usage"
	case extra:
		return "extra usage"
	}
	return "its credits"
}

// heldBy says what holds the accounts of ws held at a share: a usage cap
// set on one, credits it is set not to spend, or both.
func heldBy(ws []Weighed) (capped, noCredits bool) {
	for _, w := range ws {
		if w.Capped > 0 {
			capped, noCredits = capped || !w.NoCredits, noCredits || w.NoCredits
		}
	}
	return capped, noCredits
}

// checkpointCappedRecord is the call's record of checkpointCappedError's
// refusal, told apart as cappedRecord's.
func checkpointCappedRecord(ws []Weighed) string {
	switch capped, noCredits := heldBy(ws); {
	case !noCredits:
		return "native compaction's account at its usage cap"
	case !capped:
		return "native compaction's account held: set not to spend " + notSpent(ws)
	}
	return "native compaction's account held: at its usage cap or set not to spend " + notSpent(ws)
}

// cappedRecord is the call's record of the same refusal as cappedError,
// told apart the same way.
func cappedRecord(ws []Weighed) string {
	if budgetOnly(ws) {
		if budgetUnreadOnly(ws) {
			return "every provider at a budget that can't be checked"
		}
		return "every provider at its budget"
	}
	if spendOnly(ws) {
		return "every key at its spend cap"
	}
	if unread(ws) {
		return "every account at its usage cap or its usage unread"
	}
	switch capped, noCredits := heldBy(ws); {
	case !noCredits:
		return "every account at its usage cap"
	case !capped:
		return "every account held: set not to spend " + notSpent(ws)
	}
	return "every account held: at its usage cap or set not to spend " + notSpent(ws)
}

// unread says whether one of ws is held as its usage can't be told
// (carefulDoubt).
func unread(ws []Weighed) bool {
	for _, w := range ws {
		if w.Capped > 0 && w.Unread != "" {
			return true
		}
	}
	return false
}

// creditsHeld are those of cs held only as they won't spend their
// credits: out of their allowance at the vendor's own 100%, where one
// that spends its resets by itself spends one (codex_autoreset.go). One
// held at the user's cap never does.
func creditsHeld(cs []candidate) []candidate {
	var out []candidate
	for _, c := range cs {
		if c.capped != nil && c.capped.noCredits {
			out = append(out, c)
		}
	}
	return out
}

// capHeldOnly are those of cs held at the usage cap the user set on them,
// not for credits they won't spend: a conversation kept strictly on one
// goes on there past the cap (provider.AffinityStrict, #1797).
func capHeldOnly(cs []candidate) []candidate {
	var out []candidate
	for _, c := range cs {
		if c.capped != nil && !c.capped.noCredits && c.capped.spend == nil {
			out = append(out, c)
		}
	}
	return out
}
