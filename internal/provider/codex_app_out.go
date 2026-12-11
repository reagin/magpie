package provider

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/codex"
)

// The Codex app greys its Send for every model, magpie's included, while
// the ChatGPT account it is on is out (MasterYi on Discord), till magpie is
// its provider and its app-server restarted (codex_app_server.go). What
// follows tells the account is out as soon as a reply says so, not at the
// next look five minutes on.

// codexReadNow reads whether Codex's account is out, and signs Codex in
// to the next account with room when it is, as KeepOnAnAccountWithRoom's
// look does: the Codex app greys its Send once its account is out, so no
// request comes to tell magpie again, and that look could be five minutes
// off (danzi002 on Discord restarted the app each time instead). A var
// for tests.
var codexReadNow = func(user string) {
	StaleAllowance("codex", user)
	// what the sync last went by, before this read changes it
	known := CodexUsedUpKnown()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := SwitchWhenSpent(ctx, "codex"); err != nil {
		log.Printf("codex: switching to an account with room: %v", err)
	}
	codex.NoteCodexUsedUp(known, CodexUsedUp(ctx))
}

// CodexMayBeUsedUp is a reply's word that user's ChatGPT account may be
// out (usage_limit_reached, or a window heard at 100%): for the account
// Codex is signed in to, its allowance is read again at once, at most
// every codex.RecheckEvery, and a change told as the five-minute look tells
// it (codex.NoteCodexUsedUp).
func CodexMayBeUsedUp(user string) {
	if codex.LiveChecks.Load() <= 0 || user == "" {
		return
	}
	active := ""
	for _, l := range Logins("codex") {
		if l.Active && strings.EqualFold(l.User, user) {
			active = l.User
		}
	}
	if active == "" {
		return
	}
	c := &codex.Recheck
	c.Lock()
	if time.Since(c.At) < codex.RecheckEvery {
		c.Unlock()
		return
	}
	c.At = time.Now()
	c.Unlock()
	go codexReadNow(active)
}

// CodexServesWhileOut says magpie has something to serve Codex's own
// model on while the ChatGPT account Codex is signed in to is out: the
// Codex subscription's fallbacks, set in magpie, or another of its
// ChatGPT accounts not known out or lapsed. With neither, every turn
// magpie took over would be refused on that same account, so taking over
// would only hide the account and its reset from the app and restart the
// app's app-server twice (xiaoq6285 on Discord, one Plus account).
func CodexServesWhileOut(model string) bool {
	if model == "" {
		return false
	}
	if p, _, ok := Resolve("codex/" + model); ok && p.Account != nil && p.Account.Agent == "codex" && len(FallbackModels(p)) > 0 {
		return true
	}
	for _, l := range Logins("codex") {
		if !l.Active && l.Lapsed == "" && !codexHeldKnown(l.User) {
			return true
		}
	}
	return false
}
