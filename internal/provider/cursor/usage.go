package cursor

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// cursorBase is Cursor's API; a var so tests can point it elsewhere.
var API = "https://api2.cursor.sh"

// Period is GetCurrentPeriodUsage's reply (Connect JSON).
type Period struct {
	BillingCycleEnd  string   `json:"billingCycleEnd"` // epoch millis
	AutoBucketModels []string `json:"autoBucketModels"`
	PlanUsage        *struct {
		Auto  float64 `json:"autoPercentUsed"`
		API   float64 `json:"apiPercentUsed"`
		Total float64 `json:"totalPercentUsed"`
	} `json:"planUsage"`
	SpendLimitUsage *cursorSpend `json:"spendLimitUsage"`
}

// cursorSpend is the period's on-demand spend, in cents. IndividualLimit
// is nil when the user has no limit of their own.
type cursorSpend struct {
	IndividualUsed  json.Number  `json:"individualUsed"`
	IndividualLimit *json.Number `json:"individualLimit"`
	LimitType       string       `json:"limitType"`
	PooledLimit     json.Number  `json:"pooledLimit"` // an int64 string
	PooledUsed      json.Number  `json:"pooledUsed"`
}

// HardLimit is GetHardLimit's reply: the on-demand limit, in dollars.
type HardLimit struct {
	HardLimit           float64 `json:"hardLimit"`
	NoUsageBasedAllowed bool    `json:"noUsageBasedAllowed"`
}

// onDemand is what Cursor still serves once the included usage is
// spent: kind is "fixed" (up to limit dollars), "unlimited", "disabled" or
// "unavailable" (not known). mine is the member's own spend when used is
// their team's pool's (pool is set).
type onDemand struct {
	Kind              string
	Used, Limit, Mine float64 // dollars
	Pool              bool
}

// OnDemandOf derives the On-demand state as cursor-agent 2026.10.01's
// usage view does (usage-data.ts), and as the plugin's onDemandOf: from the
// period's spendLimitUsage and, where that sets no limit of the user's,
// GetHardLimit's reply (nil when it couldn't be read). A team member with
// no limit of their own spends the team's pool, which cursor-agent's view
// calls unlimited but which runs out at pooledLimit for the whole team
// (#1868): that is a fixed limit on the pool's spend.
func OnDemandOf(p Period, hard *HardLimit) onDemand {
	num := func(n json.Number) float64 { f, _ := n.Float64(); return f }
	s := p.SpendLimitUsage
	if s == nil {
		s = &cursorSpend{}
	}
	used := num(s.IndividualUsed) / 100
	var own *onDemand
	if s.IndividualLimit != nil {
		if l := num(*s.IndividualLimit); l > 0 {
			own = &onDemand{Kind: "fixed", Used: used, Limit: l / 100}
		} else {
			own = &onDemand{Kind: "disabled", Used: used}
		}
	}
	if s.LimitType == "team" {
		switch {
		case own != nil:
			return *own
		case hard != nil && (hard.NoUsageBasedAllowed || hard.HardLimit <= 0):
			return onDemand{Kind: "disabled", Used: used}
		case num(s.PooledLimit) > 0:
			return onDemand{Kind: "fixed", Used: num(s.PooledUsed) / 100, Limit: num(s.PooledLimit) / 100, Mine: used, Pool: true}
		case hard != nil:
			return onDemand{Kind: "unlimited", Used: used}
		}
		return onDemand{Kind: "unavailable", Used: used}
	}
	switch {
	case hard == nil && own != nil:
		return *own
	case hard == nil:
		return onDemand{Kind: "unavailable", Used: used}
	case hard.NoUsageBasedAllowed:
		return onDemand{Kind: "disabled", Used: used}
	case hard.HardLimit >= 2147483647:
		return onDemand{Kind: "unlimited", Used: used}
	case hard.HardLimit > 0:
		return onDemand{Kind: "fixed", Used: used, Limit: hard.HardLimit}
	}
	return onDemand{Kind: "disabled", Used: used}
}

// Dollars says a dollar amount to the cent, thousands grouped, as the
// plugin does: a team's pool runs to six figures ($451,200.00).
func Dollars(d float64) string {
	s := strconv.FormatFloat(math.Abs(d), 'f', 2, 64)
	whole, cents, _ := strings.Cut(s, ".")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	if d < 0 && s != "0.00" {
		return "-$" + whole + "." + cents
	}
	return "$" + whole + "." + cents
}

// PoolBase names a model's family: lower case, without cursor- and
// the effort and speed the CLI adds to it.
func PoolBase(model string) string {
	model = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(model)), "cursor-")
	for {
		b := cursorVariant.ReplaceAllString(model, "")
		if b == model {
			return model
		}
		model = b
	}
}

// Cursor's autoBucketModels can lag model releases: it still omitted Grok
// 4.6/4.7 when the published Cursor Models pool already included them.
// Keep those documented families alongside the server's exact model list.
// See https://cursor.com/docs/models-and-pricing.
func FirstPartyModel(model string) bool {
	model = strings.TrimPrefix(model, "cursor-")
	if model == "default" || model == "composer" || strings.HasPrefix(model, "composer-") {
		return true
	}
	for _, base := range []string{"grok-4.5", "grok-4.6", "grok-4.7"} {
		if model == base || strings.HasPrefix(model, base+"-") {
			return true
		}
	}
	return false
}
