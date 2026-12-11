package provider

// Several Copilot accounts, each with its own plan's models (applemacssma
// on X: "每个ghcp账号有的模型不一样"). Copilot's /models answers each
// GitHub account with what its plan has: a Pro+ account lists models a Pro
// or Student one doesn't. The copilot provider's list was the first
// account's alone, fetched with its sign-in, so a model only another
// account had was nowhere to pick, and a model only the first had was
// sent to the others too, which answer it 400 model_not_supported. Each
// account's list is now kept of its own (accountModels), the provider's
// is what they have together, and the gateway sends a model only to the
// accounts whose list has it (Account.Lists), as Codex's ChatGPT accounts
// are served (codexPoolModels).

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/copilot"
)

// copilotPoolModels is ms, the list of the Copilot account in use first,
// user's, kept as that account's own, with the other accounts on's lists
// fetched as they are due (copilotFetchSaved) and joined to it.
func copilotPoolModels(ctx context.Context, user string, ms []catalog.Model) []catalog.Model {
	_ = catalog.SaveLive(accountModels("copilot", user), copilotBase, ms)
	copilotFetchSaved(ctx, user)
	return poolModels("copilot", ms)
}

// copilotFetchSaved asks for the models of the Copilot accounts on behind
// first, each with its own sign-in and through its own proxy. One that
// can't be asked now keeps what it listed last.
func copilotFetchSaved(ctx context.Context, first string) {
	now := copilot.SavedNow()
	type due struct {
		c  copilotLoginApp
		at time.Time
	}
	var fresh, stale []due
	copilot.SavedAsked.Lock()
	for _, c := range copilotLogins(copilot.ConfigDir()) {
		if c.Active || !c.On || strings.EqualFold(c.User, first) || c.app.Token == "" {
			continue
		}
		asked := copilot.SavedAsked.M[strings.ToLower(c.User)]
		_, at, ok := catalog.LiveShared(accountModels("copilot", c.User))
		if !ok {
			if now.Sub(asked) >= copilot.SavedRetry {
				fresh = append(fresh, due{c, at})
			}
			continue
		}
		if asked.After(at) {
			at = asked
		}
		if now.Sub(at) >= copilot.SavedListAge {
			stale = append(stale, due{c, at})
		}
	}
	sort.SliceStable(stale, func(i, j int) bool { return stale[i].at.Before(stale[j].at) })
	ask := append(fresh, stale[:min(len(stale), copilot.SavedAtOnce)]...)
	for _, d := range ask {
		copilot.SavedAsked.M[strings.ToLower(d.c.User)] = now
	}
	copilot.SavedAsked.Unlock()
	for _, d := range ask {
		ms, err := copilotModels(ViaLogin(ctx, "copilot", d.c.User), d.c.app)
		if err != nil {
			continue
		}
		if catalog.SaveLive(accountModels("copilot", d.c.User), copilotBase, ms) == nil {
			// the list saved says when it was asked; only a failed ask
			// is held here, so a list gone (a new HOME, its file
			// removed) is asked for again at once
			copilot.SavedAsked.Lock()
			if copilot.SavedAsked.M[strings.ToLower(d.c.User)].Equal(now) {
				delete(copilot.SavedAsked.M, strings.ToLower(d.c.User))
			}
			copilot.SavedAsked.Unlock()
		}
	}
}

// copilotOthersList are the models the Copilot accounts on other than
// user have in their own lists, less those Copilot refused them: a model
// Copilot refused user stays the provider's while another serves it.
func copilotOthersList(user string) map[string]bool {
	out := map[string]bool{}
	for _, c := range copilotLogins(copilot.ConfigDir()) {
		if !c.On || strings.EqualFold(c.User, user) {
			continue
		}
		live, _, ok := catalog.Live(accountModels("copilot", c.User))
		if !ok {
			continue
		}
		for _, m := range live {
			if !copilot.Refuses(c.app.Token, m.ID) {
				out[m.ID] = true
			}
		}
	}
	return out
}
