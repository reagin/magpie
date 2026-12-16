package gateway

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/provider"
)

// compactSigninHeld is the calling key when its accounts (#905) hold a
// native compaction off the account Codex is signed in to. Compaction
// relays as it came (#876, the encrypted history in it readable only by
// the ChatGPT backend that sealed it), so it spends that sign-in with
// nothing of the key asked — and the gate fails closed: a held key may
// compact only where the sign-in can be shown to be one of the key's
// accounts (AllowsAccount), so a Codex switched off in magpie, or
// signed in to ChatGPT nowhere magpie can resolve, is refused as an
// account the key may not use is, the relay reaching the sign-in all
// the same. Codex signed in with its own API key (auth.json's
// auth_mode) spends no account the key's list governs, and is the one
// allowance. A key held to some models alone (#882) still compacts as
// it always did, its holds asked on /responses where its turns go.
func compactSigninHeld(r *http.Request, model string, on *provider.Provider) (access.Identity, bool) {
	who, held := accountHolds(r)
	if !held || provider.CodexAPIKeySignedIn() {
		return who, false
	}
	if on != nil {
		// compacted on another of Codex's accounts (compactOn): the key
		// holds that one, not the sign-in
		return who, !who.AllowsAccount(on.ID, on.AccountID())
	}
	p, _, ok := provider.Resolve("codex/" + model)
	if !ok || p.Account == nil || p.Account.Agent != "codex" || !who.AllowsAccount(p.ID, p.AccountID()) {
		return who, true
	}
	return who, false
}

// compactHeldError is what a native compaction is refused with on a key
// whose accounts (#905) don't take in the sign-in Codex compacts on:
// native compaction has no other route — the encrypted history in the
// request is bound to that account — so the message says the two ways
// out, not the accounts alone.
func compactHeldError(who access.Identity, model string) string {
	return fmt.Sprintf("Native compaction for %s goes through the account Codex is signed in to, which the gateway key %q may not use; it may use %s. Native compaction has no other route: add the signed-in account to the key in magpie's Gateway page, or use one of magpie's models, whose compaction goes through a compaction_trigger on /responses and the key's accounts.",
		model, who.KeyName, keyAccountNames(who))
}

// sealedCompactHeldError is compactHeldError for a compact sealed by
// writer, another of Codex's accounts, which only it can read (#2727).
func sealedCompactHeldError(who access.Identity, model string, writer *provider.Provider) string {
	shown := writer.AccountShown(writer.Account.User) // as the user named it
	return fmt.Sprintf("This conversation's native compaction for %s was sealed by %s, and only that account can read it; the gateway key %q may not use it; it may use %s. Add %s to the key in magpie's Gateway page, or start a new conversation.",
		model, shown, who.KeyName, keyAccountNames(who), shown)
}

// compactOn is the account a native compaction of one of Codex's own
// models goes to in place of the ChatGPT sign-in it would relay on: one of
// Codex's other accounts on in magpie while the sign-in is paused there
// (#263, the user's own account kept for Codex's remote control, Computer
// Use and the like, another doing the work). Its turns already go to the
// others (codexAccounts, routing passing the paused one over); relayed as
// it came, compaction alone still spent the paused account — and on
// history the others sealed. The first not resting is taken, else the
// first. nil keeps the relay to the sign-in: not paused, or nothing else
// on, or Codex on an API key.
func compactOn(r *http.Request, model string) *provider.Provider {
	if model == "" || strings.Contains(model, "/") || codex.APIKey(r.Header) || r.Header.Get(AccountHeader) != "" {
		return nil
	}
	p, _, ok := provider.Resolve("codex/" + model)
	if !ok || p.Account == nil || p.Account.Agent != "codex" || !p.OwnPaused() {
		return nil
	}
	others := p.AlsoOn()
	// one whose sign-in its vendor revoked is the last asked (#1793)
	revoked := func(o provider.Provider) bool { return provider.SignInMarked(o.Account) }
	// one held at its usage cap after those that aren't: the compact is
	// refused at its cap (compactCapped), not spent past it
	now := time.Now()
	for i, o := range others {
		if !resting(candidate{p: o, model: model, rest: o.ID}) && !revoked(o) && capHeld(o, o, model, now) == nil {
			return &others[i]
		}
	}
	for i, o := range others {
		if !resting(candidate{p: o, model: model, rest: o.ID}) && !revoked(o) {
			return &others[i]
		}
	}
	for i, o := range others {
		if !revoked(o) {
			return &others[i]
		}
	}
	if len(others) > 0 {
		return &others[0]
	}
	return nil
}

// compactCapped says why a native compaction relayed signed as on
// (compactOn, or the account that sealed it) is held at on's usage cap,
// as serve holds a turn there (nearCapHeld): at the cap, or short of it
// by what a turn there is taken to spend. sealed: only on can read the
// compaction, so the words say no other account is asked. Near its cap,
// it reads again first when turns came back that no reading is known to
// have, as a turn does (nearCapAgain): held on them without, a compact
// was refused well under its cap on turns the every-minute reading had
// already counted, till the window renewed.
func (s *Server) compactCapped(ctx context.Context, on *provider.Provider, model string, body []byte, sealed bool) (string, time.Time, bool) {
	c := candidate{p: *on, model: model, rest: on.ID}
	s.nearCap.check.Lock()
	used, ahead, near := s.nearCapOf(c, time.Now())
	s.nearCap.check.Unlock()
	if near {
		_, ended, back := s.lanes.out(c.who())
		if nearCapAgain(ctx, c, used, ahead, false, ended, back > s.lanes.inReading(c.who())) {
			s.readTold(c.who(), back)
		}
	}
	now := time.Now()
	h := s.nearCapHeld(c, now)
	if h == nil {
		return "", time.Time{}, false
	}
	c.capped = h
	ws := barredOf([]candidate{c}, c.p, false, provider.Responses, nil)
	if cp, ok := checkpointOf(body); ok && sealed {
		msg, back := checkpointCappedError(model, cp, ws, now)
		return msg, back, true
	}
	msg, back := cappedError(model, ws, now)
	return msg, back, true
}

func codexAccounts(r *http.Request, model string) (string, bool) {
	h := r.Header
	if model == "" || strings.Contains(model, "/") || codex.APIKey(h) {
		return "", false
	}
	id := "codex/" + model
	p, _, ok := provider.Resolve(id)
	// one account named is found among them however many are on
	pinned := h.Get(AccountHeader) != ""
	// an account with a usage cap, or set not to spend its credits, goes
	// through routing, which holds it there, even alone: relayed as it
	// came, nothing would
	if ok && p.Account != nil && p.Account.Agent == "codex" {
		if provider.HoldCaps(p, "codex", p.Account.User).Holds() {
			return id, true
		}
	}
	// the key's holds are served, not relayed past: a key held to some
	// models or accounts goes through routing, which holds it to them,
	// where the relay as it came asks nothing of the key — an account it
	// may not use spent, a model it may not asked for. Neither list set,
	// the relay is the key's as it always was
	_, keyHeld := keyHolds(r)
	if keyHeld || accountHoldsOn(r, "codex") {
		return id, true
	}
	// Codex's sign-in known to be out (of its allowance, no credits): a
	// Codex started before magpie took its turns over (codex.out) still
	// sends them to its built-in provider, and relayed as they came each
	// one met the same refusal until Codex was restarted, which then sent
	// them to magpie as codex/<model> (unsplashz on Discord). Served as
	// that restarted Codex's are, they go where routing sends them, with
	// no restart. A request signed by an account magpie doesn't have (a
	// Codex in WSL) goes as it came
	if ok && p.Account != nil && p.Account.Agent == "codex" && codex.HeldKnown() {
		if acct := h.Get("chatgpt-account-id"); acct == "" || acct == provider.CodexSignedInAccount() {
			return id, true
		}
	}
	if !ok || p.Account == nil || p.Account.Agent != "codex" || len(p.AlsoOn()) == 0 && !pinned {
		return "", false
	}
	return id, true
}

// codexSealedFor is codexAccounts for a request magpie would relay as it
// came to Codex's own sign-in, the one account on, that carries a native
// compaction magpie recorded the writer of: it goes through routing,
// which sends it only to that writer or answers why not
// (checkpointReaders, checkpointError). Relayed, it reached the sign-in
// whoever sealed it, and was refused there (#2642: the account that
// compacted it switched off, the one left was sent it).
func codexSealedFor(r *http.Request, model string, body []byte) (string, bool) {
	if model == "" || strings.Contains(model, "/") || codex.APIKey(r.Header) {
		return "", false
	}
	if _, sealed := checkpointOf(body); !sealed {
		return "", false
	}
	id := "codex/" + model
	if p, _, ok := provider.Resolve(id); !ok || p.Account == nil || p.Account.Agent != "codex" {
		return "", false
	}
	return id, true
}

// sealedCompact judges a legacy compact whose input carries a seal magpie
// recorded the writer of (#2727): the writer on in magpie answers it,
// signed as the writer — a seal only its writer reads (#1099, #2271), and
// relayed as it came the compact reaches the sign-in, which another
// account's seal refuses, its reason unread. A writer gone (signed out,
// lapsed, paused, switched off, kept from the model) is refused here with
// the same words the same request on /responses gets (checkpointError,
// #2642). The sign-in's pause (compactOn) changes the signature, not the
// judgment. judged is false for what goes as it came: a seal a magpie
// key's candidate wrote, a request signing with its own
// chatgpt-account-id (a Codex on WSL or another CODEX_HOME — codex.Served's
// caution), a provider or sign-in state magpie cannot read, and the
// sign-in's own seal while the sign-in can still be asked (the backend
// takes its own).
func sealedCompact(r *http.Request, model string, body []byte) (writer *provider.Provider, gone string, judged bool) {
	cp, ok := checkpointOf(body)
	if !ok || strings.Contains(cp.Who, "#") {
		return nil, "", false
	}
	if acct := r.Header.Get("chatgpt-account-id"); acct != "" && acct != provider.CodexSignedInAccount() {
		return nil, "", false
	}
	p, err := provider.Find(cp.Provider)
	if err != nil || p.Account == nil || p.Account.User == "" {
		return nil, "", false
	}
	if len(provider.Logins(func() string {
		if p.Account.Agent != "" {
			return p.Account.Agent
		}
		return cp.Provider
	}())) == 0 {
		// the accounts aren't readable here (discovery off): not judged
		return nil, "", false
	}
	// whether the writer can be asked is checkpointGone's walk: for a
	// writer gone it answers with the reason, for one on and serving the
	// seal's model its answer is checkpointNotRouted — its own words for a
	// healthy writer (native_compaction.go)
	why, _ := checkpointGone(model, "account", cp)
	healthy, _ := checkpointNotRouted(model, "")
	if why != healthy {
		return nil, checkpointError(model, cp), true
	}
	user := strings.TrimPrefix(cp.Who, cp.Provider+"@")
	// the writer is matched by its email, as the record holds the account
	// user: two Team seats of one email read as one here, and a compact
	// sealed by either relays as it came — the old forwarding, not worse
	// (only the sign-in's own tokens go out unchanged)
	if strings.EqualFold(p.Account.User, user) {
		return nil, "", true // the sign-in's own: relayed as it came
	}
	others := p.AlsoOn()
	for i := range others {
		if o := others[i]; o.Account != nil && strings.EqualFold(o.Account.User, user) {
			return &others[i], "", true
		}
	}
	// on and serving, yet not among the accounts on: goes as it came
	return nil, "", false
}
