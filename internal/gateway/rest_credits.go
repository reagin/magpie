package gateway

import (
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/provider"
)

// full is when a subscription — or a key that reads its own windows —
// whose allowance, as last known, has a window used up for the
// candidate's model renews; zero otherwise. Used up is all but
// (usedShare), except In order: there an account at 98% is still tried in
// its turn, and one that fails then isn't benched until its week renews
// unless the vendor said it was out (#530). A Codex account that goes on
// on its credits is never: a window used up doesn't stop it (onCredits);
// nor is a key whose vendor goes on past its windows on a balance it
// holds (Kimi Code's booster, #5721).
func (c candidate) full(now time.Time) time.Time {
	a, _ := c.allowance()
	if spendsCredits(c.p, a) || c.p.Account == nil && a.OnCredits() {
		return time.Time{}
	}
	full := a.Full(c.windowsModel(), provider.SpentShareOf(c.p.Routing), now)
	// a Claude account Claude Code said is out for the model's family
	// alone ("You've hit your Fable limit", claude-limits.json: from the
	// warm-up, a /usage run or a refusal it wrote) is full for that
	// family's models till the reset it named, and not for the others
	if acct := c.p.Account; acct != nil && acct.UsageAgent() == "claude" {
		if t := provider.ClaudeModelOutUntil(acct.User, c.model, now); t.After(full) {
			full = t
		}
	}
	return full
}

// onCredits: c is a Codex account that goes on past its allowance on its
// credits, as its last reading says, and the user lets it spend them
// (provider.CodexCredits): its allowance used up, the vendor spends the
// credits, so it isn't benched until the window renews (豆子 on Discord).
func (c candidate) onCredits() bool {
	a, _ := c.allowance()
	return spendsCredits(c.p, a)
}

// creditsAgain says whether c, refused with status and body, is asked
// again at once: a Codex account on its credits (onCredits) that the
// vendor said is out of its allowance. At the moment a window is used
// up ChatGPT may refuse the turn before it goes on to the credits; the
// next request is answered on them. A plugin's account held past that
// moment (creditsHeld) is not.
func creditsAgain(c candidate, status int, body []byte) bool {
	return status == http.StatusTooManyRequests && failure(status, body) == failQuota && c.onCredits() && !c.creditsHeld(time.Now())
}

// creditsRefusedAgain: c is a plugin's account on its credits (onCredits)
// refused out of quota once more after the moment's rest the last such
// refusal took ("credits") is over, with no answer between (clearRest
// drops that rest's note). ChatGPT answers the next turn on the credits;
// a plugin's vendor may keep refusing till the window renews, with
// credits held: the user turned its auto-deduct off, or the credits
// don't pay for the model (#9534). Asked every minute, it was refused
// every minute till then. Read under the rest's id, the model's for a
// refusal that names it, as for the account's.
func (c candidate) creditsRefusedAgain(now time.Time) bool {
	if c.p.Account == nil || !strings.HasPrefix(c.p.Account.UsageAgent(), "plugin:") || !c.onCredits() {
		return false
	}
	restingUntil.Lock()
	defer restingUntil.Unlock()
	for _, id := range []string{c.restKey(), c.restID()} {
		r, ok := restingUntil.note[id]
		until, had := restingUntil.m[id]
		if ok && had && r.Why == failQuota && r.By == "credits" && !now.Before(until) {
			return true
		}
	}
	return false
}

// creditsStanding is when the moment's rest ("credits") of c, a plugin's
// account, ends while it still stands; zero otherwise.
func (c candidate) creditsStanding(now time.Time) time.Time {
	if c.p.Account == nil || !strings.HasPrefix(c.p.Account.UsageAgent(), "plugin:") {
		return time.Time{}
	}
	restingUntil.Lock()
	defer restingUntil.Unlock()
	for _, id := range []string{c.restKey(), c.restID()} {
		r, ok := restingUntil.note[id]
		if until, had := restingUntil.m[id]; ok && had && r.Why == failQuota && r.By == "credits" && now.Before(until) {
			return until
		}
	}
	return time.Time{}
}

// creditsWindow is, for a plugin's account refused on its credits again
// (creditsRefusedAgain, again), when the window its last reading has
// used up for the model renews, read as for an account with no credits:
// full is zero for one on them. Zero otherwise.
func (c candidate) creditsWindow(again bool, now time.Time) time.Time {
	if !again {
		return time.Time{}
	}
	a, _ := c.allowance()
	return a.Full(c.windowsModel(), provider.SpentShareOf(c.p.Routing), now)
}

// creditsHeld: c is a plugin's account on its credits resting out of
// quota for longer than a moment (creditsRefusedAgain's rest): asked all
// the same, as the last one left, its refusal is not asked again at once
// (creditsAgain), as the vendor refuses it till then.
func (c candidate) creditsHeld(now time.Time) bool {
	if c.p.Account == nil || !strings.HasPrefix(c.p.Account.UsageAgent(), "plugin:") {
		return false
	}
	for _, id := range []string{c.restKey(), c.restID()} {
		if r, ok := restOf(id); ok && r.Why == failQuota && r.By != "credits" && now.Before(r.Until) {
			return true
		}
	}
	return false
}

// spendsCredits is onCredits for the account of p, whose allowance is a:
// a Codex account the user lets spend them, or a plugin's account whose
// plugin says it goes on past a window on credits it holds
// (plugin.UsageWindow.Credits).
func spendsCredits(p provider.Provider, a provider.Allowance) bool {
	if p.Account == nil || !a.OnCredits() {
		return false
	}
	ag := p.Account.UsageAgent()
	return ag == "codex" && provider.CodexCredits(p.Account.User) || strings.HasPrefix(ag, "plugin:")
}

// creditsLast: c is a Codex account on its credits (onCredits) that the
// user set to spend them only after everything else
// (provider.CodexCreditsLast), and by its last reading a window for the
// model is used up, where an account set not to spend them is held: it
// goes on on its credits now, so it is tried after every candidate that
// isn't (restLast), in its place among those that are. A call ChatGPT
// counts in no window (codex.FreeOnChatGPT) spends no credits, so it stays.
// Asked for gokoshiki on Discord: a subscription, then an API key, then
// the subscription's credits.
func (c candidate) creditsLast(now time.Time) bool {
	acct := c.p.Account
	if acct == nil || acct.UsageAgent() != "codex" || !provider.CodexCreditsLast(acct.User) || codex.FreeOnChatGPT(c.model, acct.Plan) {
		return false
	}
	return c.pastWindows(now)
}

// pastWindows: by its last reading a window of c's for the model is used
// up, where an account not let spend credits is held, and c goes on past
// it on its credits (spendsCredits).
func (c candidate) pastWindows(now time.Time) bool {
	a, _ := c.allowance()
	return spendsCredits(c.p, a) && a.CapHeld(c.windowsModel(), provider.WindowCaps{Credits: true}, now) != nil
}

// creditsBehind: c is a plugin's account gone on past its windows on
// credits it holds (pastWindows), which its vendor spends after them and
// which last longer: a Kiro trial's run a year, the plan's credits end at
// the month's reset. Its provider's accounts not so are asked before it
// (weigh), so no plan's credits are lost unspent while a trial's are spent.
func (c candidate) creditsBehind(now time.Time) bool {
	return c.p.Account != nil && strings.HasPrefix(c.p.Account.UsageAgent(), "plugin:") && c.pastWindows(now)
}

// behindOthers is cs with those on credits that go behind (creditsBehind)
// after the others with room, and before those used up with nothing to go
// on with (full), each in its order, and their rest keys.
func behindOthers(cs []candidate, now time.Time) ([]candidate, map[string]bool) {
	var ahead, behind, spent []candidate
	var keys map[string]bool
	for _, c := range cs {
		switch {
		case c.creditsBehind(now):
			behind = append(behind, c)
			if keys == nil {
				keys = map[string]bool{}
			}
			keys[c.rest] = true
		case !c.full(now).IsZero():
			spent = append(spent, c)
		default:
			ahead = append(ahead, c)
		}
	}
	if len(behind) == 0 {
		return cs, nil
	}
	return append(append(ahead, behind...), spent...), keys
}

// allowance is the candidate's allowance as last known: a subscription
// account's, or a key's own windows when magpie reads them (a sub2api
// key's limits, provider.KeyAllowance). ok is false when it isn't known.
func (c candidate) allowance() (provider.Allowance, bool) {
	if a := c.p.Account; a != nil {
		al, ok := allowances(a.UsageAgent())[a.User]
		return al, ok
	}
	return keyAllowance(c.p)
}

// windowsModel is the id c's allowance counts: an account's windows
// name the vendor's own model, even when the user lists it by another
// id; a key's quota groups name the listed model (#8661)
func (c candidate) windowsModel() string {
	if c.p.Account == nil {
		return c.model
	}
	return c.p.OwnModelID(c.model)
}
