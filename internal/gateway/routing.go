package gateway

// Routing spreads a provider's requests over the keys or accounts it has
// on (see provider.Provider.Routing): smartly, in order, in turn, or the
// least used first. Whichever goes first, a key that suits the request
// still goes before one that doesn't, and one resting after a failure
// waits at the back for as long as its failure says: out of credit for
// half an hour, out of quota until it says it resets — or, for a
// subscription, until the window it filled does — rate limited until it
// says to try again, and otherwise a minute, longer each time it fails
// again. A rest's length and what set it go into the trace as they are, so
// what the Routing page says is when the account really comes back.

import (
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/routes"
	"github.com/yetone/magpie/internal/provider"
	providercodex "github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/settings"
)

// usageHalfLife is how fast the tokens a key served stop counting against
// it when choosing by use: half of them after an hour.
const usageHalfLife = time.Hour

var routed = struct {
	sync.Mutex
	used     map[string]tokenUse // candidate restKey → tokens it served
	failures map[string]int      // candidate restKey → failures since it last answered
	slow     map[string]slowRun  // candidate restID → its slow starts since it last answered (restSlow)
	// candidate restID → its overloads in a row since it last answered
	// (restOverload)
	overloads map[string]slowRun
	answered  map[string]time.Time // provider ID → when one of its candidates last answered (answeringLately)
}{used: map[string]tokenUse{}, failures: map[string]int{}, slow: map[string]slowRun{}, overloads: map[string]slowRun{}, answered: map[string]time.Time{}}

// slowRun is a model's slow starts in a row on one account or key, and
// when the last of them was.
type slowRun struct {
	n  int
	at time.Time
}

type tokenUse struct {
	n  float64
	at time.Time
}

func (u tokenUse) now(t time.Time) float64 {
	return u.n * math.Exp2(-t.Sub(u.at).Seconds()/usageHalfLife.Seconds())
}

// served counts what a candidate just answered against it, by who it is:
// rest for a key, an account by its user whichever the agent is signed in
// to (restKey, as key is), so a switch doesn't hand one account's count to
// another (#209).
func served(rest, key string, tokens int) {
	if tokens <= 0 {
		tokens = 1 // it answered, whether or not it said how much
	}
	now := time.Now()
	routed.Lock()
	routed.used[rest] = tokenUse{routed.used[rest].now(now) + float64(tokens), now}
	delete(routed.failures, rest)
	routed.Unlock()
	clearRest(key)
	probeAnswered(key)
}

// servedCandidate records an answer and ends both the provider's rest and,
// when it has one, the candidate's model-specific rest.
func servedCandidate(c candidate, tokens int) {
	served(c.restKey(), c.restKey(), tokens)
	routed.Lock()
	routed.answered[c.p.ID] = time.Now()
	routed.Unlock()
	provider.NoteServed(c.p, time.Now())
	provider.Unretire(c.p.ID, c.model) // back in service, if it was said retired
	if id := c.restID(); id != c.restKey() {
		routed.Lock()
		delete(routed.failures, id)
		delete(routed.slow, id)
		delete(routed.overloads, id)
		routed.Unlock()
		clearRest(id)
	}
}

func init() {
	provider.OnRenewed(renewed)
	provider.OnStarted(restarted)
	provider.OnEased(eased)
	providercodex.OnCredits(creditsKnown)
}

var allowances = provider.Allowances

// Shares of an allowance past which an account is kept for when the others
// can't take a request (routes.LowShare, routes.UsedShare).
const (
	lowShare  = routes.LowShare
	usedShare = routes.UsedShare
)

// route orders one provider's candidates as its routing says.
func route(p provider.Provider, cs []candidate, model string, from provider.Protocol) []candidate {
	cs, _ = weigh(p, cs, model, from)
	return cs
}

// weighing is what one provider's candidates were ordered by: the share of
// its allowance each account has used and when that renews, and the tokens
// each served lately. The routing trace shows the same.
type weighing struct {
	lefts map[allowanceKey]left // the allowance of each account and model

	tokens map[string]float64 // least used: tokens each served lately

	// free is each seat's model costing nothing there, by rest key: filled
	// only when the routing weighs by it (routes.Strategy.ByFree)
	free map[string]bool

	// expires is when each free seat's quota is first lost (routes.Expires),
	// by rest key: filled only when the routing weighs by plan
	// (routes.Strategy.ByPlan, Free quota by expiry), a paid seat's too
	// when it weighs by price as well (Free, then cheapest)
	expires map[string]time.Time

	// speed is each seat's speed lately, by restID (a group's heads can
	// be two models on one key): filled only when the routing weighs by
	// it (routes.Strategy.BySpeed)
	speed map[string][2]float64

	// price is what each seat's model costs at the request's time, by
	// restID (a group's heads can be two models on one key): filled only
	// when the routing weighs by it (routes.Strategy.ByPrice)
	price map[string]seatPrice

	// behind is the accounts on credits weigh put after the others
	// (creditsBehind), by rest key
	behind map[string]bool
	// window is each seat's model's context window, by restID: filled
	// only when the routing weighs by it (routes.Strategy.ByWindow)
	window map[string]int
}

// seatPrice is a seat's price at the request's time, as Cheapest weighed
// it and the trace tells it: a million tokens in and a million out, and
// whether that is its vendor's peak-hour price.
// priceClock is the hour Cheapest prices at; a test holds it.
var priceClock = time.Now

type seatPrice struct {
	in, out, cache float64
	peak           bool
}

type allowanceKey struct {
	rest, model string
}

func (c candidate) allowanceKey() allowanceKey {
	return allowanceKey{c.rest, c.model}
}

type left struct {
	used float64
	// freePlan: a Remote magpie's member whose card is of an account
	// signed in to a free plan there (provider.RemoteSeat); this
	// magpie's own accounts are told by Account.Plan
	freePlan bool
	// weekLow: used is at lowShare or more for its budget windows alone,
	// no rate cap of it near full (Allowance.CapUsed, routes.Seat.WeekLow)
	weekLow bool
	renews  []time.Time
	// fullest: when the window used is the share of renews
	// (Allowance.Fullest), zero when not known
	fullest time.Time
	// fullestName: that window's name, when more than one counts the model
	fullestName string
	soon        []time.Time // renews as Smart ranks them (Allowance.Renewal)
	// unreached: how many of soon's windows Smart passes over, as they
	// can't be used up before they renew any more (Allowance.Unreached)
	unreached int
	lapsing   float64   // points of used lost soon unspent (Allowance.Lapsing)
	lapse     time.Time // when the soonest of what is left is lost (Allowance.Lapse)
	pace      float64   // weekly pace: share of its week left per hour until it renews
	due       time.Time // when the window that pace went by renews; zero when not known
	// restarts: when an auto-used reset starts its windows again
	// (Allowance.Restarts), zero when none will; dueRestart: due is that,
	// sooner than the window renews by itself; dueExpiry: due is when
	// credits in it expire, sooner than it renews (Allowance.Pace)
	restarts              time.Time
	dueRestart, dueExpiry bool
	// dueShort: pace went by a short window beside the week, due is when
	// it renews and dueLeft its own share left then (Allowance.PaceShort)
	dueShort bool
	dueLeft  float64
	// the count used is the share of, when the vendor counts it so
	// (Allowance.Count): amount of of, in unit
	amount, of float64
	unit       string
	// credits: a Codex account that goes on on its credits once its
	// allowance is used up (spendsCredits); first: one set to spend them
	// before another account (provider.CodexCreditsFirst)
	credits, first bool
	// bal is a prepaid wallet's balance in balUnit (Allowance.Left,
	// #3950); balIn says whose wallet it is, provider and unit, and is
	// empty when no balance was told: routes.Seat.LeftIn
	bal            float64
	balUnit, balIn string
}

// learns: c is a subscription whose allowance isn't known yet, of an agent
// that tells it as it answers (Claude Code's rate_limit_event; a ChatGPT
// account's x-codex-* headers, provider.NoteCodexLimits). A Codex account
// only while it hasn't answered lately (codex.Answered): its reply makes it
// known when it tells the week, and one that told nothing isn't sent
// every request first. Not known and kept after those known, an account
// whose usage can't be read was never sent one, under Use before expiry
// (a whole week ahead of it) and Smart alike (peterpark8527 on Discord).
func learns(c candidate, lefts map[allowanceKey]left) bool {
	if _, known := lefts[c.allowanceKey()]; known || c.p.Account == nil {
		return false
	}
	switch c.p.Account.Agent {
	case "claude":
		return true
	case "codex":
		// only behind one known: of accounts none known, the order stands,
		// and no week is started before it is needed
		return len(lefts) > 0 && !codex.AnsweredLately(c.p.Account.UsageAgent(), c.p.Account.User, time.Now())
	}
	return false
}

// weigh orders one provider's candidates as its routing says, and tells
// what it went by: a plugin's accounts gone on past their windows on
// credits behind the others (creditsBehind), unless the user picks the
// account; with Sink on, those rate limited with quota left behind the
// others (sink.go). A group's heads keep the group's order: a member's
// trial is spent before the next member.
func weigh(p provider.Provider, cs []candidate, model string, from provider.Protocol) ([]candidate, weighing) {
	return weighAs(p, cs, model, from, false)
}

// weighAs is weigh, dry for a preview (PlanGroup): the routing's strategy
// orders cs from its pool's state and changes none of it (routes.Peek),
// another magpie's card isn't asked for again, and a strategy a plugin
// registered isn't run — it may keep state of its own — so its pool is
// left in its listed order.
func weighAs(p provider.Provider, cs []candidate, model string, from provider.Protocol, dry bool) ([]candidate, weighing) {
	cs, wg := weighRouted(p, cs, model, from, dry)
	if p.Routing != provider.Manual && !strings.HasPrefix(p.ID, provider.GroupPrefix) {
		cs, wg.behind = behindOthers(cs, time.Now())
	}
	if sinks(p.Sink, p.Routing) {
		cs = sinkLast(cs)
	}
	return cs, wg
}

// routingOf is how a pool routed so is routed now. A routing no strategy
// serves (routes.Find: plugins/rotation off) is its listed order, In
// order's, and so is what the core does for one besides ordering it: a
// turn's mark, spreading a group's sessions, sending the rate limited back
// and a group's heads.
func routingOf(routing string) string {
	if routing == "" || routing == provider.Manual || routes.Served(routing) {
		return routing
	}
	return provider.Ordered
}

// keepsWeek: routed so, a pool keeps an account running low on its week
// alone with those that have room (routes.Seat.WeekLow): Smart, Use
// before expiry and Before expiry, one by one (which picks as Use before
// expiry does), which spend what a reset would lose.
func keepsWeek(routing string) bool {
	r := routingOf(routing)
	return r == "" || r == provider.Pace || r == provider.PaceDrain
}

// goesRound: routed so, a pool goes round by itself (in turn, by weight),
// so its first is marked as the turn's and the rate limited aren't sent
// back.
func goesRound(routing string) bool {
	r := routingOf(routing)
	return r == provider.Rotate || r == provider.Weighted
}

// weighRouted is weigh by the routing alone.
func weighRouted(p provider.Provider, cs []candidate, model string, from provider.Protocol, dry bool) ([]candidate, weighing) {
	var wg weighing
	if len(cs) == 0 {
		return cs, wg
	}
	// each account's own agent's: a group weighs accounts of several. One
	// alone is weighed against nobody, but what it has left is still
	// told: the Routing page shows it (#1016)
	known := map[string]map[string]provider.Allowance{}
	now := time.Now()
	wg.lefts = map[allowanceKey]left{}
	for _, c := range cs {
		var a provider.Allowance
		var ok, free bool
		whose := c.p.ID       // whose wallet a balance is in
		m := c.windowsModel() // the model as its allowance counts it
		if c.p.IsRemoteMagpie() {
			// another magpie's: by the card of its provider serving the
			// model there, as last read from it (#6708, zzh11223311 on X);
			// read again in the background only when there is another to
			// weigh it against
			a, m, free, ok = remoteSeat(c.p, c.model, len(cs) > 1 && !dry)
		} else if c.p.Account == nil {
			// a key that reads its own windows is weighed by them as an
			// account is; any other key isn't known
			a, ok = keyAllowance(c.p)
		} else {
			ag := c.p.Account.UsageAgent()
			whose = ag
			if _, had := known[ag]; !had {
				known[ag] = allowances(ag)
			}
			a, ok = known[ag][c.p.Account.User]
		}
		if ok {
			u, r := a.For(m, now)
			pc, due := a.Pace(m, now)
			amt, of, unit := a.Count(m, now)
			rs := a.Restarts(now)
			l := left{used: u, renews: r, fullest: a.Fullest(m, now), fullestName: a.FullestName(m, now), soon: a.Renewal(m, now), unreached: a.Unreached(m, now), lapse: a.Lapse(m, now), lapsing: a.Lapsing(m, now), pace: pc, due: due, amount: amt, of: of, unit: unit,
				restarts: rs, dueRestart: !rs.IsZero() && due.Equal(rs), credits: spendsCredits(c.p, a)} // one not known counts as unused
			l.dueExpiry = !l.dueRestart && !l.lapse.IsZero() && due.Equal(l.lapse)
			l.dueLeft, l.dueShort = a.PaceShort(m, now)
			l.weekLow = u >= lowShare && u < usedShare && a.CapUsed(m, now) < lowShare
			l.first = l.credits && c.p.Account.UsageAgent() == "codex" && provider.CodexCreditsFirst(c.p.Account.User)
			if b, bu, has := a.Left(m); has {
				// a wallet's figure is weighed only against the same
				// provider's in the same unit (routes.Seat.LeftIn)
				l.bal, l.balUnit, l.balIn = b, bu, whose+"\x00"+bu
			}
			l.freePlan = free
			wg.lefts[c.allowanceKey()] = l
		}
	}
	if len(cs) < 2 {
		return cs, wg
	}
	// the routing's strategy orders them (internal/gateway/routes): Smart, or one
	// a plugin registered; one not registered leaves them in their order
	st, ok := routes.Find(p.Routing)
	if ok && dry {
		st, ok = builtinStrategy(p.Routing)
	}
	if !ok {
		return cs, wg
	}
	seats := make([]routes.Seat, len(cs))
	routed.Lock()
	for i, c := range cs {
		l, known := wg.lefts[c.allowanceKey()]
		pace := l.pace
		if !known && c.p.Account != nil {
			pace = provider.FreshPace
		}
		seats[i] = routes.Seat{Key: c.rest, Account: c.p.Account != nil, Known: known, Learns: learns(c, wg.lefts),
			Used: l.used, WeekLow: l.weekLow, Soon: l.soon, Unreached: l.unreached, Lapse: l.lapse, Lapsing: l.lapsing, Pace: pace, Weight: keyWeight(c), Resting: resting(c), Tokens: routed.used[c.restKey()].now(now), Credits: l.credits, First: l.first,
			Trial: l.credits && c.p.Account != nil && strings.HasPrefix(c.p.Account.UsageAgent(), "plugin:"),
			Left:  l.bal, LeftIn: l.balIn, Spent: spentRest(c), Lead: c.p.UseFirst}
	}
	routed.Unlock()
	if st.ByUse {
		wg.tokens = map[string]float64{}
		for i, c := range cs {
			wg.tokens[c.rest] = seats[i].Tokens
		}
	}
	if st.ByFree {
		// only a routing that weighs by it pays for working it out: it
		// reads each candidate's provider list (provider.FreeModel)
		wg.free = map[string]bool{}
		for i, c := range cs {
			free := c.p.FreeModel(c.model)
			seats[i].Free, wg.free[c.rest] = free, free
		}
	}
	if st.ByPlan {
		// an account's plan as its vendor or plugin named it
		// (Account.Plan): a free one is spent before a paid one, and the
		// trace tells it free with when its quota is first lost
		if wg.free == nil {
			wg.free = map[string]bool{}
		}
		wg.expires = map[string]time.Time{}
		for i, c := range cs {
			seats[i].FreePlan = c.p.Account != nil && provider.FreePlan(c.p.Account.Plan) || wg.lefts[c.allowanceKey()].freePlan
			if seats[i].FreePlan {
				wg.free[c.rest] = true
			}
			// and a paid one's too where its price is weighed with it
			// (Free, then cheapest: of two alike, the soonest lost first)
			if wg.free[c.rest] || st.ByPrice {
				if t := routes.Expires(seats[i]); !t.IsZero() {
					wg.expires[c.rest] = t
				}
			}
		}
	}
	if st.BySpeed {
		// a map lookup each (speed.go): what was measured as answers
		// ended, never the usage history
		wg.speed = map[string][2]float64{}
		for i, c := range cs {
			seats[i].TTFT, seats[i].TPS = speedOf(c, now)
			wg.speed[c.restID()] = [2]float64{seats[i].TTFT, seats[i].TPS}
		}
	}
	if st.ByPrice {
		// priced as Usage would count a call made now: the hour decides
		// a peak-billed vendor's price and a rate window's (provider.PriceAt)
		set, at := settings.Shared(), priceClock()
		wg.price = map[string]seatPrice{}
		for i, c := range cs {
			pr, ok := c.p.PriceAt(set, c.model, at)
			if !ok {
				continue
			}
			peak := pr.Peak.At(at)
			pr = pr.In(at)
			seats[i].Priced, seats[i].Cost, seats[i].CacheCost = true, pr.Input+pr.Output, pr.CacheRead
			wg.price[c.restID()] = seatPrice{in: pr.Input, out: pr.Output, cache: pr.CacheRead, peak: peak}
		}
	}
	if st.ByWindow {
		// the window: the provider's own, else the catalog's (windowIn);
		// roomy has already left out those that can't take the request
		// at all (roomIn: a ChatGPT account takes up to its list's max)
		served := sync.OnceValue(provider.Served)
		wg.window = map[string]int{}
		for i, c := range cs {
			seats[i].Window = windowIn(served, c.p, c.model)
			wg.window[c.restID()] = seats[i].Window
		}
	}
	pool := p.ID
	if dry {
		pool = routes.Peek(pool)
	}
	order := routes.Apply(st, pool, seats)
	out := make([]candidate, 0, len(cs))
	for _, i := range order {
		out = append(out, cs[i])
	}
	if st.BySpeed && !dry {
		// a request Speed first counted toward its next probe: each
		// candidate says so, for affinity to take it back (speedKept)
		if counted, probed := routes.Probing(seats, order); counted {
			for i := range out {
				out[i].probes = append(slices.Clip(out[i].probes), speedProbe{pool: pool, probed: probed, lead: probed && i == 0})
			}
		}
	}
	cs = out
	if st.Exact {
		return cs, wg
	}
	if p.Account == nil {
		sort.SliceStable(cs, func(i, j int) bool { return keyFit(cs[i].p, cs[i].model, from) < keyFit(cs[j].p, cs[j].model, from) })
	}
	return cs, wg
}
