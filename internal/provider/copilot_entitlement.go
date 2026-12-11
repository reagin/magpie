package provider

import (
	"strings"

	"github.com/yetone/magpie/internal/provider/copilot"
)

// copilotTierOf is the plan of the account app signs in, as tier names it:
// the one kept with its sign-in, which each usage reading brings up to
// date; "" for an account kept with none.
func copilotTierOf(app copilotApp) string {
	for _, l := range sharedLogins() {
		if l.Agent == "copilot" && app.User != "" && strings.EqualFold(l.User, app.User) {
			return copilot.Entitlement{Plan: l.Plan, AccessSKU: l.AccessSKU}.Tier()
		}
	}
	return ""
}

// Refresh only an existing account still using the credential queried. A
// delayed response must not update a replacement login or create an account.
func refreshCopilotEntitlement(app copilotApp, plan, sku string) {
	if plan == "" && sku == "" {
		return
	}
	// Resolve external editor/CLI credentials before taking the shared login lock.
	own, ownOK := copilotLogin(copilot.ConfigDir())
	loginsMu.Lock()
	defer loginsMu.Unlock()
	ls := readLogins()
	for i := range ls {
		l := &ls[i]
		if l.Agent != "copilot" || !strings.EqualFold(l.User, app.User) {
			continue
		}
		current, valid := copilotSaved(*l)
		if l.own() {
			current, valid = own, ownOK
			valid = valid && strings.EqualFold(copilot.CopilotAccountName(firstNonEmpty(current.User, "GitHub"), current.Host), app.User)
		}
		if !valid || current.Token != app.Token {
			continue
		}
		if plan == "" {
			plan = l.Plan
		}
		if sku == "" {
			sku = l.AccessSKU
		}
		if l.Plan == plan && l.AccessSKU == sku {
			return
		}
		// Missing fields do not erase the last successful entitlement reading.
		if plan != "" {
			l.Plan = plan
		}
		if sku != "" {
			l.AccessSKU = sku
		}
		_ = writeLogins(ls)
		return
	}
}
