package gateway

// Fallback: a provider can name models to use when it can't take a request
// — a coding plan out of quota, a rate limit, an overloaded or failing
// vendor. The request goes to the next one only while none of the reply has
// been sent, so an agent sees one clean answer from whoever gave it, never a
// half from each. A provider that just failed that way waits at the back of
// the line for a minute, rather than costing every request a doomed try.
//
// A provider with several keys on is several candidates, one per key, in
// order, and so is a subscription with several accounts on: when one
// account runs out, the next account of the same provider takes the
// request before any fallback model does. A key can be made for one
// protocol only, as some relays hand them out; see perKey.

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

const fallbackCooldown = time.Minute

// groupBudget is how long a group's serial walk may wait on members that
// are slow to start, in all: below the 600s a client gives up at, so the
// error comes from magpie and names the budget, and no member is blamed
// for the client hanging up first (#5113). A var for tests.
var groupBudget = 540 * time.Second

type candidate struct {
	p     provider.Provider
	model string
	rest  string // what rests after a failure: the provider, or one of its keys
	// effort is the reasoning the group's member it is of is fixed at
	// ("provider/model:low"); "" for one that follows the agent or the group
	effort string
	// levels are the reasoning levels the member follows the agent among
	// (Member.Levels, "provider/model:low+high"): what the agent asks is
	// sent at the nearest of them. nil for one fixed or following the group.
	levels []string
	// effortMap is, for a member following the group, the level it sends
	// in place of the one asked for (Member.EffortMap); nil sends it as
	// asked
	effortMap map[string]string
	// fast is set on a member the group sends in its vendor's fast mode
	// (Group.Fast); ultra on an agent's fast pick sent Ultrafast (#1954)
	fast, ultra bool
	// rank is its place in its provider's own list of accounts or keys,
	// the order the provider's page shows and a drag sets (#217)
	rank int
	// capped is set on an account left out as held at its usage cap
	capped *capHold
	// letPast is set on an account a reset was just spent for
	// (autoReset): let in past its usage cap on purpose, so not held
	// there as it is tried though a reading still says it is at it.
	// Another account at its cap as its try begins came to it after it
	// was planned, and is held (#6958)
	letPast bool
	// pastCap is set on one at or past the usage cap set on it, which
	// holds no request that passes the caps (provider.Provider.CapsPassed)
	pastCap bool
	// noURL is the protocol its provider's keys are all set to that the
	// provider has no URL for (#1702): the provider is tried whole, on the
	// URLs it has, and the routing trace says why
	noURL provider.Protocol
	// seats are its places in the rounds of the groups routed by weight
	// it is in (weightedUnits), for affinity to charge the member that
	// keeps a conversation (weightedKept)
	seats []wrrSeat
	// probes are the pools routed Speed first whose orders counted the
	// request toward their next probe (routes.Probing), for affinity to
	// take back when it keeps a conversation where it was (speedKept)
	probes []speedProbe
	// firstToken is the FirstToken of the innermost group of those the
	// member is in that sets one (#2246): a group in a group times its own
	// members' first tokens, the group asked for only those that set none
	firstToken int
	// patience is the Patience of the innermost group of those the member
	// is in that sets one (#2410): a group in a group waits out its own
	// members' busy failures, the group asked for only those that set none;
	// 0 falls back to the asked group's Waits, PatienceOff skips replan
	patience int
	// member is the member of the group asked for it is of, as the group
	// spells it (Member.Path[0]): a group in the group is one member.
	// place is that member's place in the group's list, 1 for its first,
	// 0 for one not of a group (planGroup): what the user put first is
	// what a member listed after it stands in for (standsInFor)
	member string
	place  int
	// redact is what the groups the member is in say of masking
	// (Member.Masking): "" for one that is in none, or none says
	redact string
	// reserve is set, to the provider's AtOnce, on an account or key held
	// back past the first that many (keepAtOnce): tried after them, never
	// given a request for want of a slot (laneMate) nor kept on by a
	// conversation (affine)
	reserve int
	// off is an account or key the user turned off, sent a request pinned
	// to it (pinOff): its failure rests nothing, as a test sent to it
	// writes nothing, and routing goes on leaving it out
	off bool
	// everyOne is set on one only the fallbacks every provider goes on
	// to (settings' Fallback) reached: the routing groups the user built
	// around the model asked come before it (onlyEveryOnes)
	everyOne bool
}

// onlyEveryOnes says nothing in cs is the provider's own nor one of its
// own fallbacks: none, or only those every provider falls back to.
func onlyEveryOnes(cs []candidate) bool {
	return !slices.ContainsFunc(cs, func(c candidate) bool { return !c.everyOne })
}

// unmasked says a request to the try goes as written: its groups say so,
// or none says otherwise and its provider is set to (provider.UnmaskedBy).
func (c candidate) unmasked() bool { return provider.UnmaskedBy(c.redact, c.p) }

// label names a candidate in a call's record: the provider, and the
// account or key when it has several on, as each is shown (AccountShown,
// KeyShown). Display only: nothing matches on it.
func (c candidate) label() string {
	if c.rest == c.p.ID {
		return c.p.ID
	}
	if c.p.Account != nil {
		return c.p.ID + " (" + c.p.AccountShown(c.p.Account.User) + ")"
	}
	return c.p.ID + " (" + provider.KeyShown(c.p.KeyName, c.p.Key) + ")"
}

// restKey is what a candidate rests by: an account by its user, whether
// or not the agent is signed in to it — magpie can sign Codex in to the
// next account when the one it is on is out, and the one out stays out.
func (c candidate) restKey() string {
	if a := c.p.Account; a != nil && a.User != "" {
		return c.p.ID + "@" + strings.ToLower(a.User)
	}
	return c.rest
}

// seat is the candidate as one of a group's members has it: its key or
// account, the model, and the effort the member is fixed at.
func (c candidate) seat() string {
	return provider.WithMemberEffort(c.rest+"/"+c.model, cmp.Or(c.effort, strings.Join(c.levels, "+")))
}

func (c candidate) isOpenRouterFree() bool {
	return c.p.VendorPreset() == "openrouter" && strings.HasSuffix(c.model, ":free")
}

// restID is the candidate's model's own rest key: a free OpenRouter
// model's, whose rate limit is its free-tier limit, a subscription's, out
// of a pool of its allowance that counts some models only (pooled), and
// any key's or account's model its vendor said it doesn't serve it
// (modelRefused). An account-level rest stays on restKey.
func (c candidate) restID() string {
	return c.restKey() + "/" + c.model
}

// pooled says whether the candidate's subscription, refused for its
// allowance, is out for its model alone (provider.Allowance.Pooled).
func (c candidate) pooled(now time.Time) bool { return c.pooledIn(allowances, now) }

// pooledIn is pooled with the account's windows read through read.
func (c candidate) pooledIn(read func(string) map[string]provider.Allowance, now time.Time) bool {
	if c.p.Account == nil {
		return false
	}
	return read(c.p.Account.UsageAgent())[c.p.Account.User].Pooled(c.windowsModel(), provider.SpentShareOf(c.p.Routing), now)
}

// who is the key or account itself, however many the provider has on: a
// provider's one key rests as the provider, and as itself once another
// is added, and a conversation it answered stays with it all the same.
// An account is its user, signed in to or not: rest names the one the
// agent is on by the provider's id alone, which a switch of the agent's
// account hands to another (#209).
func (c candidate) who() string {
	if c.p.Account == nil && c.p.Key != "" {
		return c.p.ID + "#" + provider.KeyID(c.p.Key)
	}
	return c.restKey()
}

// remoteUpstream is, for a remote magpie's model, the provider there that
// serves it, its id's first part (anthropic of anthropic/claude-…), or a
// group of the remote's, its whole id; "" for any other provider's model,
// and for a remote's model named without one. The remote magpie is one
// key here, but each of its providers is a vendor of its own, with its
// own cache and its own seals (fremontdango on Discord: a group of one
// model from two of the remote's providers kept a conversation on the
// second when the first was resting, as one account, where the same
// group on the remote moved it as gone).
func remoteUpstream(p provider.Provider, model string) string {
	if !p.IsRemoteMagpie() {
		return ""
	}
	if strings.HasPrefix(model, provider.GroupPrefix) {
		return model
	}
	up, _, _ := strings.Cut(model, "/")
	if up == model {
		return ""
	}
	return up
}

// vendor is who as the vendor a conversation is with knows it: the key or
// account, and behind a remote magpie the provider there (remoteUpstream).
// What a vendor keeps of a conversation — its cache, the reasoning and
// compactions it sealed — goes by it; what the user limits on the key
// here — its lanes, requests a minute — still goes by who.
func (c candidate) vendor() string {
	if up := remoteUpstream(c.p, c.model); up != "" {
		return c.who() + ">" + up
	}
	return c.who()
}

// sameVendor says whether c is with the vendor that who, asked for model,
// was: the same key or account, and behind a remote magpie the same
// provider there. With no model known (an answer the usage log has) it
// is the key or account alone.
func (c candidate) sameVendor(who, model string) bool {
	return c.who() == who && (model == "" || remoteUpstream(c.p, c.model) == remoteUpstream(c.p, model))
}
