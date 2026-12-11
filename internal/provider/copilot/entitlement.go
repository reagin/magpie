package copilot

import "strings"

// The plan and access SKU are distinct: education can share the individual
// plan without granting the model choices of a paid Pro subscription.
type Entitlement struct {
	Plan      string `json:"copilot_plan"`
	AccessSKU string `json:"access_type_sku"`
}

func (e Entitlement) Label() string {
	if e.AccessSKU == "free_educational_quota" {
		return "Education"
	}
	if e.AccessSKU == "free_limited_copilot" {
		return "Free"
	}
	if name := copilotPlans[strings.ToLower(e.Plan)]; name != "" {
		return name
	}
	if e.Plan != "" {
		return strings.ToUpper(e.Plan[:1]) + e.Plan[1:]
	}
	return ""
}

// Tier is the plan as Copilot's /models names plans in a model's
// billing.restricted_to (free, edu, pro, pro_plus, max, business,
// enterprise), "" for one magpie hasn't read or has no name for. A saved
// sign-in keeps the plan as label names it ("Pro+"), a reply from GitHub
// its copilot_plan ("individual_pro"): label reads both alike.
func (e Entitlement) Tier() string {
	return copilotTiers[strings.ToLower(e.Label())]
}

// copilotTiers is each plan label names, as /models' restricted_to names it.
var copilotTiers = map[string]string{
	"free": "free", "education": "edu", "pro": "pro", "pro+": "pro_plus",
	"max": "max", "business": "business", "enterprise": "enterprise",
}
