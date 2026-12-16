package gateway

import (
	"context"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/provider"
)

// quotas is what is left of every subscription, plan and key magpie has,
// for an agent choosing where to send its work (magpie quota --json is the
// same). It names the accounts and their balances, so it answers this
// machine, and another only with an enabled gateway key, which lanGuard
// asks of it while the gateway is shared or MAGPIE_ADDR puts it on the
// network. A key held to a budget, models or accounts is someone else's
// to use and is told none of it (refuseHeld), as are quotasHistory,
// quotaCards, quotaCardsRefresh and concurrency; one its owner lets be
// told its quotas is told those of what it may use (scopeQuotas, #2216).
func (s *Server) quotas(w http.ResponseWriter, r *http.Request) {
	if !local(r) && !sharedWith(r) {
		writeError(w, provider.Chat, http.StatusForbidden, "magpie's quotas are told to another machine only when magpie is shared on the local network (Settings → Network and sharing → Share on local network) and the request carries its API key (Authorization: Bearer <key> or x-api-key: <key>)")
		return
	}
	scope, ok := scopeQuotas(w, r)
	if !ok {
		return
	}
	// ?kept=1: what was last read, no vendor asked (magpie statusline,
	// run on every message, #1997); &holds=0 leaves out each window's
	// whole, a pass over the usage log a status line never shows
	if q := r.URL.Query(); q.Get("kept") == "1" {
		report := provider.KeptQuotaReport
		if q.Get("holds") == "0" {
			report = provider.KeptQuotaLines
		}
		writeJSON(w, 200, map[string]any{"object": "list", "data": scope.quotas(report(time.Now()))})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	writeJSON(w, 200, map[string]any{"object": "list", "data": scope.quotas(provider.QuotaReport(ctx, time.Now()))})
}

// quotasHistory is what was left of each account's windows over time, as
// this magpie (and the computers sharing usage with it) read them (#651):
// ?days= back (45 at most), ?provider= and ?user= to pick an account.
// /v1/magpie/quotas stays the snapshot.
func (s *Server) quotasHistory(w http.ResponseWriter, r *http.Request) {
	if !local(r) && !sharedWith(r) {
		writeError(w, provider.Chat, http.StatusForbidden, "magpie's quotas are told to another machine only when magpie is shared on the local network (Settings → Network and sharing → Share on local network) and the request carries its API key (Authorization: Bearer <key> or x-api-key: <key>)")
		return
	}
	scope, ok := scopeQuotas(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	writeJSON(w, 200, map[string]any{"object": "list", "data": scope.histories(provider.QuotaHistories(provider.QuotaHistorySince(q.Get("days"), time.Now()), q.Get("provider"), q.Get("user")))})
}

// quotaCards is the Usage page's cards as this magpie last read them, for
// another magpie that has this one as its provider (remote-magpie) to
// show: its own cache, however old, and no vendor asked for it.
func (s *Server) quotaCards(w http.ResponseWriter, r *http.Request) {
	if !local(r) && !sharedWith(r) {
		writeError(w, provider.Chat, http.StatusForbidden, "magpie's quotas are told to another machine only when magpie is shared on the local network (Settings → Network and sharing → Share on local network) and the request carries its API key (Authorization: Bearer <key> or x-api-key: <key>)")
		return
	}
	scope, ok := scopeQuotas(w, r)
	if !ok {
		return
	}
	writeCards(w, r, scope)
}

// remoteRefreshes is when another magpie last had each card read again
// here: one refreshed by hand is read at most once in remoteRefreshGap,
// however often it is asked, so the vendor sees no more than this
// computer's own refresh button would make it.
var remoteRefreshes = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

const remoteRefreshGap = 30 * time.Second

// quotaCardsRefresh is a card's refresh pressed on another magpie: the
// card (?provider=, &user=) is read again here, or every card when none
// is named, then the cards are answered as quotaCards answers them.
func (s *Server) quotaCardsRefresh(w http.ResponseWriter, r *http.Request) {
	if !local(r) && !sharedWith(r) {
		writeError(w, provider.Chat, http.StatusForbidden, "magpie's quotas are told to another machine only when magpie is shared on the local network (Settings → Network and sharing → Share on local network) and the request carries its API key (Authorization: Bearer <key> or x-api-key: <key>)")
		return
	}
	scope, ok := scopeQuotas(w, r)
	if !ok {
		return
	}
	id, user := r.URL.Query().Get("provider"), r.URL.Query().Get("user")
	// a card this magpie has from a Remote magpie of its own, which it
	// passes on (provider.CachedCards), is read again there; the card
	// standing for that remote itself, and any other id with a "/", is
	// none this magpie tells
	if remote := provider.IsRemoteCard(id); strings.Contains(id, "/") && !remote || remote && !strings.Contains(id, "/") {
		writeError(w, provider.Chat, http.StatusBadRequest, "this magpie reads again only the cards it tells")
		return
	}
	// a key told only some cards (#2216) has only those read again: a
	// card it isn't told is refused, as if held, and with none named
	// each card it is told is read, not every account here
	if scope != nil && id != "" && !scope.card(id, user) {
		refuseHeld(w, r, heldRefused)
		return
	}
	key := id + "|" + strings.ToLower(user)
	remoteRefreshes.Lock()
	due := time.Since(remoteRefreshes.at[key]) >= remoteRefreshGap
	if due {
		remoteRefreshes.at[key] = time.Now()
	}
	remoteRefreshes.Unlock()
	if due {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		switch {
		case id != "":
			provider.RefreshUsage(ctx, id, user)
		case scope != nil:
			provider.RefreshEach(ctx, scope.cards(provider.CachedCards(time.Now())))
		default:
			provider.ReadAllCards(ctx)
		}
		cancel()
	}
	writeCards(w, r, scope)
}

// codexResetsAsked are the Codex accounts a reset is being spent on now
// (codexReset): a second ask while the first is out is refused, not
// spent as well.
var codexResetsAsked = struct {
	sync.Mutex
	m map[string]bool
}{m: map[string]bool{}}

// codexReset spends one of a Codex account's rate-limit resets, as the
// Usage page's "Use a reset" does (provider.SpendCodexReset, the same
// code), asked by another magpie's card or an app holding a gateway key
// (#3850, prgrmrwy). A reset can't be undone, so beyond what
// quotaCardsRefresh asks it takes a gateway key, from this computer too,
// never one that is read-only (readOnlyGuard refuses that before here)
// nor one held to a budget, models or accounts: a browser page or an app the gateway lets in on loopback
// without a key (Origin null, an app's scheme, a *.localhost page) is
// refused, as is a request with no key at all. The account is named
// (?user=), never "whichever is signed in", which a caller elsewhere
// can't see; ?credit= picks one of its resets.each.
func (s *Server) codexReset(w http.ResponseWriter, r *http.Request) {
	if !local(r) && !sharedWith(r) {
		writeError(w, provider.Chat, http.StatusForbidden, "magpie's quotas are told to another machine only when magpie is shared on the local network (Settings → Network and sharing → Share on local network) and the request carries its API key (Authorization: Bearer <key> or x-api-key: <key>)")
		return
	}
	who := access.Caller(r.Context())
	if who.KeyID == "" || who.ReadOnly {
		writeError(w, provider.Chat, http.StatusUnauthorized, "using a Codex reset can't be undone, so it takes an enabled magpie gateway key with full access (Extensions → Keys), sent as Authorization: Bearer <key> or x-api-key, from this computer too; or use it on this computer's Usage page")
		return
	}
	// a key held to a budget, models or accounts is someone else's to
	// use: told some cards (#2216) or none, it spends no reset of the
	// owner's
	if refuseHeld(w, r, "this gateway key is held to a budget, models or accounts, so it uses none of this magpie's Codex resets: use a key with full access") {
		return
	}
	q := r.URL.Query()
	user, credit := strings.TrimSpace(q.Get("user")), q.Get("credit")
	if user == "" {
		writeError(w, provider.Chat, http.StatusBadRequest, "name the Codex account whose reset is used: ?user=<its email>")
		return
	}
	key := strings.ToLower(user)
	codexResetsAsked.Lock()
	busy := codexResetsAsked.m[key]
	codexResetsAsked.m[key] = true
	codexResetsAsked.Unlock()
	if busy {
		writeError(w, provider.Chat, http.StatusConflict, "a reset of "+user+" is being used already; read its card to see what it did")
		return
	}
	defer func() {
		codexResetsAsked.Lock()
		delete(codexResetsAsked.m, key)
		codexResetsAsked.Unlock()
	}()
	log.Printf("Codex reset of %s asked by gateway key %q", user, who.KeyName)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	out, err := provider.SpendCodexReset(ctx, user, credit)
	cancel()
	if err != nil {
		writeError(w, provider.Chat, http.StatusBadGateway, err.Error())
		return
	}
	// the card read again, so the cards answered next show its windows
	// started again and a reset fewer
	if out.Code == "reset" {
		read, done := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Second)
		provider.RefreshUsage(read, "codex", user)
		done()
	}
	writeJSON(w, 200, out)
}
