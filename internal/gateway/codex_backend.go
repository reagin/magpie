package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tidwall/gjson"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/bridge/claudeseal"
	"github.com/yetone/magpie/internal/bridge/codexcat"
	"github.com/yetone/magpie/internal/bridge/codexsummary"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	providercodex "github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
)

func (s *Server) codexBackend(w http.ResponseWriter, r *http.Request) {
	// Responses over a WebSocket, Codex's own way to its provider: each
	// turn is served as its POST is (responses_ws.go), and Codex sends
	// only a turn's new input after the reply it follows (#4058)
	if wire.WantsSocket(r) {
		if strings.TrimPrefix(r.URL.Path, codex.Path) == "/responses" && s.serveResponsesSocket(w, r) {
			return
		}
		http.Error(w, "magpie serves a WebSocket on "+codex.Path+"/responses alone", http.StatusUpgradeRequired)
		return
	}
	// the pool's accounts and their model lists say they are this Codex, or
	// newer: the backend serves a model only to a client that knows it
	provider.SawCodexClient(r.Header)
	rest := strings.TrimPrefix(r.URL.Path, codex.Path)
	// a turn of Codex's own is read to codexBodyLimit, one for a magpie
	// model held to the limit of every other route once it is named
	body, ok := s.readRequestBody(w, r, provider.Responses, s.codexLimitOf())
	if !ok {
		return
	}
	var err error
	switch {
	case r.Method == http.MethodGet && rest == "/models":
		s.codexModels(w, r)
		return
	case r.Method == http.MethodPost && (rest == "/images/generations" || rest == "/images/edits") && s.codexDrawsOnPool(w, r, rest, body):
		return
	case r.Method == http.MethodPost && rest == codex.AlphaSearchPath:
		// web.run on a magpie model is searched where the model is
		// served, never relayed on Codex's own sign-in; one of Codex's
		// own models goes through magpie's accounts when its turns do
		// (codexAccounts), else on as it came
		model := modelOf(body)
		if !strings.Contains(model, "/") {
			id, ok := codexAccounts(r, model)
			if !ok {
				break
			}
			body = codex.WithModel(body, id)
		}
		s.alphaSearchBody(w, r, body)
		return
	case r.Method == http.MethodPost && (rest == "/responses" || rest == "/responses/compact"):
		var model string
		body, model, err = requestModel(body)
		if err != nil {
			writeError(w, provider.Responses, 400, err.Error())
			return
		}
		// the route that shows it while it is held before routing names
		// it, as handle's and gemini's do (Jason on Discord: a held Codex
		// turn showed as no model, "magpie · 0 on")
		noteAsked(r.Context(), model)
		// normalize Codex's "fast" word before the configured tier override,
		// as /v1/responses does (gateway.go)
		body = fastTier(body)
		// the service tier set for Codex, in place of the one it asked
		body = codexTiered(r, body, model)
		body = keyTiered(r, body, model)
		// a turn of the conversation's own: the model its side calls may
		// follow (codexFollowTo)
		meta := requestSessionMetadata(r.Header, body)
		kind := requestCallKind(r.Header, meta)
		// a subagent resume_agent brought back on its lead's model goes
		// back on the one it was spawned with (codexResumeTo)
		if to := s.codexResumeTo(r, agentOf(r), kind, model, meta); to != "" {
			body, model = codex.WithModel(body, to), to
		}
		s.codexLeads.saw(r, kind, model)
		// a thread's title, where Settings sends it (#705) — the request
		// still on Codex's own model, through its sign-in, when it says
		// nothing of them
		if rest == "/responses" {
			session := func() string { return s.codexSideSession(r, body) }
			if to := codexTitlesTo(r.Header, body, false, session); to != "" {
				s.codexTitle(w, r, body, to)
				return
			}
			if to := codexDescriptionsTo(r.Header, body, false, session); to != "" {
				s.codexDescription(w, r, body, to)
				return
			}
			if to := codexSummariesTo(r.Header, body, false, session); to != "" {
				s.codexSummary(w, r, body, to)
				return
			}
			if to := codexCommitsTo(r.Header, body, false, session); to != "" {
				s.codexCommit(w, r, body, to)
				return
			}
			if to := codexPredictionsTo(r.Header, body, false, session); to != "" {
				s.codexPrediction(w, r, body, to)
				return
			}
			// the app's prompt suggestions on the model set for them
			// (codexSuggestionsTo), the model asked kept for the trace
			if to := codexSuggestionsTo(r, agentOf(r), kind, model); to != "" {
				r = codex.WithSuggestionsAsked(r, model)
				body, model = codex.WithModel(body, to), to
			}
			// a subagent on one of Codex's own models, put on the model
			// set for Codex's subagents, a ChatGPT account's in magpie;
			// the request on the model asked for when it can't be, the
			// trace saying why (codexUpstreamOn, serve). With none set,
			// it stays on the model it was named. Set to the lead's model,
			// a subagent asking for any model goes on the lead's, one of
			// Codex's own through its sign-in too (codexSubagentPick)
			if !strings.Contains(model, "/") || provider.CodexSubagentModel() == providercodex.SubagentLead {
				pick := s.codexSubagentPick(r, agentOf(r), kind, model, body, true)
				r = codex.WithSubagentPick(r, pick)
				if pick.Moved() {
					body, model = codex.WithModel(body, pick.To), pick.To
				}
			}
			// spawn_agent names every model a subagent may be put on,
			// not only Codex's first five (Gearclickist on Discord)
			body = spawnAgentModels(r, body, model, true)
		}
		// one of Codex's own models the user disabled (#1867) is refused
		// here, never relayed to the ChatGPT backend; a magpie model is
		// refused by serve
		if !strings.Contains(model, "/") {
			if msg, off := codexNativeOff(model); off {
				writeError(w, provider.Responses, http.StatusForbidden, msg)
				return
			}
		}
		// The namespace owns the route even if a model is not in the catalog.
		// Unknown providers/groups must fail locally, never fall through to OpenAI.
		if strings.Contains(model, "/") {
			w.Header().Set("X-Models-Etag", codexcat.WithTag(codex.CachedListEtag(r), codex.ListTag()))
			r = r.WithContext(context.WithValue(r.Context(), codex.CatalogReply{}, true))
			most := s.bodyLimitOf()
			native := s.nativeCompactionFor(model)
			// a summary magpie asks for a thread over the limit (one of
			// inline images, #7938) goes with its images as a note and
			// long tool outputs clipped, when that brings it under: Codex
			// is told to compact, and the compaction was refused the same
			if int64(len(body)) > most && rest == "/responses" && !native {
				body = codex.SummaryUnder(body, most)
			}
			if int64(len(body)) > most {
				writeError(w, provider.Responses, http.StatusRequestEntityTooLarge, overLimit(most).Error()+
					"; this limit is for a magpie model, and one of Codex's own models takes up to "+sizeWord(s.codexLimitOf()))
				return
			}
			if rest == "/responses/compact" {
				writeError(w, provider.Responses, 400, "/responses/compact is not supported for Magpie models; use a compaction_trigger on /responses")
				return
			}
			if kind == "guardian" || codex.IsMemoryKind(kind) {
				// an auto-review or a memory call, at an effort the
				// model takes (codexSideEffort)
				body = codexSideEffort(body, model)
			}
			// a sealed subagent task goes to a ChatGPT account the model
			// or group has, or is turned away (serve, sealedReader)
			// a provider set to compact natively is asked Codex's own
			// compaction, and its sealed item goes back as it came (#1099)
			body, compact := codexInputAs(body, true, native)
			if compact {
				// a compaction magpie makes goes on the model set for it
				if to := codexCompactTo(r, model, native, s.nativeCompactionFor); to != "" {
					body = codex.WithModel(body, to)
				}
				s.codexCompact(w, r, body)
				return
			}
			s.serveAgent(w, r, provider.Responses, body)
			return
		}
		// the ChatGPT backend checks every item id as OpenAI does
		body = plainItemIDs(codex.BoundCallIDs(codex.CallItemIDs(body)))
		if rest == "/responses/compact" {
			// Codex compacts a thread before its first turn back on one of
			// its own models; the thread's reasoning from another vendor
			// goes, as it does from a turn: with its text in it, the
			// backend refuses the whole compaction over "input[n].content:
			// array too long", and Codex shows it as the turn's error
			// (jue on Discord). A summary magpie made goes as its text.
			body, _ = codexInput(body, false)
			// a compaction another provider sealed: the sign-in can't
			// read it, and nothing here can compact it but its writer
			if cp, foreign := foreignToSignin(body); foreign {
				writeError(w, provider.Responses, 400, checkpointError(model, cp))
				return
			}
			// a key held to some accounts (#905) may not spend the sign-in
			// compaction still relays on: refused as its turns are (#967),
			// with nothing asked of OpenAI — and refused when the sign-in
			// can't be shown to be the key's, switched off or gone
			on := compactOn(r, model)
			// a seal only its writer reads (#1099, #2271): a compact
			// carrying one magpie recorded the writer of is judged here —
			// the writer on in magpie answers it signed as the writer, a
			// gone writer is refused with the reason — not relayed to be
			// refused there (#2727)
			writer, gone, _ := sealedCompact(r, model, body)
			if writer != nil {
				on = writer
			}
			// the key's accounts are asked of the account the compact
			// goes to: the writer when it answers it, not the sign-in
			if who, held := compactSigninHeld(r, model, on); held {
				msg := compactHeldError(who, model)
				if writer != nil {
					msg = sealedCompactHeldError(who, model, writer)
				}
				writeError(w, provider.Responses, 403, msg)
				return
			}
			if gone != "" {
				writeError(w, provider.Responses, 400, gone)
				return
			}
			if on != nil {
				// signed as another account, the compact is held at that
				// account's usage cap as its turns are in serve: relayed
				// past serve, a conversation's compactions went on
				// spending a capped account to 100% (yalifesign on X)
				if msg, back, held := s.compactCapped(r.Context(), on, model, body, writer != nil); held {
					if d := time.Until(back); d > 0 {
						w.Header().Set("Retry-After", strconv.Itoa(int(d.Seconds())+1))
					}
					writeError(w, provider.Responses, 429, msg)
					return
				}
				s.codexUpstreamOn(w, r, rest, body, on)
				return
			}
			break // preserve native compaction's existing passthrough
		}
		id, ok := codexAccounts(r, model)
		if !ok {
			id, ok = codexSealedFor(r, model, body)
		}
		if ok {
			// the codex/ in it is magpie's, not Codex's: Codex asked its
			// own model bare (codex.ProviderPicked)
			r = codex.ProviderPicked(r)
			// through magpie's accounts, Codex's compaction is the codex
			// provider's to decide as a magpie model's is: sealed natively
			// only with its native compaction on, as only the account that
			// sealed it can read it; off, magpie's summary, which any of
			// them reads (#2582, #2642: one of Codex's own models compacted
			// natively whatever the setting, and the conversation was held
			// to that account)
			body, compact := codexInputAs(codex.WithModel(body, id), true, s.nativeCompactionFor(id))
			if compact {
				s.codexCompact(w, r, body)
				return
			}
			s.serveAgent(w, r, provider.Responses, body)
			return
		}
		// a turn on Codex's own sign-in that masking would change goes
		// to the model the user set for that, as written, as one through
		// magpie's accounts does in serve (maskRouteFor)
		if to := codexMaskRoute(r, rest, body); to != "" {
			body, compact := codexInputAs(codex.WithModel(body, to), true, s.nativeCompactionFor(to))
			if compact {
				s.codexCompact(w, r, body)
				return
			}
			s.serveAgent(w, r, provider.Responses, body)
			return
		}
		body, _ = codexInput(body, false)
		// a compaction another provider sealed (Copilot's, native) is
		// never relayed to the sign-in, which can't read it: a call
		// beside the conversation goes without it, a turn is refused
		// with why, as one routed is (#1099; echo_ts: every auto-review
		// on codex-auto-review answered 400 invalid_encrypted_content)
		if cp, foreign := foreignToSignin(body); foreign {
			if !compactionAside(kind, model) {
				writeError(w, provider.Responses, 400, checkpointError(model, cp))
				return
			}
			if b, ok := withoutCompaction(body); ok {
				body = b
			}
		}
		if r.Header.Get(AccountHeader) != "" {
			// relayed as it came, it would go to Codex's own sign-in only
			writeError(w, provider.Responses, 400, AccountHeader+" names one of magpie's Codex accounts, and Codex isn't signed in to ChatGPT here with any on in magpie")
			return
		}
	}
	if r.Method == http.MethodPost && rest == "/responses" {
		withGatewaySession(w, r)
		var recorded, hooked func()
		w, recorded = recordConversation(w, r, provider.Responses, body)
		defer recorded()
		// and the tool loop it may be stuck in spends that sign-in's
		// allowance as it would a magpie model's
		var stopped bool
		if body, stopped = s.toolLoopGuard(w, r, provider.Responses, body); stopped {
			return
		}
		// Codex's own sign-in: the request hooks, not the middleware
		w, body, hooked = gatewayHooks(w, r, provider.Responses, body)
		defer hooked()
	}
	s.codexUpstream(w, r, rest, body)
}

// sealedReader is who can read a subagent's task its lead sealed: a
// ChatGPT account (#619). The ChatGPT backend seals spawn_agent's message
// for a lead it answers as it came (passthrough, a Codex account a group
// has as well), and only it opens it again. A provider that relays the
// ChatGPT backend's Responses API (Sub2API, #1109) seals its lead's tasks
// as well and opens them again: it reads the task when it answered the
// lead (lead, the provider id), and the task is relayed to it as it came,
// on Responses, never translated. sealers are the providers that answered
// the agents the sealed messages came from: the lead, for a subagent's
// task, and the conversation itself, for a lead its subagent's sealed reply
// comes back to (#1237) — the subagent, sent a task sealed there, had to be
// on that provider too.
func (s *Server) sealedReader(p provider.Provider, model string, sealers []string) bool {
	if p.Account != nil && p.Account.Agent == "codex" {
		return true
	}
	return provider.CodexMaySeal(p) && slices.Contains(sealers, p.ID) && slices.Contains(s.usable(p, model), provider.Responses)
}

// sealedReaders keeps of cands those that can read a sealed subagent task,
// pl's order, held, capped and unlisted with them.
func (s *Server) sealedReaders(cands []candidate, pl planned, sealers []string) ([]candidate, planned) {
	var kept []candidate
	var order []Weighed
	for i, c := range cands {
		if s.sealedReader(c.p, c.model, sealers) {
			kept = append(kept, c)
			order = append(order, pl.order[i])
		}
	}
	cands, pl.order = kept, order
	pl.held = slices.DeleteFunc(slices.Clone(pl.held), func(c candidate) bool { return !s.sealedReader(c.p, c.model, sealers) })
	pl.capped = slices.DeleteFunc(slices.Clone(pl.capped), func(c candidate) bool { return !s.sealedReader(c.p, c.model, sealers) })
	// the accounts whose list lacks the model, which a native compaction's
	// writer is taken back from (checkpointReaders), are narrowed alike
	var unlisted []candidate
	var unlistedW []Weighed
	for i, c := range pl.unlisted {
		if s.sealedReader(c.p, c.model, sealers) {
			unlisted = append(unlisted, c)
			unlistedW = append(unlistedW, pl.unlistedW[i])
		}
	}
	pl.unlisted, pl.unlistedW = unlisted, unlistedW
	return cands, pl
}

// leadProvider is the provider that answered a subagent's lead, the
// thread parent names, in any scope magpie routed it in: "" when it
// answered none of the lead's turns, or so long ago it no longer counts.
// Given a lead's own conversation, it is the provider that answered the
// lead.
func leadProvider(scope, parent string) string {
	parent = strings.TrimSpace(parent)
	if parent == "" {
		return ""
	}
	sticks.Lock()
	defer sticks.Unlock()
	st, had := stickOf(scope + "|" + parent) // reads what's kept on disk too
	if !had {
		for k, v := range sticks.m {
			if strings.HasSuffix(k, "|"+parent) && (!had || v.at.After(st.at)) {
				st, had = v, true
			}
		}
	}
	if !had || time.Since(st.at) > stickKeep {
		return ""
	}
	id, _, _ := strings.Cut(st.who, "@") // an account: provider@user
	id, _, _ = strings.Cut(id, "#")      // a key: provider#key
	return id
}

// loggedAnswers are the answers the usage log has to these conversations
// (a lead's thread, a request's own) in the last codex.SealerKeep, the latest
// first: who could have sealed a message in them when affinity has let it
// go — a day and more since, a restart past the conversations
// affinity.json keeps, or the lead's last reply breaking off
// (unanswered), after which nothing could answer the lead again to be
// remembered (#1367). A call refused or failed answered nothing, a title
// isn't the conversation's own turn, and Codex's own sign-in (the ChatGPT
// backend, relayed as it came) is no provider here: a lead it answered is
// told of as one sealed by the ChatGPT backend. That relay is a row whose
// provider is openai (one written before it named the account, or a call
// sent with an API key) or codex with the API host alone. A row an account
// answered names that account in Host ("host as email", provider.Where)
// and still counts.
func loggedAnswers(convs ...string) []codex.LoggedAnswer {
	convs = slices.DeleteFunc(slices.Clone(convs), func(c string) bool { return strings.TrimSpace(c) == "" })
	if len(convs) == 0 {
		return nil
	}
	var all []codex.LoggedAnswer
	// a provider renamed since answered by the id it has now, the one
	// its candidates have (cybercaius: a renamed provider was told apart
	// from itself)
	renamed := provider.UsageRenames()
	usage.VisitSessions(time.Now().Add(-codex.SealerKeep), convs, func(r usage.Record) {
		// the provider that answered, not one a deleted provider's
		// calls were merged into on the Usage page (Renames.Own)
		r.Provider = renamed.Own(r.Provider, r.Time)
		if r.Provider == "" || r.Provider == "magpie" || r.IsRejected() || r.IsReported() || r.Status <= 0 || r.Status >= 400 || r.Computer != "" || isTitleKind(r.Kind) {
			return
		}
		// ponytail: host " as " is provider.Where. A relay that starts
		// writing Host that way would be counted as a lead's answerer.
		ownRelay := r.Provider == "openai" || (r.Provider == "codex" && !strings.Contains(r.Host, " as "))
		if ownRelay && strings.HasPrefix(r.Endpoint, codex.Path) {
			return // Codex's own sign-in
		}
		a := codex.LoggedAnswer{Provider: r.Provider, At: r.Time}
		switch {
		case r.ProviderAccount != "":
			a.Who = r.Provider + "@" + strings.ToLower(r.ProviderAccount)
		case r.ProviderKeyID != "":
			a.Who = r.Provider + "#" + r.ProviderKeyID
		}
		all = append(all, a)
	})
	slices.SortStableFunc(all, func(a, b codex.LoggedAnswer) int { return b.At.Compare(a.At) })
	return all
}

// loggedAnswerers are the providers of loggedAnswers, each once, the
// latest first.
func loggedAnswerers(convs ...string) []string {
	var ids []string
	for _, a := range loggedAnswers(convs...) {
		if !slices.Contains(ids, a.Provider) {
			ids = append(ids, a.Provider)
		}
	}
	return ids
}

// leadFirst puts first the account that answered the lead, the thread
// parent names, in scope: the one that sealed its subagent's task, which
// another account may not open, as it doesn't another's reasoning.
func leadFirst(scope, parent string, cands []candidate, pl planned) ([]candidate, planned, string) {
	parent = strings.TrimSpace(parent)
	if parent == "" {
		return cands, pl, ""
	}
	sticks.Lock()
	st, had := stickOf(scope + "|" + parent)
	if !had {
		// a group with rules keeps the lead's conversation under its
		// first words too
		for k, v := range sticks.m {
			if strings.HasPrefix(k, scope+"|") && strings.HasSuffix(k, "|"+parent) {
				st, had = v, true
				break
			}
		}
	}
	sticks.Unlock()
	if !had || time.Since(st.at) > stickKeep {
		// affinity let the lead go: the usage log still has which key or
		// account answered it (#1367)
		st = stick{}
		for _, a := range loggedAnswers(parent) {
			if a.Who != "" {
				st.who = a.Who
				break
			}
		}
		if st.who == "" {
			return cands, pl, ""
		}
	}
	for i, c := range cands {
		if i > 0 && c.sameVendor(st.who, st.model) {
			cands = append(append([]candidate{c}, cands[:i]...), cands[i+1:]...)
			pl.order = append(append([]Weighed{pl.order[i]}, pl.order[:i]...), pl.order[i+1:]...)
			return cands, pl, c.rest
		}
	}
	if len(cands) > 0 && cands[0].sameVendor(st.who, st.model) {
		return cands, pl, cands[0].rest
	}
	return cands, pl, ""
}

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

// codexUpstream relays a request as it came, the sign-in included, to where
// Codex would have sent it.
// relayOnCredits says whether the account a turn is relayed on — on, or
// Codex's own sign-in when on is nil — goes on past its allowance on its
// credits, as its last reading says, and is let spend them (onCredits).
func relayOnCredits(on *provider.Provider) bool {
	if on != nil {
		return candidate{p: *on}.onCredits()
	}
	who, ok := provider.CodexSignedIn()
	if !ok {
		return false
	}
	a := allowances("codex")[who]
	return a.OnCredits() && provider.CodexCredits(who)
}

func (s *Server) codexUpstream(w http.ResponseWriter, r *http.Request, rest string, body []byte) {
	s.codexUpstreamOn(w, r, rest, body, nil)
}

// codexUpstreamOn is codexUpstream signed by the account on instead of
// Codex's own sign-in, when on isn't nil (compactOn).
func (s *Server) codexUpstreamOn(w http.ResponseWriter, r *http.Request, rest string, body []byte, on *provider.Provider) {
	// a gateway key's turn on Codex's own sign-in waits for its key's slot
	// here, outside serve (key_slots.go); its agent gone, nothing is sent
	if _, err := keySlot(r.Context()); err != nil {
		refuseKeySlot(w, r, handedOnOf(r), provider.Responses, err)
		return
	}
	start := time.Now()
	usage.Saw(agentOf(r))
	// Codex's own turns come here from the mux, not through serve: the
	// row written below sums this call's tries in its own context (#4456)
	r = r.WithContext(s.countBytes(r.Context()))
	w0, body0 := w, body // as they came, for the fallbacks (codexFallBack)
	// Claude's blocks magpie gave Codex (claudeseal) are Claude's alone:
	// to OpenAI each item is its summary, as before magpie carried them
	body = claude.WithoutSeals(body)
	base := provider.CodexBase
	if codex.APIKey(r.Header) && rest != "/models" {
		base = codex.APIBase
	}
	configured := on
	if configured == nil && base == provider.CodexBase && r.Method == http.MethodPost {
		configured, _ = provider.Find("codex")
	}
	retryInPlace := configured == nil || !configured.RetryInPlaceOff
	// the account ChatGPT limited till a time it named is not asked again
	// before it: Codex's retries are answered here (codexHolds)
	holdKey := ""
	if r.Method == http.MethodPost && (rest == "/responses" || rest == "/responses/compact") {
		holdKey = codex.HoldKey(base, on)
		h, ok := codexHeld(holdKey, start)
		if !ok && rest == "/responses" && base == provider.CodexBase && on == nil {
			// the model the backend said is overloaded, past the turn's
			// retries, rests on the one account (noteCodexOverload)
			h, ok = codexHeld(codex.OverKey(holdKey, modelOf(body0)), start)
		}
		if ok {
			if rest == "/responses" && base == provider.CodexBase && on == nil && s.codexFallsBack(r, body0) {
				// Codex's own sign-in held, and somewhere for the turn to
				// go on to: the fallbacks answer, as they did the refusal
				// that held it, not Codex handed that refusal again while
				// it lasts (riverleaf88 on X: the turn after went on to
				// the group no more, nor did the auto-review)
				s.codexFallBack(w0, r, body0, &keptAlive{proto: provider.Responses, told: start, streams: streamOf(body0)})
				return
			}
			s.writeCodexHeld(w, r, h, base, on, modelOf(body), start)
			return
		}
	}
	var maskedHits maskHits
	// the ChatGPT sign-in the user set to go unmasked, and its fallbacks
	// (codexFallBack masks for its own route), gets the turn as written
	// (isee1_1 on Discord); Codex's own API key is no account of magpie's
	sentWhole := base == provider.CodexBase && codexRouteUnmasked(on)
	if r.Method == http.MethodPost && !sentWhole {
		var unmask func()
		var err error
		to := provider.Provider{ID: "codex"} // the ChatGPT backend
		if on != nil {
			to = *on
		}
		w, body, unmask, maskedHits, err = redactedHits(maskedFor(r.Context(), to, "", false, nil), w, body)
		defer unmask()
		if err != nil {
			writeError(w, provider.Responses, maskStatus(err), err.Error())
			return
		}
	}
	if r.Method == http.MethodPost && rest == "/responses" && base == provider.CodexBase {
		// a replayed web search the request doesn't declare the tool for
		// is refused by the ChatGPT backend (#1270), as on an account's
		body = providercodex.DeclareSearch(body, strings.EqualFold(r.Header.Get("X-OpenAI-Internal-Codex-Responses-Lite"), "true"))
	}
	if r.Method == http.MethodPost && base == provider.CodexBase {
		// a call in the history by a name the backend refuses (another
		// provider's model wrote it) turned every turn and compaction
		// away, as on an account's (provider.CodexToolNames, wing3556)
		body = providercodex.ToolNames(body)
		// and a citation without the offsets the backend's schema wants,
		// another vendor's Responses reply's (Volcengine Ark's
		// url_citation) as Codex stored it, turned them away alike
		// (#4921)
		body = withoutOffsetlessCitations(body)
		// a client-written service_tier the ChatGPT backend refuses (such
		// as "flex", an OpenAI API billing tier) would 400 every turn of
		// the thread (#7793); keep only the tiers the backend takes,
		// matching provider.codexBody on /v1/responses
		body = codexTierTakenOut(body)
	}
	u := base + rest
	if r.URL.RawQuery != "" {
		u += "?" + r.URL.RawQuery
	}
	// Codex's turn on its own sign-in, the one account it has, with
	// nobody else to ask (codexAccounts): an overload of the backend's —
	// a busy status, or server_is_overloaded on a stream that has said
	// nothing yet (#1418), which Codex doesn't ask again for — is asked
	// again of it, as the accounts loop asks its last account, the same
	// bytes with the same sign-in, and then of the subscription's
	// fallbacks (夜松云 on Discord). One its vendor said is overloaded
	// past those retries rests the model on the account (restOver), and
	// the turns after it are answered from that rest (#9333)
	overload := r.Method == http.MethodPost && rest == "/responses" && base == provider.CodexBase && on == nil
	overRested := false
	// restOver rests the model after an overload the turn ends on, once
	restOver := func(status int, header http.Header, msg []byte) {
		if overload && !overRested && vendorOverloaded(status, msg) {
			overRested = true
			noteCodexOverload(holdKey, modelOf(body0), status, header, msg)
		}
	}
	streams := streamOf(body)
	kept := &keptAlive{proto: provider.Responses, told: start, streams: streams}
	busyAgain := 0     // times the turn was asked again for an overload
	var tried []string // what each of those said, for the request log
	// a turn goes in the Routing view's live trace as the others do, to
	// the one it can go to: Codex's own sign-in, or its key
	var tr *Route
	// where the try now going spent its time (TryNet): the request goes
	// out through magpie's own client, as a routed try's does, so the
	// Routing page says whose time a slow turn was here too
	nt := &netTrace{}
	first := firstToken{start: start} // the reply's first tokens (#196), counted as ms are
	served := ""                      // the model the reply says answered
	var uu ir.Usage
	metadata := requestSessionMetadata(r.Header, body)
	kind := requestCallKind(r.Header, metadata)
	var titleReply capturedBody // bounded; ordinary streams incur no copy
	captureTitle := false
	effort := "" // the reasoning Codex asked for, which goes on as it is
	var res *http.Response
	var refusal []byte // what OpenAI said, of a request it turned away
	// Non-turn endpoints have no live route or token sniffer, but a failure
	// still belongs in Usage Requests and Recent calls (#7547).
	end := func(status int, msg string, tokens, out int) {
		if status < 400 {
			return
		}
		call := Call{Time: start, From: provider.Responses, To: provider.Responses, Model: modelOf(body),
			Provider: "openai", Agent: callerOf(r).agent, Kind: kind, Status: status,
			Millis: time.Since(start).Milliseconds(), Error: msg, headers: headerLogOf(r.Context())}
		s.record(call)
		servedProvider, servedAccount := codex.Served(base, r.Header, on)
		rec := usage.Record{Time: start, Agent: call.Agent, Provider: servedProvider, Host: provider.HostOf(base),
			ProviderAccount: servedAccount, Model: call.Model, Requested: call.Model, Millis: call.Millis,
			Masking: maskingMs(r.Context(), 0), Status: status, Session: sessionOf(r.Header), NativeSession: nativeSessionOf(r.Header),
			Kind: kind, Endpoint: r.URL.Path}
		failedWith(&rec, status, msg, provider.ErrorType(refusal))
		if res != nil {
			rec.RequestID = requestID(res.Header)
		}
		if up := upBytesOf(r.Context()); up != nil {
			rec.UpBytes, rec.PlainBytes, rec.Socket = up.wire, up.plain, up.socket
			rec.DownBytes = up.downOf()
		}
		appendUsage(r, rec)
	}
	var sentPrompt *Prompt // what the body was made of, read at end (upParts)
	var tools *toolScan    // whether the reply calls a tool, for a turn's end
	var live *liveRow      // the reply counted as it reaches Codex (live.go)
	if rest != "/responses" {
		// no route of its own (a compaction, a memory): recorded alone
		noteMasked(r, "chat", maskedHits, sentOf(maskedHits, body), 0, "openai", modelOf(body))
		noteRulesAlone(r, maskedHits)
	}
	if rest == "/responses" {
		imageProvider := ""
		if !codex.APIKey(r.Header) {
			imageProvider = "codex"
		}
		who := "Codex's own sign-in"
		if base == codex.APIBase {
			who = "Codex's API key"
		}
		model := modelOf(body)
		kept.model = model // only a turn is kept alive (overload)
		effort = requestEffort(provider.Responses, body)
		// the service tier the body goes out at, on the route and on each
		// of its tries as the accounts loop's tries say it, so the Routing
		// page's row tells a /fast turn (priority) apart (Anotiaww on X)
		tier := bodyTier(provider.Responses, body)
		seat := Weighed{ID: "codex", Provider: "openai", Name: "OpenAI", Icon: "openai", Who: who, Kind: "account", Agent: "codex", Model: model}
		// whose sign-in it is, for the Routing page to find the account's
		// card on the Usage page by: what is left of it
		if p, ok := codex.RelayedAccount(base, r.Header, on); ok {
			seat.User = p.Account.User
		}
		link := s.titlePrompts.observe(r, body, metadata, kind, start)
		captureTitle = link != nil && isTitleKind(kind)
		turn, scan := agentTurnOf(r, kind)
		tools = scan
		// the window Codex holds the conversation to, not models.dev's
		// for the id, which is OpenAI's API's (netube on Discord: 922K
		// on Routing for a Codex Plus account's 272K), known as the turn
		// goes out (livePrompt)
		user := ""
		if on != nil && on.Account != nil {
			user = on.Account.User
		}
		window := cmp.Or(provider.CodexWindow(user, model), catalog.ContextOf(model))
		tr = s.trace.beginFor(r, Route{turn: turn, window: window, dirOf: dirOf(provider.Responses, body), tools: tools, imageTurn: drawingTurnID(metadata.Turn), imageCaller: codex.TurnKey(r, callerOf(r).agent), imageProvider: imageProvider, TitleLink: link, Time: start, Agent: callerOf(r).agent, Session: sessionOf(r.Header), Conv: convOf(r.Header, callerOf(r).agent, body, body), ParentSession: titleParentSession(r.Header, metadata, kind), Kind: kind, Model: model, Effort: effort, Tier: tier, Provider: "openai", Subagent: codex.SubagentPickOf(r),
			Order: []Weighed{seat}, Tries: []Try{{ID: seat.ID, Model: model, Effort: effort, Tier: tier, Start: start}}})
		noteChecked(r, sentWhole, maskedHits)
		if m := noteMasked(r, "chat", maskedHits, sentOf(maskedHits, body), tr.ID, "openai", model); m != nil {
			s.trace.update(tr, func(t *Route) { t.Masked = m })
		}
		first.onFirst = s.trace.firstContent(tr)
		live = liveBegin(inflightOf(r.Context()), model, provider.Responses)
		live.routed("openai", model)
		promptRead := s.inspectPrompt(tr, provider.Responses, body, body, sentWhole)
		end = func(status int, msg string, tokens, out int) {
			ms := time.Since(start).Milliseconds()
			ttft, text := first.ms()
			replyDigest := ""
			if captureTitle && status < 400 && msg == "" && !titleReply.truncated {
				replyDigest = titleReplyDigest(titleReply.buf.Bytes(), nil)
			}
			prompt := promptRead() // outside the trace's lock, which reading it takes
			sentPrompt = prompt
			s.trace.update(tr, func(t *Route) {
				// what masking took: magpie's own time isn't split here
				t.Masking = maskingMs(r.Context(), 0)
				// the last try: the turn asked again for an overload has one each
				try := &t.Tries[len(t.Tries)-1]
				try.Done, try.Status, try.Millis, try.Error = true, status, time.Since(try.Start).Milliseconds(), msg
				// the try's first token from its own Start, as its timing's
				// first byte is: a turn asked again for an overload began
				// after the request did
				before := try.Start.Sub(start).Milliseconds()
				fromTry := func(ms int64) int64 {
					if ms <= 0 {
						return 0 // none came
					}
					return max(ms-before, 1)
				}
				try.TTFT, try.FirstText = fromTry(ttft), fromTry(text)
				// its first reasoning, or when it went to the vendor if the
				// stream didn't show it being written (reasonedFrom)
				sentAt := nt.sentAt(try.Start)
				try.FirstReasoning = first.reasonedFrom(try.Start, sentAt, uu.Reasoning)
				try.Net = nt.timing(try.Start, 0)
				t.ReasoningHidden = first.hidesReasoning(provider.Responses, uu.Reasoning)
				try.ReasoningHidden = t.ReasoningHidden
				t.Done, t.Status, t.Error, t.Millis, t.Tokens = true, status, msg, ms, tokens
				if t.TitleLink != nil && isTitleKind(kind) && status < 400 && msg == "" && !titleReply.truncated {
					link := *t.TitleLink
					link.Reply = replyDigest
					t.TitleLink = &link
				}
				t.Output, t.Reasoning, t.TTFT, t.FirstText = out, uu.Reasoning, ttft, text
				t.FirstReasoning = first.reasonedFrom(start, sentAt, uu.Reasoning)
				flow := first.flowFor(uu.Reasoning)
				t.Flow, try.Flow = flow, flow
				// what the reply said it ran at; the ChatGPT backend's
				// "auto"/"default" tell nothing (servedTierAt)
				try.TierServed = servedTierAt(provider.HostOf(base), uu.Tier)
				t.Usage = routeUsage("openai", model, "", uu, try.Tier, try.TierServed)
				if prompt != nil {
					t.Prompt = prompt.calibrated(promptCounted(t.Usage), window)
				}
				try.Served, try.Swapped = served, swapped(model, served)
				t.Served, t.Swapped = try.Served, try.Swapped
			})
		}
	}
	autoReset := false    // a Codex reset looked at, once
	creditsAsked := false // asked again onto the account's credits, once (relayOnCredits)
	resetNote := ""       // what spending it did, for the request log
	resets := 0           // times a large request ChatGPT closed on was asked again (#1628)
	sent := len(body)     // the bytes that went, compressed (provider.CodexCompressed)
	began := start        // when the try now going began
	// failWith tells Codex of a failure before any reply: as the stream's
	// error once it was sent the stream's headers while it waited
	failWith := func(status int, msg string) {
		if kept.sent {
			streamError(w, provider.Responses, kept.model, status, msg)
			return
		}
		writeError(w, provider.Responses, status, msg)
	}
	// handOn notes a try that failed for an overload, which the turn goes
	// on from, after wait: in the trace, and as a row handed on, as the
	// accounts loop notes one
	handOn := func(status int, msg string, wait time.Duration) {
		s.trace.update(tr, func(t *Route) {
			try := &t.Tries[len(t.Tries)-1]
			try.Done, try.Status, try.Error, try.Fail = true, status, msg, failOther
			try.Millis, try.Again = time.Since(try.Start).Milliseconds(), wait.Milliseconds()
			try.Net = nt.timing(try.Start, 0)
		})
		servedProvider, servedAccount := codex.Served(base, r.Header, on)
		rec := usage.Record{RouteID: tr.ID, Time: began, Agent: callerOf(r).agent, Provider: servedProvider, Host: provider.HostOf(base),
			ProviderAccount: servedAccount, Model: modelOf(body), Requested: modelOf(body), Effort: effort,
			Millis: time.Since(began).Milliseconds(), Status: status, Session: sessionOf(r.Header), NativeSession: nativeSessionOf(r.Header),
			Kind: kind, Endpoint: r.URL.Path, HandedOn: true,
			TierAsked: bodyTier(provider.Responses, body), TierSent: bodyTier(provider.Responses, body)}
		failedWith(&rec, status, msg, "")
		appendUsage(r, rec)
		tried = append(tried, fmt.Sprintf("openai: %d %s", status, msg))
	}
	// handOut is handOn for a try the account was out for (codexAccountOut),
	// the trace saying why as a routed try's does
	handOut := func(status int, msg string, body []byte) {
		handOn(status, msg, 0)
		s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1].Fail = failure(status, body) })
	}
	// askAgain pauses wait, Codex kept alive meanwhile, for the turn to be
	// asked again; false when Codex went away in it
	askAgain := func(status int, msg string, wait time.Duration) bool {
		handOn(status, msg, wait)
		busyAgain++
		if !pauseAlive(r.Context(), w, kept, streams, start, wait, nil) {
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1].Gone = true })
			end(status, msg, 0, 0)
			return false
		}
		began, nt = time.Now(), &netTrace{}
		s.trace.update(tr, func(t *Route) {
			again := t.Tries[0]
			t.Tries = append(t.Tries, Try{ID: again.ID, Model: again.Model, Effort: again.Effort, Tier: again.Tier, Start: began})
		})
		first, titleReply = firstToken{start: start, onFirst: s.trace.firstContent(tr)}, capturedBody{}
		return true
	}
	var sniff *usageSniffer
	// how the last try's reply ended, for the log of one that ended early
	// (codexEndedEarly): the read of OpenAI's that failed, the write to
	// the client that did, and the bytes it was passed
	var readErr, writeErr error
	var passed int64
	relayedAcct := "" // magpie's ChatGPT account the turn went out on, if any
	if rest == "/responses" && base != codex.APIBase {
		// the account goes on its credits, its week used up: a reset it
		// spends by itself when the week runs out goes first
		// (resetBeforeCredits)
		if who, out, ok := s.resetBeforeCreditsOn(r.Context(), on); ok {
			autoReset = true
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1].Reset = &AutoReset{Who: who, Text: out.Text()} })
			resetNote = "openai (" + who + "): used one of its resets by itself before its credits (" + out.Text() + ")"
		}
	}
	for {
		// the try's own, which a stream that failed before its reply ends
		// (holdWriter.stop)
		attempt, cancel := context.WithCancel(r.Context())
		defer cancel()
		for tries := 0; ; tries++ {
			// a request asked again within the try (a reset spent, a
			// dropped one, an item taken out) is its Before
			var asking, asked, wrote atomic.Int64
			traced := httptrace.WithClientTrace(attempt, nt.hooks(&asking, &asked, &wrote))
			// through the model's own proxy, when the user gave it one
			ctx := provider.ViaSignedInFor(traced, "codex", modelOf(body))
			if on != nil {
				ctx = on.Via(provider.WithModel(traced, on.ID, modelOf(body)))
			}
			req, err := http.NewRequestWithContext(ctx, r.Method, u, bytes.NewReader(body))
			if err != nil {
				failWith(502, err.Error())
				end(502, err.Error(), 0, 0)
				return
			}
			copyHeaders(req.Header, r.Header)
			if on != nil {
				// the account's own token and id in place of the sign-in's;
				// what Codex said it takes back stays as it said it
				accept := req.Header.Values("Accept")
				if err := on.Sign(ctx, req, provider.Responses, body); err != nil {
					msg := codex.Who("", on) + ": " + err.Error()
					writeError(w, provider.Responses, 502, msg)
					end(502, msg, 0, 0)
					return
				}
				// a sign-in its vendor revoked isn't sent again (#1793)
				if why, ok := provider.RevokedSignIn(on.Account, req); ok {
					writeError(w, provider.Responses, 401, why)
					end(401, why, 0, 0)
					return
				}
				req.Header.Del("Accept")
				for _, v := range accept {
					req.Header.Add("Accept", v)
				}
				// what holds for the sign-in's account alone stays with
				// the sign-in, as in codex.Header: its plan's allowance
				// used up, its turn's routing, its workspace residency
				for _, k := range []string{"x-openai-codex-luna-reserve", "x-codex-turn-state", "x-openai-account-routing-override"} {
					req.Header.Del(k)
				}
			}
			if rest == "/responses" && base == provider.CodexBase {
				// the model and tier the turn goes at, which magpie may
				// have changed from Codex's (codexTiered,
				// codexTierTakenOut), as Codex says them
				providercodex.RoutingHint(req.Header, body)
			}
			// the cookies the account's replies set (backend/codex/cookies.go)
			cookieAcct := ""
			if acct, ok := codex.RelayedAccount(base, r.Header, on); ok {
				cookieAcct = codex.TurnAccount(acct, req.Header)
			}
			codex.SendCookies(req, cookieAcct)
			// left to the transport, the reply comes back plain for the usage in it
			req.Header.Del("Accept-Encoding")
			// a turn to ChatGPT goes zstd-compressed again, as Codex sent it
			// before magpie read it (ylorn on X); an API key's goes plain
			sent = provider.CodexCompressed(req, body)
			// counted for the request's ledger row, as forwardOnce's are (#4456)
			sentUp(r.Context(), sent, len(body))
			res, err = s.client.Do(req)
			res = gotDown(r.Context(), res)
			if err == nil {
				codex.HeardCookies(cookieAcct, req, res)
			}
			if err != nil {
				msg := "OpenAI: " + err.Error()
				if retryInPlace && overload && busyAgain < lastRetries && codex.DroppedUnanswered(r.Context(), err) {
					// the connection closed with nothing of a reply (a
					// proxy's or ChatGPT's front's "EOF" on a fresh
					// connection, which Go doesn't send again by itself):
					// asked again after a moment on a new one, as the
					// accounts loop asks its last account again after the
					// same 502 (aetrox333 on Discord: gpt-6-luna failed
					// in 43ms every time, auto/gpt-6-luna never)
					if !askAgain(502, msg, retryPause<<busyAgain) {
						return
					}
					continue
				}
				if rest == "/responses" {
					msg = codex.Unreached(modelOf(body), err)
				}
				failWith(502, msg)
				end(502, msg, 0, 0)
				return
			}
			if on != nil {
				// one of magpie's accounts: a revoked sign-in shows on its
				// row, to sign in again (#1793)
				noteSignIn(ctx, on.Account, req, res)
			}
			if rest == "/responses" && res.StatusCode == http.StatusTooManyRequests {
				if acct, ok := codex.RelayedAccount(base, r.Header, on); ok {
					// what the refusal says of the account's credits, for
					// asking again on them below (codex.HeardCredits)
					codex.HeardCredits(acct, res.Header)
				}
			}
			if !creditsAsked && rest == "/responses" && base != codex.APIBase && res.StatusCode == http.StatusTooManyRequests && relayOnCredits(on) {
				// the account holds credits and was refused as out of its
				// allowance: ChatGPT may turn away the turn that uses the
				// window up before it spends them, and answers the next
				// on them (Zhenzhen on Discord). Asked again at once,
				// before a reset is looked at, rather than the turn ended
				creditsAsked = true
				msg, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
				res.Body.Close()
				res.Body = io.NopCloser(bytes.NewReader(msg))
				if failure(res.StatusCode, msg) == failQuota {
					s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1].Credits = true })
					continue
				}
			}
			if !autoReset && rest == "/responses" && base != codex.APIBase && res.StatusCode == http.StatusTooManyRequests {
				// the account is out of its allowance: one it lets spend its
				// resets by itself, its week used up, spends one and is asked
				// again — nobody else is there to ask
				autoReset = true
				msg, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
				res.Body.Close()
				res.Body = io.NopCloser(bytes.NewReader(msg))
				if failure(res.StatusCode, msg) == failQuota {
					if who, out, ok := s.autoResetSignedIn(r.Context()); ok {
						s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1].Reset = &AutoReset{Who: who, Text: out.Text()} })
						resetNote = "openai (" + who + "): used one of its resets by itself (" + out.Text() + ")"
						continue
					}
				}
			}
			if retryInPlace && rest == "/responses" && base != codex.APIBase && codex.EdgeMayDrop(res.StatusCode, sent) && resets < lastRetries {
				// ChatGPT closed the connection before answering a large
				// request, which often passes (#1628), or its front couldn't
				// retry one that large (#2034): asked again after a moment,
				// as the accounts loop asks its last one again
				head, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
				res.Body.Close()
				res.Body = io.NopCloser(bytes.NewReader(head))
				if codex.EdgeSaidDrop(res.StatusCode, head) {
					wait := retryPause << resets
					resets++
					select {
					case <-time.After(wait):
						continue
					case <-r.Context().Done():
					}
				}
			}
			if retryInPlace && overload && busyAgain < lastRetries && res.StatusCode >= 400 {
				// the backend too busy for the turn, said as its status
				msg, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
				res.Body.Close()
				res.Body = io.NopCloser(bytes.NewReader(msg))
				if codexBusy(res.StatusCode, msg) {
					if wait, ok := passing(res.StatusCode, res.Header, msg, busyAgain); ok {
						if !askAgain(res.StatusCode, provider.APIError(msg, res.Status), wait) {
							return
						}
						continue
					}
				}
			}
			if rest != "/responses" || tries >= 3 || (res.StatusCode != 400 && res.StatusCode != 404) {
				break
			}
			// an item OpenAI can't take — sealed by another account, or
			// another vendor's that it looks up and doesn't have — is taken
			// out and the rest asked again, rather than the conversation
			// stuck on it for good
			msg, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
			res.Body.Close()
			res.Body = io.NopCloser(bytes.NewReader(msg))
			b, ok := withoutUnreadable(body, msg)
			if !ok {
				break
			}
			body = b
		}
		if rest == "/images/generations" || rest == "/images/edits" {
			if acct, ok := codex.RelayedAccount(base, r.Header, on); ok {
				// Codex's own drawing, relayed: the image window its reply
				// tells is the account's image row (#6412)
				heardCodexImage(acct, res.Header)
			}
		}
		if rest == "/responses" {
			if acct, ok := codex.RelayedAccount(base, r.Header, on); ok {
				// the windows the reply tells of the account it went out on
				// are kept as its usage, and a full one has it read again at
				// once, as a turn served through magpie's accounts has: with
				// Codex's sign-in the only account, every turn comes this way,
				// and the Codex app was moved off a used-up account only at
				// the next look, minutes on, Send greyed until it was
				// restarted (unsplashz on Discord)
				heardCodexLimits(r.Context(), acct, res)
				relayedAcct = acct.Account.User
			}
			// a web page or nothing at all, served 200, is the 502 it stands
			// for (#1012)
			res = notAnAPIReply(res, "OpenAI: ")
			if base != codex.APIBase {
				// still closed on after that: Codex is told what may help,
				// at the 503 it asks again for (#1628)
				res = codex.Dropped(res, sent)
			}
		}
		defer res.Body.Close()
		if base == codex.APIBase && res.StatusCode == http.StatusUnauthorized {
			// Codex signed in with an API key OpenAI refuses — often one a
			// relay issued, left in ~/.codex/auth.json — and one of Codex's own
			// models was picked, which goes out with Codex's own sign-in
			msg, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
			refusal = msg
			writeError(w, provider.Responses, res.StatusCode, codex.KeyRefused(msg))
			if tr != nil {
				s.record(Call{Route: routeOf(tr), Time: start, From: provider.Responses, To: provider.Responses, Model: modelOf(body),
					Provider: "openai", Agent: callerOf(r).agent, Status: res.StatusCode,
					Millis: time.Since(start).Milliseconds(), Error: res.Status, headers: headerLogOf(r.Context())})
			}
			said := res.Status
			if tr == nil {
				said = provider.APIError(msg, res.Status)
			}
			end(res.StatusCode, said, 0, 0)
			return
		}
		if (rest == "/responses" || rest == "/responses/compact") && res.StatusCode >= 400 {
			msg, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
			refusal = msg
			res.Body = io.NopCloser(bytes.NewReader(msg))
			// its credits and resets looked at above, a 429 that names
			// when the account is back holds it till then (codexHolds)
			// (the most the user set a limit rests it: its account's, or
			// the Codex subscription's for Codex's own sign-in, #1421)
			var most time.Duration
			if configured != nil {
				most = configured.LimitRestMost()
			}
			noteCodexHold(holdKey, res.StatusCode, res.Header, msg, relayOnCredits(on), most)
			if codexBusy(res.StatusCode, msg) {
				restOver(res.StatusCode, res.Header, msg)
			}
			if overload && codexBusy(res.StatusCode, msg) && s.codexFallsBack(r, body) {
				// still too busy once asked again: the fallbacks answer
				said := provider.APIError(msg, res.Status)
				handOn(res.StatusCode, said, 0)
				end(res.StatusCode, said, 0, 0)
				s.codexFallBack(w0, r, body0, kept)
				return
			}
			if overload && codexAccountOut(res.StatusCode, msg) && s.codexFallsBack(r, body) {
				// the account out of its allowance (its credits and resets
				// looked at above): the fallbacks answer, as they do for a
				// turn through magpie's accounts, rather than Codex handed
				// the refusal (adorable_piglet on Discord)
				said := provider.APIError(msg, res.Status)
				handOut(res.StatusCode, said, msg)
				end(res.StatusCode, said, 0, 0)
				s.codexFallBack(w0, r, body0, kept)
				return
			}
			if said, ok := codexSaidNothing(rest, modelOf(body), codex.Who(base, on), res, msg); ok {
				// a failure with nothing said of it, which Codex shows as
				// "Unknown error" alone (#409), or a web page Codex shows
				// as its markup: said where the turn, or the compaction
				// (outrageous_piglet on Discord), went
				failWith(res.StatusCode, said)
				if tr != nil {
					s.record(Call{Route: routeOf(tr), Time: start, From: provider.Responses, To: provider.Responses, Model: modelOf(body),
						Provider: "openai", Agent: callerOf(r).agent, Kind: callKind(r.Header), Status: res.StatusCode,
						Millis: time.Since(start).Milliseconds(), Error: said, headers: headerLogOf(r.Context())})
				}
				end(res.StatusCode, said, 0, 0)
				return
			}
		}
		// a stream that may still be asked again, or whose Codex has the
		// stream's headers already, goes through a holdWriter: the frames
		// before a reply held, its reasoning and text let through as they
		// come, an error before them held for the turn to be asked again
		out := w
		var hw *holdWriter
		if overload && streams && (busyAgain < lastRetries || kept.sent || s.codexFallsBack(r, body)) {
			hw = newHoldWriter(w, true)
			hw.alive, hw.streams, hw.ctx, hw.stop = kept, true, r.Context(), cancel
			// reasoning goes to Codex at once, as it always went
			hw.thinkingShown = true
			out = hw
		}
		for k, vs := range res.Header {
			if !codex.HopHeader(k) {
				out.Header()[k] = vs
			}
		}
		if hw != nil && res.StatusCode < 400 && res.Header.Get("Content-Type") == "" {
			// the ChatGPT backend streams without saying so: held as the
			// stream it is
			out.Header().Set("Content-Type", "text/event-stream")
		}
		codex.ModelsEtag(out.Header())
		out.WriteHeader(res.StatusCode)
		stopWatch := func() {}
		if hw != nil {
			stopWatch = hw.watch()
		}
		if rest == "/responses" {
			ct := res.Header.Get("Content-Type")
			if ct == "" && streams { // the ChatGPT backend streams without saying so
				ct = "text/event-stream"
			}
			sniff = newSniffer(provider.Responses, ct)
		}
		f, _ := out.(http.Flusher)
		buf := make([]byte, 32<<10)
		refusal = nil
		readErr, writeErr, passed = nil, nil, 0
		for {
			n, err := res.Body.Read(buf)
			if err != nil && err != io.EOF {
				readErr = err
			}
			if n > 0 {
				if captureTitle {
					titleReply.add(buf[:n])
				}
				if sniff != nil {
					sniff.write(buf[:n])
					first.see(buf[:n])
					tools.add(buf[:n])
				}
				if res.StatusCode >= 400 && len(refusal) < 8<<10 {
					refusal = append(refusal, buf[:n]...)
				}
				m, werr := out.Write(buf[:n])
				passed += int64(m)
				live.observe(buf[:m])
				if werr != nil {
					writeErr = werr
					break
				}
				if f != nil {
					f.Flush()
				}
			}
			if err != nil {
				break
			}
		}
		stopWatch()
		if hw == nil {
			break
		}
		hw.settle()
		if hw.mayAskAgain() && hw.failure != 0 && !hw.refused && codexBusy(hw.failure, hw.errBody()) && r.Context().Err() == nil {
			// the backend too busy for the turn, said on its stream before
			// any of the reply (#1418)
			said := "OpenAI: " + string(hw.errBody())
			if wait, ok := passing(hw.failure, res.Header, hw.errBody(), busyAgain); retryInPlace && ok {
				res.Body.Close()
				if !askAgain(hw.failure, said, wait) {
					return
				}
				continue
			}
			restOver(hw.failure, res.Header, hw.errBody())
			if s.codexFallsBack(r, body) {
				res.Body.Close()
				handOn(hw.failure, said, 0)
				end(hw.failure, said, 0, 0)
				s.codexFallBack(w0, r, body0, kept)
				return
			}
		}
		if hw.mayAskAgain() && hw.failure != 0 && !hw.refused && codexAccountOut(hw.failure, hw.errBody()) && r.Context().Err() == nil && s.codexFallsBack(r, body) {
			// the account out of its allowance, said on its stream before
			// any of the reply: the fallbacks answer
			said := "OpenAI: " + string(hw.errBody())
			res.Body.Close()
			handOut(hw.failure, said, hw.errBody())
			end(hw.failure, said, 0, 0)
			s.codexFallBack(w0, r, body0, kept)
			return
		}
		hw.release()
		break
	}
	if sniff == nil {
		if res.StatusCode >= 400 {
			end(res.StatusCode, provider.APIError(refusal, res.Status), 0, 0)
		}
		return
	}
	call := Call{Time: start, From: provider.Responses, To: provider.Responses, Model: modelOf(body),
		Provider: "openai", Agent: callerOf(r).agent, Kind: kind, Status: res.StatusCode,
		Millis: time.Since(start).Milliseconds(), Fallback: resetNote, headers: headerLogOf(r.Context())}
	if len(tried) > 0 {
		// the overloads it was asked again for, before the one that answered
		call.Fallback = strings.Join(append(tried, call.Fallback), "; ")
		call.Fallback = strings.TrimSuffix(call.Fallback, "; ")
	}
	call.TTFT, call.FirstText = first.ms()
	uu.Add(sniff.usage())
	call.FirstReasoning = first.reasonedFrom(start, nt.sentAt(began), uu.Reasoning)
	call.ReasoningHidden = first.hidesReasoning(provider.Responses, uu.Reasoning)
	uu.Tier = servedTierAt(provider.HostOf(base), uu.Tier)
	call.Flow = first.flowFor(uu.Reasoning)
	call.Usage, served = uu, uu.Served
	errType := ""
	if res.StatusCode >= 400 {
		// its words, the status in front when it said none: the log and
		// the Routing view show why, not just that
		call.Error = provider.APIError(refusal, res.Status)
		errType = provider.ErrorType(refusal)
		if relayedAcct != "" && failure(res.StatusCode, refusal) == failQuota {
			// the account it went out on refused the turn as out of its
			// allowance: read again now, so magpie takes the turns over
			// (codex.out) and the Codex app is told without a restart
			codexMayBeUsedUp(relayedAcct)
		}
	} else if r.Context().Err() != nil && !sniff.whole() {
		// Codex went away mid-reply (Esc, a closed window): nobody
		// failed, and the row says it was canceled, as a routed turn's
		// does, not a clean 200 (#4866)
		call.Status, call.Error = canceled(r.Context())
	} else if sniff.failed != "" {
		// the backend's response.failed (or error event) under a 200:
		// what it said, as serve tells a routed reply's (#4866)
		call.Error, errType = sniff.failed, uu.ErrType
		restOver(streamStatus(sniff.failed), res.Header, []byte(sniff.failed))
	} else if said := codexStreamCut(res, sniff, began, r.Context()); said != "" {
		// the stream's bytes stopped mid-reply, no failure said and no
		// last event reached: the client still there hears it as the
		// stream's failure, not a bare EOF to puzzle over, and the row
		// says why instead of a clean 200 with no usage (#3377)
		call.Status, call.Error = http.StatusBadGateway, said
		// after a blank line, so a line the cut left half written can't
		// take the events streamError writes into its data (#2446, #2580)
		w.Write([]byte("\n\n"))
		streamError(w, provider.Responses, call.Model, call.Status, said)
	}
	if overload && call.Status < 400 && call.Error == "" {
		// answered: an overload after this is a new spell (restOverload)
		codexOverloadAnswered(holdKey, modelOf(body0))
	}
	if line := codexEndedEarly(res, sniff, call.Model, callerOf(r).agent, began, passed, readErr, writeErr, r.Context()); line != "" {
		log.Print(line)
	}
	live.finish(call.Status >= 400, uu.Output)
	end(call.Status, call.Error, uu.Input+uu.Output+uu.CacheRead+uu.CacheWrite, uu.Output)
	call.Route = tr.ID
	call.Masked = s.trace.maskedOf(tr)
	s.record(call)
	servedProvider, servedAccount := codex.Served(base, r.Header, on)
	rec := usage.Record{RouteID: tr.ID, Time: start, Agent: call.Agent,
		Provider: servedProvider, Host: provider.HostOf(base), ProviderAccount: servedAccount, Model: call.Model,
		Requested: call.Model, Served: served,
		Input: uu.Input, Output: uu.Output, CacheRead: uu.CacheRead, CacheWrite: uu.CacheWrite,
		Reasoning: uu.Reasoning, Effort: effort, Millis: call.Millis, Masking: maskingMs(r.Context(), 0),
		// Codex's own sign-in: the request goes as Codex sent it
		TierAsked: bodyTier(provider.Responses, body), TierSent: bodyTier(provider.Responses, body), TierServed: uu.Tier, TTFT: call.TTFT, FirstText: call.FirstText, FirstReasoning: call.FirstReasoning, ReasoningHidden: call.ReasoningHidden, Flow: call.Flow, Status: call.Status, Session: sessionOf(r.Header), NativeSession: nativeSessionOf(r.Header), Kind: call.Kind,
		RequestID: requestID(res.Header), ResponseID: uu.ResponseID, Endpoint: r.URL.Path}
	failedWith(&rec, call.Status, call.Error, errType)
	if up := upBytesOf(r.Context()); up != nil {
		rec.UpBytes, rec.PlainBytes, rec.Socket = up.wire, up.plain, up.socket
		rec.DownBytes = up.downOf()
		rec.UpParts = upParts(sentPrompt, up)
	}
	appendUsage(r, rec)
}

// codexBusy says a failure of the ChatGPT backend's, said as a status or
// on a stream before any reply, is it too busy for the turn (busy): no
// fault of the account's, nor of the request's. Its front closing on the
// request is no overload: a large request's has its own retries
// (codex.EdgeSaidDrop, codex.Dropped), and a small one's goes to Codex as the
// 503 it asks again for (TestCodexResetJudgedByTheBytesSent). A 429 is
// the account's allowance or rate, which isn't outwaited in seconds.
func codexBusy(status int, msg []byte) bool {
	if status == http.StatusTooManyRequests || codex.EdgeSaidDrop(status, msg) || codex.Reset(status, msg) {
		return false
	}
	return busy(status, msg)
}

// codexRouteUnmasked says a turn relayed to the ChatGPT backend on the
// account on, or on Codex's own sign-in (the codex subscription) when on
// is nil, goes there as written: the user set that subscription to go
// unmasked, and every fallback of it too (unredactedRoute).
func codexRouteUnmasked(on *provider.Provider) bool {
	if on != nil {
		return unredactedRoute(*on, "", false, nil)
	}
	p, err := provider.Find("codex")
	if err != nil || p.Account == nil || p.Account.Agent != "codex" {
		return false
	}
	return unredactedRoute(*p, "", false, nil)
}

// codexAccountOut says the ChatGPT backend turned away a turn on Codex's
// own sign-in for the account, not the request: out of its allowance
// (usage_limit_reached, a plan without Codex), of its credits, or rate
// limited — what a turn through magpie's accounts goes on past to the
// next. A 401 is never one: Codex renews its own sign-in on it.
func codexAccountOut(status int, body []byte) bool {
	if status == http.StatusUnauthorized {
		return false
	}
	if status == http.StatusForbidden && fastjson.BodyHas(body, "usage_not_included") {
		return true
	}
	switch failure(status, body) {
	case failQuota, failCredit, failRate:
		return true
	}
	return false
}

// codexFallsBack says Codex's turn on one of its own models has fallbacks
// to go on to (codexFallBack): the Codex subscription's, set in magpie, at
// least one of them found, or a routing group the user built with the
// model in it (provider.GroupsAfter). A turn compacting natively is the backend's to
// answer, and goes nowhere else.
//
// Codex's auto-review on codex-auto-review falls back too where its
// conversation's turns would (codexReviewAfter): no group has that model,
// so with the account out and Codex routed on through a group, every
// review was handed the refusal and failed while the turns went on
// (riverleaf88 on X).
func (s *Server) codexFallsBack(r *http.Request, body []byte) bool {
	model := modelOf(body)
	if model == "" || strings.Contains(model, "/") || compactionTriggerIn(body) {
		return false
	}
	p, _, ok := provider.Resolve("codex/" + model)
	if !ok || p.Account == nil || p.Account.Agent != "codex" {
		return false
	}
	return len(provider.FallbackModels(p)) > 0 || len(provider.GroupsAfter(p.ID+"/"+model)) > 0 ||
		len(s.codexReviewAfter(r, p, model, body)) > 0
}

// codexReviewAfter is where Codex's auto-review on codex-auto-review goes
// on to when the Codex subscription can't take it (the account out of its
// allowance, every account held at its cap), after the subscription's own
// fallbacks: where the turns of the conversation it reviews go on to.
// That conversation on one of magpie's models, the model itself, when
// magpie serves it to this caller (servedSession); on one of Codex's own,
// the routing groups the user built with that model in them
// (provider.GroupsAfter), which a turn on it goes on to. Codex asks its
// reviewer by OpenAI's name whatever the conversation is on (codex-rs
// guardian reviewer_config.rs, approval_review_preferred_model), and only
// the ChatGPT backend serves it. nil for any other request.
func (s *Server) codexReviewAfter(r *http.Request, p provider.Provider, model string, body []byte) []string {
	lead := s.codexReviewLead(r, p, model, body)
	if lead == "" {
		return nil
	}
	if strings.Contains(lead, "/") {
		to := s.servedSession(r, lead)
		if to == "" {
			return nil
		}
		if q, _, ok := provider.Resolve(to); ok && q.ID == p.ID && !provider.IsGroupRef(to) {
			// the subscription itself, under another name: out too
			return nil
		}
		return []string{to}
	}
	return provider.GroupsAfter(p.ID + "/" + lead)
}

// codexReviewLead is the model the conversation Codex's auto-review on
// codex-auto-review through p, the Codex subscription, reviews is on: one
// of Codex's own by its bare name, or one of magpie's ids; "" for any
// other request, or a conversation magpie has seen no turn of.
func (s *Server) codexReviewLead(r *http.Request, p provider.Provider, model string, body []byte) string {
	if p.ID != "codex" || p.Account == nil || p.Account.Agent != "codex" || !strings.EqualFold(strings.TrimSpace(model), providercodex.AutoReview) {
		return ""
	}
	lead, _, _ := s.codexLeads.lookup(r, body)
	lead = strings.TrimPrefix(lead, "codex/")
	if strings.EqualFold(lead, model) {
		return ""
	}
	return lead
}

// codexFallBack serves Codex's turn on its own sign-in, which the backend
// was too busy for however often it was asked again, from the Codex
// subscription's fallbacks, as serve goes on to them for a turn through
// magpie's accounts; the account itself is not asked again (handedOnOf).
// kept is what Codex was sent while it waited: the stream's headers, once
// it had them, which the fallback's reply follows.
func (s *Server) codexFallBack(w http.ResponseWriter, r *http.Request, body []byte, kept *keptAlive) {
	id := "codex/" + modelOf(body)
	body, _ = codexInputAs(codex.WithModel(body, id), true, s.nativeCompactionFor(id))
	s.serve(w, r.WithContext(context.WithValue(r.Context(), codex.HandedOnKey{}, kept)), provider.Responses, body)
}

func handedOnOf(r *http.Request) *keptAlive {
	k, _ := r.Context().Value(codex.HandedOnKey{}).(*keptAlive)
	return k
}

// fallbacksOnly is cands without model's own on provider id, pl with
// them: a request handed on to the fallbacks (codexFallBack) after the
// account was asked as often as it is asked.
func fallbacksOnly(cands []candidate, pl planned, id, model string) ([]candidate, planned) {
	own := func(c candidate) bool { return c.p.ID == id && c.model == model }
	var kept []candidate
	var order []Weighed
	for i, c := range cands {
		if !own(c) {
			kept = append(kept, c)
			order = append(order, pl.order[i])
		}
	}
	cands, pl.order = kept, order
	pl.held = slices.DeleteFunc(slices.Clone(pl.held), own)
	pl.capped = slices.DeleteFunc(slices.Clone(pl.capped), own)
	var unlisted []candidate
	var unlistedW []Weighed
	for i, c := range pl.unlisted {
		if !own(c) {
			unlisted = append(unlisted, c)
			unlistedW = append(unlistedW, pl.unlistedW[i])
		}
	}
	pl.unlisted, pl.unlistedW = unlisted, unlistedW
	return cands, pl
}

// withoutUnreadable is body without what OpenAI's refusal msg says it
// can't read: the item it names, what another account sealed
// (withoutSeals: a web search's too, #3887), or a member of Codex's
// passthrough it doesn't know.
func withoutUnreadable(body, msg []byte) ([]byte, bool) {
	if f, ok := refusedPassthrough(msg); ok {
		// a member of Codex's passthrough the backend doesn't know yet
		// (passthrough_refused.go)
		return withoutPassthrough(body, f)
	}
	if codex.AgentMessageRefused.Match(wordsOf(msg)) {
		// the ChatGPT backend doesn't run MultiAgentV2 for this model and
		// turns its agent_message items away: each plain one is asked again
		// as the user's turn (codex.WithoutAgentMessages)
		return codex.WithoutAgentMessages(body)
	}
	if !foreignReasoning.Match(msg) && !fastjson.BodyHas(bytes.ToLower(msg), "not found") {
		return nil, false
	}
	if m := codex.UnreadableItem.FindSubmatch(msg); m != nil {
		if b, ok := codex.WithoutItem(body, string(m[1])); ok {
			return b, true
		}
	}
	if foreignReasoning.Match(msg) {
		return withoutSeals(body)
	}
	return nil, false
}

// codexSaidNothing is what Codex is told of a failure OpenAI answered a
// turn or a compaction with that it can't show: an empty body, which
// Codex shows as "unexpected status 502 Bad Gateway: Unknown error"
// (#409, outrageous_piglet on Discord: a compaction), or a web page in
// place of an API error, which it shows as markup. ok is false for an
// error Codex reads as it came.
func codexSaidNothing(rest, model, who string, res *http.Response, msg []byte) (string, bool) {
	t := bytes.TrimSpace(msg)
	page := len(t) > 0 && (htmlStart.Match(t) || strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "text/html"))
	if len(t) > 0 && !page {
		return "", false
	}
	if rest == "/responses" && len(t) == 0 && who == "OpenAI" {
		return codex.FailedEmpty(model, res.Status), true
	}
	what := "this turn"
	if rest == "/responses/compact" {
		what = "this compaction"
	}
	said := " and said nothing more"
	if page {
		said = " with a web page in place of an API error"
		if title := provider.PageTitle(msg); title != "" {
			said += " (“" + title + "”)"
		}
	}
	return who + " answered " + what + " for " + model + " " + res.Status + said +
		". " + model + " is one of Codex's own models, which goes to OpenAI, not to a provider in magpie; try again later, " +
		"or pick one of magpie's models in Codex (provider/model, or set it in magpie's Agents view)", true
}

// codexStreamCut says when a relayed stream was cut mid-reply: an SSE reply
// whose bytes stopped with no failure said and no last event reached, its
// client still there to hear of it. Left alone the reply just ends: Codex
// read a bare EOF, "stream disconnected before completion", and the row
// recorded a clean 200 with nothing of why — every reply the ChatGPT
// backend cut about two minutes in said nothing else for days (#3377).
// The text carries how long the stream had gone, so a cut's fixed shape
// shows in the log.
func codexStreamCut(res *http.Response, sniff *usageSniffer, began time.Time, ctx context.Context) string {
	if res.StatusCode >= 400 || !sniff.sse || sniff.failed != "" || sniff.whole() || ctx.Err() != nil {
		return ""
	}
	return "OpenAI closed the stream " + time.Since(began).Round(time.Second).String() + " into the reply, " +
		"before its last event: response.completed never came, and the usage with it. " +
		"The reply is lost, and asking again sends the turn whole"
}

// codexEndedEarly is the app.log line of a relayed Codex stream that
// ended before its last event, "" for one that came whole or failed with
// a status: which side ended it, and how. Codex says only what its HTTP
// client says of a connection that broke under a reply, "error decoding
// response body" (reqwest's words for any failed read of a body), so the
// log tells a reply OpenAI broke off (its read's error, or a clean end
// before response.completed) from a client that went away or couldn't be
// written to (wjh66 on Discord: "reconnecting 5/5", then that error, and
// nothing in app.log).
func codexEndedEarly(res *http.Response, sniff *usageSniffer, model, agent string, began time.Time, passed int64, readErr, writeErr error, ctx context.Context) string {
	if res == nil || sniff == nil || res.StatusCode >= 400 {
		return ""
	}
	if sniff.sse && sniff.whole() {
		return ""
	}
	// a body not a stream's has no last event to miss: only a read or a
	// write that failed, or a client gone, ended it early
	if !sniff.sse && readErr == nil && writeErr == nil && ctx.Err() == nil {
		return ""
	}
	agent = cmp.Or(agent, "the client")
	upstream := "OpenAI ended the stream"
	if readErr != nil {
		upstream = "reading OpenAI's stream failed (" + readErr.Error() + ")"
	}
	var client string
	switch {
	case writeErr != nil:
		client = "writing to " + agent + " failed (" + writeErr.Error() + ")"
	case ctx.Err() != nil:
		client = agent + " went away (" + context.Cause(ctx).Error() + ")"
	case sniff.failed != "":
		client = agent + " was passed OpenAI's failure"
	default:
		client = agent + " was told it as response.failed"
	}
	before := "before its last event"
	if !sniff.sse {
		before = "before its end"
	}
	return fmt.Sprintf("gateway: codex: the reply of %s ended %s in, %s, %d bytes passed on: %s; %s",
		cmp.Or(model, "(no model)"), time.Since(began).Round(time.Millisecond), before, passed, upstream, client)
}

// routeOf is the id of the route a Codex relay opened, so the call it
// records is the one the Routing page's "Request and response" opens (#2481);
// 0 for a compaction, which opens none.
func routeOf(tr *Route) int64 {
	if tr == nil {
		return 0
	}
	return tr.ID
}

// callKind is what an agent made a call for when it isn't a turn of the
// conversation, as Codex names it in x-openai-subagent: "guardian" (auto
// review of an approval), "review", "compact", "memory_consolidation",
// "thread_title", "collab_spawn"… A turn Codex sends on Luna Reserve, once
// the plan's own allowance is used up, is "luna_reserve". A call Codex
// makes on a hidden thread of its own goes without x-openai-subagent: its
// x-codex-turn-metadata names the thread's source instead — "thread_title"
// for the title of a new chat (#314), "guardian_review". A web search
// magpie runs for a model that can't search is "web_search", and an advisor
// call magpie runs for Claude Code's advisor tool "advisor". DSH marks its
// compaction with x-deepseek-harness-compact: "compact" too.
func callKind(h http.Header) string {
	v := strings.TrimSpace(h.Get("x-openai-subagent"))
	if v == "" && h.Get("x-openai-memgen-request") != "" {
		v = "memgen"
	}
	if v == "" {
		v = codex.ThreadSource(h.Get("x-codex-turn-metadata"))
	}
	if v == "" && dshCompacts(h) {
		v = KindCompact // DSH's compaction of its context
	}
	if v == "" && h.Get("User-Agent") == SearchAgent {
		v = "web_search"
	}
	if v == "" && h.Get("User-Agent") == VisionAgent {
		v = "vision"
	}
	if v == "" && h.Get("User-Agent") == RouterAgent {
		v = "routing" // a group's classifier, asked before the turn (#1839)
	}
	if v == "" && h.Get("User-Agent") == AdvisorAgent {
		v = usage.KindAdvisor // Claude Code's advisor, run by magpie (advise)
	}
	if v == "" && h.Get("User-Agent") == ReviewAgent {
		v = usage.KindGroupReview
	}
	if v == "" && h.Get("x-openai-codex-luna-reserve") != "" {
		v = "luna_reserve"
	}
	if len(v) > 40 {
		v = v[:40]
	}
	return v
}

func copyHeaders(dst, src http.Header) {
	for k, vs := range src {
		// what a proxy in front of magpie says of the caller isn't the
		// ChatGPT backend's (proxyIdentity)
		if !codex.HopHeader(k) && !proxyIdentity(k) && http.CanonicalHeaderKey(k) != "Host" && http.CanonicalHeaderKey(k) != AccountHeader {
			dst[k] = vs
		}
	}
}

// codexBackendList is the backend's model list for r's sign-in: the last
// one asked when it is fresh, or at once while it is asked again; else
// what an ask brings within codex.ModelsWait. One ask at a time for each
// sign-in, whoever is waiting on it. body is nil when there is none;
// deny, when the backend refused the sign-in.
func (s *Server) codexBackendList(r *http.Request) (body []byte, etag string, deny *http.Response, denyBody []byte) {
	key := codex.ListKey(r)
	codex.Lists.Lock()
	e := codex.Lists.At[key]
	if e == nil {
		e = &codex.Listed{}
		codex.Lists.At[key] = e
	}
	if e.Body != nil && time.Since(e.Got) < codex.ListFor {
		defer codex.Lists.Unlock()
		return e.Body, e.Etag, nil, nil
	}
	if e.Asked == nil {
		// a refusal an ask before had is no answer for this one
		e.Asked, e.Deny, e.DenyBody = make(chan struct{}), nil, nil
		codex.Lists.Asking.Add(1)
		go s.askCodexList(r.Context(), r.Header.Clone(), r.URL.RawQuery, e, e.Asked)
	}
	asked, stale := e.Asked, e.Body != nil
	codex.Lists.Unlock()
	if !stale {
		t := time.NewTimer(codex.ModelsWait)
		select {
		case <-asked:
		case <-t.C:
		case <-r.Context().Done():
		}
		t.Stop()
	}
	codex.Lists.Lock()
	defer codex.Lists.Unlock()
	return e.Body, e.Etag, e.Deny, e.DenyBody
}

// askCodexList asks the backend for its list into e, past the request
// that started it, and closes done.
func (s *Server) askCodexList(rctx context.Context, h http.Header, query string, e *codex.Listed, done chan struct{}) {
	defer codex.Lists.Asking.Done()
	var body, denyBody []byte
	var etag string
	var deny *http.Response
	defer func() {
		codex.Lists.Lock()
		if body != nil {
			e.Body, e.Etag, e.Got, e.Deny, e.DenyBody = body, etag, time.Now(), nil, nil
		} else if deny != nil {
			// a sign-in to renew: the next caller waits on the backend
			// again and sees it, nothing stale handed out meanwhile
			e.Body, e.Deny, e.DenyBody = nil, deny, denyBody
		}
		e.Asked = nil
		codex.Lists.Unlock()
		close(done)
	}()
	u := provider.CodexBase + "/models"
	if query != "" {
		u += "?" + query
	}
	ctx, cancel := context.WithTimeout(provider.ViaSignedIn(context.WithoutCancel(rctx), "codex"), codex.ListFetch)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return
	}
	copyHeaders(req.Header, h)
	// the whole list, shared by every caller, whatever one of them had
	for _, k := range []string{"Accept-Encoding", "If-None-Match", "If-Modified-Since"} {
		req.Header.Del(k)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	res.Body.Close()
	var list struct {
		Models []any `json:"models"`
	}
	if res.StatusCode < 300 && json.Unmarshal(b, &list) == nil && list.Models != nil {
		body, etag = b, res.Header.Get("ETag")
		// the versions as the backend says them, before any is stamped
		// (see codexcat.V1)
		codexcat.Remember(list.Models)
	} else if res.StatusCode == 401 || res.StatusCode == 403 {
		deny, denyBody = &http.Response{StatusCode: res.StatusCode, Header: res.Header}, b
	}
}

func keepCodexListAuth(r *http.Request, identified bool) *http.Request {
	models := r.Method == http.MethodGet && r.URL.Path == codex.Path+"/models"
	turn := r.Method == http.MethodPost && r.URL.Path == codex.Path+"/responses"
	if !models && !turn {
		return r
	}
	auth := ""
	if identified {
		auth = r.Header.Get("Authorization")
	}
	a := strings.TrimSpace(auth)
	if len(a) <= 7 || !strings.EqualFold(a[:7], "Bearer ") {
		auth = ""
	} else {
		token := strings.TrimSpace(a[7:])
		if token == "" || token == Token || strings.HasPrefix(token, Token+"-") || access.Named(token) || access.Default(token) {
			auth = ""
		}
	}
	return r.WithContext(context.WithValue(r.Context(), codex.ListAuth{}, auth))
}

// codexModels is the ChatGPT backend's model list for this sign-in, with
// magpie's models after it. Should the backend not answer, or not in
// time, Codex's last list of its own stands in.
func (s *Server) codexModels(w http.ResponseWriter, r *http.Request) {
	if auth, kept := r.Context().Value(codex.ListAuth{}).(string); kept {
		if auth == "" {
			writeError(w, provider.Responses, http.StatusUnauthorized, "a ChatGPT sign-in is required for the Codex backend model list")
			return
		}
		// Both the cache key and the backend ask use the client's sign-in,
		// after the gateway's guards have judged its key. No gateway key
		// or internal token belongs in the request to ChatGPT.
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", auth)
		for _, h := range []string{"x-api-key", "x-goog-api-key", "x-openai-actor-authorization"} {
			r.Header.Del(h)
		}
		if q := r.URL.Query(); q.Has("key") {
			q.Del("key")
			r.URL.RawQuery = q.Encode()
		}
	}
	var own []any
	body, etag, deny, denyBody := s.codexBackendList(r)
	// A sign-in the backend calls revoked (401 token_revoked, "Encountered
	// invalidated oauth token", provider.SignInRevoked) is answered as a
	// backend that didn't answer: Codex's last list of its own, magpie's
	// models after it. Passed through, Codex tried one refresh, which
	// fails for good for such a sign-in (openai/codex login/src/auth/
	// manager.rs: refresh_token_expired, _reused, _invalidated), and kept
	// its bundled list, so magpie's models were gone from the picker until
	// the user signed in again (jjt on Discord, #4308). Nothing is kept of
	// it: the next ask goes to the backend again, so a sign-in made again
	// has its list at once, and Codex still learns of the dead sign-in on
	// a turn of its own models, whose 401 goes to it as it came. Any other
	// 401 or 403 ("token expired", for a refresh to mend) is Codex's to see.
	if deny != nil && provider.SignInRevoked(deny.StatusCode, denyBody) {
		deny, body, etag = nil, nil, ""
	}
	if deny != nil {
		// a sign-in to renew is Codex's to see
		w.Header().Set("Content-Type", deny.Header.Get("Content-Type"))
		w.WriteHeader(deny.StatusCode)
		w.Write(denyBody)
		return
	}
	if body != nil {
		// each caller's own copy: what follows writes into the entries
		var list struct {
			Models []any `json:"models"`
		}
		json.Unmarshal(body, &list)
		own = list.Models
	}
	// what follows reads the providers seven times over (the catalog, the
	// codex provider's picks and windows, the list's tag): held, they are
	// built once, where each build read every agent's sign-in, and
	// together held the answer past Codex's 5 s (#746)
	defer provider.Hold()()
	cached := own == nil
	if cached {
		for _, e := range codexcat.CacheEntries() {
			own = append(own, e)
		}
	}
	all := codexMerged(own, cached)
	// the list is the backend's and magpie's, and so is its ETag
	w.Header().Set("ETag", codexcat.WithTag(etag, codex.ListTag()))
	writeJSON(w, 200, map[string]any{"models": all})
}

// codexMerged is the list magpie hands a Codex beside its ChatGPT sign-in:
// own, the backend's entries (cached when they are Codex's last list, not
// the backend's answer), as the user narrowed and set them on the codex
// provider, with magpie's models after them. The entries are written into.
func codexMerged(own []any, cached bool) []any {
	defer provider.Hold()()
	// the slugs the sign-in's list has, before the user's narrowing: a
	// ChatGPT account's model it lacks is listed by magpie's id after it
	// (provider.CodexListedBeside)
	backend := make(map[string]bool, len(own))
	valid := own[:0]
	for _, m := range own {
		if o, ok := m.(map[string]any); ok && codexcat.CompleteNative(o) {
			backend[o["slug"].(string)] = true
			valid = append(valid, o)
		}
	}
	own = valid
	// the windows the user set on the codex provider, as /v1/models says
	// them (#674); a cached entry, which keeps what magpie handed Codex
	// last, takes the account's own list's back when none is set
	window, capAt := provider.CodexNativeWindow(cached), settings.Shared().ContextCap
	// and the thresholds the user set there, which Codex compacts at
	// within that window
	compact := provider.CodexNativeCompact()
	for _, m := range own {
		if o, ok := m.(map[string]any); ok {
			slug, _ := o["slug"].(string)
			base, _ := o["context_window"].(float64) // decoded backend or cache JSON
			top, _ := o["max_context_window"].(float64)
			if n, most, ok := window(slug, int(base), int(top)); ok {
				codexcat.Window(o, n, most)
			} else {
				// none the user set: the longest context for every model
				// holds (settings.ContextCap)
				codexcat.Cap(o, capAt)
			}
			codexcat.Compacts(o, compact(slug), cached)
		}
	}
	// The backend lists every model the ChatGPT account can reach. When the
	// user picked among them on the codex provider, keep the list to those:
	// their pick governs Codex's own models, not just magpie's added ones.
	// A hidden one stays: it is never in a picker, magpie's included
	// (parseCodexModels), and Codex uses it for jobs of its own. One of them
	// is codex-auto-review. Without it in the list, Codex's auto-review runs
	// on the conversation's own model at low effort
	// (codex-rs/ext/guardian-reviewer select_review_model), and so it is
	// charged where that model is (#1460).
	if keep, narrowed := provider.CodexNativePicked(); narrowed {
		kept := own[:0]
		for _, m := range own {
			o, _ := m.(map[string]any)
			if v, _ := o["visibility"].(string); v == "hide" {
				kept = append(kept, m)
				continue
			}
			if slug, _ := o["slug"].(string); slug != "" && !keep[slug] {
				continue
			}
			kept = append(kept, m)
		}
		own = kept
	}
	// and the ones taken out of Codex's list on the Agents page
	if off := provider.CodexNativeHidden(); len(off) > 0 {
		kept := own[:0]
		for _, m := range own {
			o, _ := m.(map[string]any)
			if slug, _ := o["slug"].(string); off[slug] {
				continue
			}
			kept = append(kept, m)
		}
		own = kept
	}
	// and all of them with Show Codex's own models off: the picker offers
	// magpie's alone. The model Codex is set to and the ones magpie serves
	// stay; a hidden job (codex-auto-review) stays as it does above
	// (iiiiiimone on X: the switch left Codex's picker as it was)
	if out := provider.CodexOwnLeftOut(""); out != nil {
		kept := own[:0]
		for _, m := range own {
			o, _ := m.(map[string]any)
			slug, _ := o["slug"].(string)
			if v, _ := o["visibility"].(string); v != "hide" && slug != "" && out(slug) {
				continue
			}
			kept = append(kept, m)
		}
		own = kept
	}
	// and the ones the user disabled (#1867), which are refused (codexNativeOff)
	if len(provider.DisabledModels()) > 0 {
		kept := own[:0]
		for _, m := range own {
			o, _ := m.(map[string]any)
			if slug, _ := o["slug"].(string); slug != "" {
				if _, off := codexNativeOff(slug); off {
					continue
				}
			}
			kept = append(kept, m)
		}
		own = kept
	}
	// multi-agent V1 when the user asked for it (#141): the version is all
	// that changes
	if codexcat.V1() {
		for _, m := range own {
			if o, ok := m.(map[string]any); ok {
				codexcat.Stamp(o)
			}
		}
	}
	// and the auto-review model the user picked (#938)
	autoReview := codexcat.AutoReviewModel()
	for _, m := range own {
		if o, ok := m.(map[string]any); ok {
			codexcat.AutoReview(o, autoReview)
		}
	}
	// a Codex here for account failover alone, not connected to magpie,
	// keeps to its own models (#1385: 62 of magpie's were in its list)
	ms := provider.CodexListedBeside(backend)
	// Codex's own, as the user left them in its list, and a ChatGPT
	// account's that the sign-in's list lacks
	mine := make(map[string]bool, len(own))
	for _, m := range own {
		if o, ok := m.(map[string]any); ok {
			if slug, _ := o["slug"].(string); slug != "" {
				mine[slug] = true
			}
		}
	}
	for _, m := range ms {
		if codexcat.ChatGPTOwn(m.ID) {
			mine[m.ID] = true
		}
	}
	all := append(own, codexcat.Entries(ms, len(own)+100)...)
	if at, ok := provider.CodexOrder(); ok {
		codexcat.Order(all, at)
	}
	// the Codex app and its VS Code extension read the first 100 alone:
	// hidden ones go last, and Codex's own and the ones the user uses are
	// among the 100, wherever the user's order put them (maiya on Discord)
	codexcat.FitOwn(all, usage.CodexUsed(), func(slug string) bool { return mine[slug] })
	return all
}

// codexInput restores summaries magpie made. For a magpie model, it also
// replaces Codex's compaction trigger with a request to summarise the input.
// OpenAI's own models keep the trigger for their backend to handle.
func codexInput(body []byte, magpieModel bool) (_ []byte, compact bool) {
	return codexInputAs(body, magpieModel, false)
}

// codexInputAs is codexInput, the trigger kept for a magpie model too
// when native says its provider compacts natively (NativeCompaction,
// #1099): the summaries magpie made before are still restored.
func codexInputAs(body []byte, magpieModel, native bool) (_ []byte, compact bool) {
	if !fastjson.AnyInputItem(body, func(it []byte) bool { return codex.InputItemChanges(it, magpieModel, native) }) {
		return body, false
	}
	var q map[string]json.RawMessage
	if json.Unmarshal(body, &q) != nil {
		return body, false
	}
	var items []map[string]any
	if json.Unmarshal(q["input"], &items) != nil {
		return body, false
	}
	changed := false
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		switch it["type"] {
		case "compaction", "compaction_summary":
			enc, _ := it["encrypted_content"].(string)
			msg, ours := codexsummary.Message(enc)
			if !ours {
				out = append(out, it) // OpenAI's own, for OpenAI
				continue
			}
			changed = true
			if msg != nil {
				out = append(out, msg)
			}
		case "compaction_trigger":
			if !magpieModel || native {
				out = append(out, it)
				continue
			}
			changed, compact = true, true
			out = append(out, codex.UserMessage(codex.CompactPrompt))
		case "reasoning":
			// OpenAI accepts no reasoning content parts in replayed input.
			// Drop the item so its encrypted_content cannot fail there too.
			if !magpieModel {
				if content, present := it["content"]; present && content != nil {
					parts, ok := content.([]any)
					if !ok || len(parts) > 0 {
						changed = true
						continue
					}
				}
				// Nor reasoning with nothing sealed in it — another vendor's,
				// only an id (rs_…): OpenAI, which keeps nothing (store is
				// false), looks the id up and answers 404 "Item … not found".
				// Nor Claude's block magpie carried in one (claudeseal),
				// which OpenAI would refuse as invalid_encrypted_content:
				// before magpie carried it, the item had nothing sealed
				if enc, _ := it["encrypted_content"].(string); enc == "" || claudeseal.Is(enc) {
					changed = true
					continue
				}
			}
			out = append(out, it)
		default:
			out = append(out, it)
		}
	}
	if !changed {
		return body, false
	}
	if compact {
		// Responses Lite offers Codex's tools as an additional_tools input
		// item, not in tools (codex/gpt-6-astra's entry is Codex's own):
		// left in, the summary request still offered every one of them,
		// and the model could call one rather than write the summary
		// (likely WuSix's "the model wrote no summary", 3 times in a row,
		// on Discord)
		kept := out[:0]
		for _, it := range out {
			if it["type"] != additionalToolsItem {
				kept = append(kept, it)
			}
		}
		out = kept
	}
	b, _ := json.Marshal(out)
	q["input"] = b
	if compact {
		// the summary is text; a tool call would be no summary, so it
		// offers none. Otherwise it goes as Codex asks for its own summary
		// from a provider it reaches itself: "tools": [] (not left out,
		// #1511), streamed with its tool_choice — a relay in front of the
		// ChatGPT backend turns away one that isn't ("invalid codex
		// request", #292)
		q["tools"] = json.RawMessage("[]")
		q["tool_choice"] = json.RawMessage(`"auto"`)
		q["parallel_tool_calls"] = json.RawMessage("false")
		if cm, ok := codex.LocalCompactionMeta(q["client_metadata"]); ok {
			q["client_metadata"] = cm
		}
	}
	nb, err := fastjson.Marshal(q)
	if err != nil {
		return body, false
	}
	return nb, compact
}

// refusesInput is a 400 refusing a Responses request over its input: the
// error's param is the input, as OpenAI's own is for an item it can't find
// and a relay in front of it passes on with a message of its own ("bad
// response status code 400", #1044), or the error names an item by id.
func refusesInput(status int, b []byte) bool {
	if !badRequest(status) {
		return false
	}
	var e struct {
		Error struct {
			Param any `json:"param"`
		} `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil {
		if p, _ := e.Error.Param.(string); p == "input" || strings.HasPrefix(p, "input[") || strings.HasPrefix(p, "input.") {
			return true
		}
	}
	return codex.UnreadableItem.Match(b)
}

// refusesReasoningText is a 400 refusing the reasoning text in a Responses
// request: the item the refusal names is reasoning with text in it.
func refusesReasoningText(status int, b, body []byte) bool {
	if !badRequest(status) {
		return false
	}
	m := codex.ReasoningContentRefusal.FindSubmatch(b)
	if m == nil {
		return false
	}
	it := gjson.GetBytes(body, "input."+string(m[1]))
	return it.Get("type").String() == "reasoning" && len(it.Get("content").Array()) > 0
}

// refusesCitationOffsets is a 400 refusing a Responses request over a
// citation that lacks the offsets OpenAI's schema wants.
func refusesCitationOffsets(status int, b []byte) bool {
	return badRequest(status) && codex.CitationOffsetRefusal.Match(b)
}

// withoutOffsetlessCitations is a Responses request without the
// output_text annotations that lack the offsets OpenAI's schema wants on
// every one, as another vendor's Responses reply wrote them (Volcengine
// Ark's url_citation, #4921): Codex stored the reply magpie relayed, and
// where that schema holds — the ChatGPT backend, OpenAI's API, a relay in
// front of them — the replay was refused whole, every turn of the thread
// with it. Such an annotation goes; the text, and a citation with its
// offsets, stay as they came.
func withoutOffsetlessCitations(body []byte) []byte {
	if !fastjson.BodyHas(body, `"annotations"`) || !fastjson.AnyInputItem(body, itemCitesWithoutOffsets) {
		return body
	}
	q, err := fastjson.RawObject(body)
	if err != nil {
		return body
	}
	items, err := fastjson.RawArray(q["input"])
	if err != nil {
		return body
	}
	changed := false
	for i, raw := range items {
		if !itemCitesWithoutOffsets(raw) {
			continue
		}
		it, err := fastjson.RawObject(raw)
		if err != nil {
			continue
		}
		parts, err := fastjson.RawArray(it["content"])
		if err != nil {
			continue
		}
		itemChanged := false
		for j, p := range parts {
			part, err := fastjson.RawObject(p)
			if err != nil || string(part["type"]) != `"output_text"` {
				continue
			}
			notes := fastjson.ElementsOf(part["annotations"])
			if notes == nil {
				continue
			}
			kept := notes[:0]
			dropped := false
			for _, a := range notes {
				if annotationLacksOffsets(a) {
					dropped = true
					continue
				}
				kept = append(kept, a)
			}
			if dropped {
				part["annotations"], _ = fastjson.MarshalPlain(kept)
				parts[j], _ = fastjson.MarshalPlain(part)
				itemChanged = true
			}
		}
		if itemChanged {
			it["content"], _ = fastjson.MarshalPlain(parts)
			items[i], _ = fastjson.MarshalPlain(it)
			changed = true
		}
	}
	if !changed {
		return body
	}
	q["input"], _ = fastjson.MarshalPlain(items)
	nb, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return nb
}

// itemCitesWithoutOffsets is whether it, an input item, carries an
// output_text annotation without the offsets OpenAI's schema wants, read
// as the scan reads it, without decoding the conversation.
func itemCitesWithoutOffsets(it []byte) bool {
	if !fastjson.BodyHas(it, `"annotations"`) {
		return false
	}
	for _, part := range fastjson.ElementsOf(fastjson.MemberOrNil(it, "content")) {
		if typ, _ := fastjson.StringBytes(fastjson.MemberOrNil(part, "type")); string(typ) != "output_text" {
			continue
		}
		for _, a := range fastjson.ElementsOf(fastjson.MemberOrNil(part, "annotations")) {
			if annotationLacksOffsets(a) {
				return true
			}
		}
	}
	return false
}

// plainItemIDs is a Responses request whose input items' ids are of
// [A-Za-z0-9_-] only and of codex.ItemIDCap characters at most, as OpenAI takes
// them, and the rest of the request byte for byte. Another vendor's reply
// can hand the agent an item whose id has more in it — Muse Spark on
// OpenCode's reasoning id is two joined with a colon ("rs_6aca…:rs_01a1…")
// — and the agent sends it back on every later turn, after a switch too,
// where OpenAI and Copilot turn the whole request away over it (echo_ts).
// Such reasoning goes: an upstream that checks ids never made it, so its
// encrypted_content is another vendor's, which it couldn't read either.
// Reasoning of the characters they take, but longer than they take
// (Copilot's own, #4525), keeps its place, its id bound; any other item (a
// message, a call) keeps what it says, its id left out when it was long and
// may be (codex.IDOptional), bound when it was long and may not (codex.BoundItemID), or
// with each other character as "_"; a call's call_id, which its output
// names it by, stays as it was.
func plainItemIDs(body []byte) []byte {
	if !fastjson.BodyHas(body, `"id"`) {
		return body
	}
	if !fastjson.AnyInputItem(body, func(it []byte) bool {
		id, _ := fastjson.StringBytes(fastjson.MemberOrNil(it, "id"))
		return len(id) > codex.ItemIDCap || len(id) > 0 && !fastjson.SafeID(id)
	}) {
		return body
	}
	var q map[string]json.RawMessage
	if json.Unmarshal(body, &q) != nil {
		return body
	}
	var items []json.RawMessage
	if json.Unmarshal(q["input"], &items) != nil {
		return body
	}
	changed := false
	kept := items[:0:0]
	for _, raw := range items {
		var it map[string]json.RawMessage
		var typ, id string
		if json.Unmarshal(raw, &it) != nil || json.Unmarshal(it["id"], &id) != nil || id == "" ||
			len(id) <= codex.ItemIDCap && wire.SafeIDChars.MatchString(id) {
			kept = append(kept, raw)
			continue
		}
		changed = true
		// another vendor's reasoning goes; the vendor's own, only too
		// long, stays with its seal
		if json.Unmarshal(it["type"], &typ) == nil && typ == "reasoning" && !wire.SafeIDChars.MatchString(id) {
			continue
		}
		switch {
		case len(id) > codex.ItemIDCap && codex.IDOptional[typ]:
			delete(it, "id")
		case len(id) > codex.ItemIDCap:
			it["id"], _ = json.Marshal(codex.BoundItemID(id, typ))
		default:
			it["id"], _ = json.Marshal(unsafeToolID.ReplaceAllString(id, "_"))
		}
		b, err := fastjson.MarshalPlain(it)
		if err != nil {
			return body
		}
		kept = append(kept, b)
	}
	if !changed {
		return body
	}
	q["input"], _ = fastjson.MarshalPlain(kept)
	nb, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return nb
}

// forVendor is a Responses request as Codex sends it to a provider not
// OpenAI's: without its messages' internal metadata, a call's
// encrypted_function_args, stream_options' reasoning_summary_delivery,
// configuration_update items (the last one's effort at the top instead),
// unknown historical items Codex writes as other,
// output.encrypted_content in its include,
// and the sealed output (encrypted_content) on a message or call that an
// OpenAI model wrote earlier in the conversation; and, for a summary ask
// of magpie's own (compaction, codexCompact), with its developer messages
// as the system ones they are (codex.DeveloperItemsAsSystem) — Codex's own turns
// keep the role, which a relay may be checking them by (#350, #1758).
// A relay that checks it is Codex's turned the lot away ("invalid codex
// request", #292), and Copilot the include (echo_ts). OpenAI's API and the
// ChatGPT backend get it as it came; so does anything else, byte for byte,
// when none of them is in it.
func forVendor(p provider.Provider, body []byte, compaction bool) []byte {
	if p.Account != nil && p.Account.Agent == "codex" || strings.HasSuffix(p.VendorHost(), "openai.com") {
		return body
	}
	if compaction {
		body = codex.DeveloperItemsAsSystem(body)
	}
	if !slices.ContainsFunc(codex.OpenaiOnly, func(k []byte) bool { return fastjson.BodyHasBytes(body, k) }) || !codex.ForVendorChanges(body) {
		return body
	}
	q, err := fastjson.RawObject(body)
	if err != nil {
		return body
	}
	changed := false
	// Codex's stream_options holds reasoning_summary_delivery alone; another
	// client's other options stay
	if so, err := fastjson.RawObject(q["stream_options"]); err == nil {
		if _, ok := so["reasoning_summary_delivery"]; ok {
			changed = true
			delete(so, "reasoning_summary_delivery")
			if q["stream_options"], _ = fastjson.MarshalPlain(so); len(so) == 0 {
				delete(q, "stream_options")
			}
		}
	}
	var include []string
	if fastjson.Decode(q["include"], &include) == nil && slices.Contains(include, codex.OutputReplay) {
		changed = true
		if include = slices.DeleteFunc(include, func(v string) bool { return v == codex.OutputReplay }); len(include) == 0 {
			delete(q, "include")
		} else {
			q["include"], _ = fastjson.MarshalPlain(include)
		}
	}
	if items, err := fastjson.RawArray(q["input"]); err == nil {
		updated := "" // the effort the agent changed to mid-thread
		out := items[:0]
		for _, raw := range items {
			it, err := fastjson.RawObject(raw)
			if err != nil {
				out = append(out, raw)
				continue
			}
			if string(it["type"]) == `"configuration_update"` {
				changed = true
				if e := updateEffort(raw); e != "" {
					updated = e
				}
				continue
			}
			if string(it["type"]) == `"other"` {
				changed = true
				continue
			}
			_, meta := it["internal_chat_message_metadata_passthrough"]
			_, sealed := it["encrypted_function_args"]
			_, replay := it["encrypted_content"]
			replay = replay && !codex.KeepsSeal[string(it["type"])]
			if meta || sealed || replay {
				changed = true
				delete(it, "internal_chat_message_metadata_passthrough")
				delete(it, "encrypted_function_args")
				if replay {
					delete(it, "encrypted_content")
				}
				raw, _ = fastjson.MarshalPlain(it)
			}
			out = append(out, raw)
		}
		if changed {
			q["input"], _ = fastjson.MarshalPlain(out)
		}
		// the items go, the change they made stays: at the top, which is
		// all this vendor reads
		if reasoning, err := fastjson.RawObject(q["reasoning"]); updated != "" && err == nil && reasoning != nil {
			reasoning["effort"], _ = json.Marshal(updated)
			q["reasoning"], _ = fastjson.MarshalPlain(reasoning)
		}
	}
	if !changed {
		return body
	}
	nb, err := fastjson.MarshalPlain(q)
	if err != nil {
		return body
	}
	return nb
}

// keepsAccessPrograms says a Responses request to p goes with its top-level
// access_programs, the Cyber program a request asks the model under
// (OpenAI's Daybreak, magpie-releases#18): to the ChatGPT backend, to
// OpenAI's API, to another magpie (whose own upstream decides), and to a
// relay that takes Codex's requests as Codex sent them (CodexAsSent). Codex
// itself sends the field to nobody else: only with a ChatGPT sign-in, or an
// API key on its provider named "openai" (codex-rs cyber_access_program.rs,
// for_auth and for_provider), which is how it comes to magpie. OpenCode Go
// answers it, for DeepSeek and GLM, with a 503 "Endpoint is unavailable"
// that says nothing of the field (#3172), and no other vendor has a program
// to read in it.
func keepsAccessPrograms(p provider.Provider, in http.Header) bool {
	return p.Account != nil && p.Account.Agent == "codex" ||
		strings.HasSuffix(p.VendorHost(), "openai.com") ||
		p.IsRemoteMagpie() ||
		p.CodexAsSent && p.Account == nil && fromCodex(in)
}

// codexCompact compacts a conversation held by a magpie model: the model
// summarises it, and the summary goes back to Codex as the compaction item
// the backend would have made, marked as magpie's so magpie reads it back
// in later requests.
//
// A provider that answers the summary 404 — a relay that serves the
// conversation turn by turn but not the summary of it, "Upstream request
// failed" (#866) — or 405 or 501 (codex.LacksEndpoint), or 400 for an item of it it doesn't have (#1008),
// or a kind of item it doesn't take (codex.InputKindRefused: Command Code's
// "unsupported_input_item", #5181, #5259) is
// asked once more with the conversation as plain text, none of its items'
// ids or sealed reasoning in it; when that fails too the summary is
// magpie's own, the conversation's user messages and last reply,
// so the compaction still completes and Codex goes on. So is one the
// ChatGPT backend answers 502 "response protection is unavailable" (vs on
// Discord): the same long history failed so on every account and model,
// and as plain text was summarised — and one it breaks off with that
// refusal after the reply began, HTTP 200 and an error event (#1270). Any
// other failure (401, 429, 500) goes back to Codex with its status, said
// as the compaction's, with who answered it (codex.CompactFailed).
//
// The summary is asked for whole (codex.AskWhole): a reply that breaks off, or
// ends incomplete, is a failure the next account or member answers, as
// one that fails before it begins, and is never taken for the summary.
// When none is left and the last one's stream broke off, the summary is
// magpie's own (#3526): Codex, told a 502, asked the same huge summary
// over until the guard held it, and the conversation could neither compact
// nor go on. One that ended incomplete is still told so. One conversation's
// compaction that keeps failing stops being asked for a while
// (codex.CompactFails, #2274).
func (s *Server) codexCompact(w http.ResponseWriter, r *http.Request, body []byte) {
	key, model := codex.CompactKey(body), modelOf(body)
	// Codex's compaction on the model a thread is leaving: one that fails
	// is compacted locally, as Codex would have the turn's own model do
	// it (codex.PreviousModelCompaction), never the turn's failure. On CodexPath
	// too (canlee886 on X): Codex's own "OpenAI" provider asks the turn's
	// model again only on some paths, and when that fails too it shows
	// the old model's refusal. A ChatGPT account held at the cap the user
	// set in magpie failed every turn of a thread switched to Grok, then
	// to Azure, with "You've hit your usage limit", as the old model
	// stays Codex's previous one until a compaction gets through
	prev := codex.PreviousModelCompaction(r, body)
	if msg, held := s.compactFails.Held(key, model); held && !prev {
		log.Printf("codex compaction: %s", msg)
		writeError(w, provider.Responses, http.StatusBadRequest, msg)
		return
	}
	if turn, ok := codex.LocalCompactionTurn(r.Header.Get(codex.TurnMetadataHeader)); ok {
		r = r.Clone(r.Context())
		r.Header.Set(codex.TurnMetadataHeader, turn)
	}
	// the summary has codex.CompactWithin, Codex hearing nothing meanwhile: past
	// it, the summary is magpie's own, which Codex still takes (#5275)
	client := r.Context()
	budget, stop := context.WithCancelCause(client)
	timer := time.AfterFunc(codex.CompactWithin, func() { stop(sideTimedOut{"compaction summary", codex.CompactWithin}) })
	defer func() {
		timer.Stop()
		stop(context.Canceled)
	}()
	late := func() bool { _, ok := sideTimeout(budget); return ok }
	lateSummary := func() string {
		why := fmt.Sprintf("no summary came in %s, and Codex stops waiting at 5 minutes", codex.CompactWithin)
		log.Printf("codex compaction: %s: %s; compacting locally", model, why)
		return localSummary(body, why)
	}
	r = r.WithContext(budget)
	r = codex.AskWhole(r)
	r = codex.AskCompaction(r)
	ask := func(r *http.Request, b []byte) (*codex.Recorder, codex.CompactResult, error) {
		rec := codex.NewRecorder()
		s.serve(rec, r, provider.Responses, b)
		if rec.Status >= 400 {
			return rec, codex.CompactResult{}, nil
		}
		res, err := codex.CompactReply(rec.Body.Bytes())
		if t := bytes.TrimSpace(rec.Body.Bytes()); err == nil && res.Status == "" && (len(t) == 0 || t[0] != '{') {
			// a stream with no response.completed stopped before its end:
			// what it had said is no summary (#2274)
			err = errEndedShort
		}
		return rec, res, err
	}
	rec, res, err := ask(r, body)
	// A relay of the ChatGPT backend takes developer alone: the summary
	// ask went to it with the developer messages as system ones
	// (forVendor, #2955), and it refused every one, 400 "System messages
	// are not allowed", three of the failures holding the conversation
	// (codex.CompactFails, #5067) — while the turns around it, developer as
	// they came, are taken. Asked again with the roles as the client
	// sent them, the swap off, the summary is taken the way the turns
	// are; when that is refused too, the ask goes on as text, as for the
	// shapes below. An older sub2api says only "Upstream request failed"
	// for the same refusal, and one may say it in an error event after a
	// 200 (roleRefused); a summary with no developer message to give back
	// is not asked again the same
	if roleRefused(rec, err) && !late() && !bytes.Equal(codex.DeveloperItemsAsSystem(body), body) {
		who, msg := compactFailure(body, rec)
		if err != nil {
			msg = "broken off: " + err.Error()
		}
		log.Printf("codex compaction: %s answered %d (%s); asking again with the roles as the client sent them", who, rec.Status, msg)
		rec, res, err = ask(codex.AskAsSent(r), body)
	}
	local := ""
	if late() {
		local = lateSummary()
		rec, res, err = codex.NewRecorder(), codex.CompactResult{}, nil
	} else if first := rec.Status; codex.LacksEndpoint(first) || codex.ItemNotFound(rec) || codex.InputKindRefused(rec, err) || roleRefused(rec, err) || protectionRefused(first, rec.Body.Bytes()) ||
		summaryTooLarge(rec) || err != nil && protectionWords.MatchString(err.Error()) {
		who, msg := compactFailure(body, rec)
		if err != nil {
			msg = "broken off: " + err.Error()
		}
		log.Printf("codex compaction: %s answered %d (%s); asking again with the conversation as text", who, first, msg)
		rec, res, err = ask(r, codex.PlainCompact(body))
		if late() {
			local = lateSummary()
			rec, res, err = codex.NewRecorder(), codex.CompactResult{}, nil
		} else if rec.Status >= 400 || err != nil {
			again := ""
			if err != nil {
				again = "broken off: " + err.Error()
			} else {
				_, again = compactFailure(body, rec)
			}
			log.Printf("codex compaction: %s answered %d again (%s); compacting locally", who, rec.Status, again)
			local = localSummary(body, fmt.Sprintf("%s answered %d to the summary request: %s", who, first, msg))
			rec, res, err = codex.NewRecorder(), codex.CompactResult{}, nil
		}
	}
	if prev && local == "" && (rec.Status >= 400 || err != nil) {
		// the thread's old model can't summarise it — Codex's sign-in used
		// up, the model gone — and the turn is on another: compacted
		// locally, the thread goes on on the model it was switched to,
		// where the refusal failed every turn of it (hiwise_aigc on X)
		who, msg := compactFailure(body, rec)
		if err != nil {
			msg = "broken off: " + err.Error()
		}
		log.Printf("codex compaction: %s answered %d (%s) on the model the thread is leaving; compacting locally", who, rec.Status, msg)
		local = localSummary(body, fmt.Sprintf("%s answered %d to the summary request: %s", who, rec.Status, msg))
		rec, res, err = codex.NewRecorder(), codex.CompactResult{}, nil
	}
	if local == "" && (err != nil && strings.HasSuffix(err.Error(), errEndedShort.Error()) || summaryEndedShort(rec)) {
		// nobody left, and the last one's stream broke off before its end
		// (#2274): the words before the cut are no summary, and Codex,
		// told a 502, asked the same huge summary over, three times, until
		// the guard held it and the conversation could neither compact nor
		// go on (#3526). A translated reply that stopped short comes as a
		// 502 saying so (summaryEndedShort), the same cut. The summary is
		// magpie's own, as when no model can be asked at all; the summary
		// as text isn't tried, the cut was in what the model wrote, not in
		// what it was asked
		who, _ := compactFailure(body, rec)
		why := provider.APIError(rec.Body.Bytes(), "")
		if err != nil {
			why = err.Error()
		}
		log.Printf("codex compaction: %s: %s; compacting locally", who, why)
		local = localSummary(body, why)
		rec, res, err = codex.NewRecorder(), codex.CompactResult{}, nil
	}
	if rec.Status >= 400 {
		// said as the compaction's failure, with who answered it: a bare
		// "Fake: 502 Bad Gateway" read as Codex's own, and a body with
		// nothing in it as "Unknown error" (outrageous_piglet on Discord);
		// the vendor's code, param and Retry-After go with it
		who, msg := compactFailure(body, rec)
		s.compactFails.Failed(key, rec.Status, msg)
		for k, vs := range rec.Header() {
			if k != "Content-Length" && k != "Content-Type" {
				w.Header()[k] = vs
			}
		}
		writeVendorError(w, provider.Responses, rec.Status, codex.CompactFailed(who, rec.Status, msg), rec.Body.Bytes())
		return
	}
	if err == nil && local == "" && res.Status == "incomplete" {
		// cut short — its output limit — it's no summary (#2274)
		why := "unknown"
		var d struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal(res.IncompleteDetails, &d) == nil && d.Reason != "" {
			why = d.Reason
		}
		err = fmt.Errorf("%s (%s)", incompleteReply, why)
	}
	if err != nil && prev {
		who, _ := compactFailure(body, rec)
		log.Printf("codex compaction: %s: %v on the model the thread is leaving; compacting locally", who, err)
		local, err = localSummary(body, who+": "+err.Error()), nil
	}
	if err != nil {
		who, _ := compactFailure(body, rec)
		msg := "compaction: " + who + ": " + err.Error() + ", so there is no summary"
		s.compactFails.Failed(key, http.StatusBadGateway, err.Error())
		writeError(w, provider.Responses, 502, msg)
		return
	}
	if local == "" && strings.TrimSpace(res.Summary()) == "" && codex.CalledTool(res.Output) {
		// a model deep in a conversation of tool calls goes on calling
		// them, offered none or not: DeepSeek through a group answered the
		// summary request with reasoning and an exec_command call, 3 times
		// in a row (Lucy on Discord, auto-deepseek-v4-1-flash). Whatever
		// let it — an upstream that reads calls out of its text with no
		// tools offered, a history tool declared as a stub that it calls
		// anyway — the history's calls are what it follows. Asked again
		// with the conversation as text, there's no exchange of calls to
		// go on with; when it still writes no summary, magpie compacts
		// without a model, so Codex goes on rather than failing over and
		// over
		who, _ := compactFailure(body, rec)
		called := codex.AnsweredWith(res.Output)
		log.Printf("codex compaction: %s wrote no summary%s; asking again with the conversation as text", who, called)
		prec, pres, perr := ask(r, codex.PlainCompact(body))
		switch {
		case late():
			local = lateSummary()
		case perr == nil && prec.Status < 400 && pres.Status != "incomplete" && strings.TrimSpace(pres.Summary()) != "":
			rec, res = prec, pres
		default:
			again := "no summary" + codex.AnsweredWith(pres.Output)
			if perr != nil {
				again = perr.Error()
			} else if prec.Status >= 400 {
				_, msg := compactFailure(body, prec)
				again = fmt.Sprintf("%d: %s", prec.Status, msg)
			}
			log.Printf("codex compaction: %s asked again as text: %s; compacting locally", who, again)
			local = localSummary(body, who+" wrote no summary"+called+", asked again as text: "+again)
		}
	}
	var sum strings.Builder
	if local != "" {
		sum.WriteString(local)
	} else {
		sum.WriteString(res.Summary())
	}
	if strings.TrimSpace(sum.String()) == "" && prev {
		sum.WriteString(localSummary(body, "the model wrote no summary"+codex.AnsweredWith(res.Output)))
	}
	if strings.TrimSpace(sum.String()) == "" {
		why := "the model wrote no summary" + codex.AnsweredWith(res.Output)
		s.compactFails.Failed(key, http.StatusBadGateway, why)
		writeError(w, provider.Responses, 502, "compaction: "+why)
		return
	}
	if client.Err() != nil {
		// Codex left before it was answered: what was made never reaches
		// it, so the conversation is no shorter and is no success; Codex
		// asks the same huge summary again (#5275)
		why := "Codex left before the summary reached it"
		if local != "" {
			why += " (magpie's own)"
		}
		log.Printf("codex compaction: %s: %s", model, why)
		s.compactFails.Failed(key, 499, why)
		return
	}
	s.compactFails.Done(key)
	id := res.ID
	if id == "" {
		id = fmt.Sprintf("resp_magpie_%d", time.Now().UnixNano())
	}
	item := map[string]any{"type": "compaction", "id": "cmp_" + strings.TrimPrefix(id, "resp_"),
		"encrypted_content": codexsummary.Encrypted(sum.String())}
	done := map[string]any{"id": id, "object": "response", "status": "completed", "output": []any{item}}
	if len(res.Usage) > 0 {
		done["usage"] = res.Usage
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	w.WriteHeader(200)
	for _, ev := range []map[string]any{
		{"type": "response.created", "response": map[string]any{"id": id, "object": "response", "status": "in_progress", "output": []any{}}},
		{"type": "response.output_item.added", "output_index": 0, "item": item},
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": done},
	} {
		b, _ := json.Marshal(ev)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev["type"], b)
	}
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// summaryEndedShort is a summary ask answered 502 because the reply
// stopped before its end: a translated one serve held whole and found
// cut (errEndedShort, #3526, Edward4226's third shape). The words end
// the vendor's line of the error, before what upstreamTold names it by.
func summaryEndedShort(rec *codex.Recorder) bool {
	if rec.Status != http.StatusBadGateway {
		return false
	}
	line, _, _ := strings.Cut(provider.APIError(rec.Body.Bytes(), ""), magpieSays)
	line = strings.TrimSuffix(line, " (HTTP 502)")
	return strings.HasSuffix(line, errEndedShort.Error())
}

// upstreamFailed is a relay's own word that the provider behind it turned
// the request away, without saying why: "flyapi: Upstream request failed"
// came as a 404 (#866), "apex: Upstream request failed" as a 400
// invalid_request_error (#1511), Open Design's "[code=upstream_error]
// Provider returned error" as a 400 (vendorUnsaidWords). Codex asking the
// same relay itself compacts, so the summary request is asked again as
// text, and compacted without a model when that fails too.
func upstreamFailed(rec *codex.Recorder) bool {
	return rec.Status >= 400 && rec.Status < 500 && rec.Status != http.StatusUnauthorized &&
		rec.Status != http.StatusForbidden && rec.Status != http.StatusTooManyRequests &&
		(codex.UpstreamFailedWords.Match(rec.Body.Bytes()) || vendorUnsaidWords.Match(rec.Body.Bytes()))
}

// roleRefused is a summary ask a relay turned away in words that may be
// the role the swap gave it: a relay of the ChatGPT backend takes
// developer alone, and the summary went to it with the developer messages
// as system ones (forVendor, #2955), refused "System messages are not
// allowed" (#5067) as a current sub2api passes it on, or "Upstream request
// failed" as an older one words every refusal (upstreamFailed) — as a 4xx,
// or as an error event in the summary's 200 stream, which had counted
// toward the guard without either retry. The summary is asked again the
// way the turns go (codex.AskAsSent), and as text when that is refused too.
func roleRefused(rec *codex.Recorder, err error) bool {
	if rec.Status >= 400 {
		return upstreamFailed(rec) || rec.Status == http.StatusBadRequest && codex.SystemRefusedWords.Match(rec.Body.Bytes())
	}
	return err != nil && (codex.SystemRefusedWords.MatchString(err.Error()) || codex.UpstreamFailedWords.MatchString(err.Error()) || vendorUnsaidWords.MatchString(err.Error()))
}

// summaryTooLarge is a summary request refused for its size: past the
// vendor's byte cap (413; DeepSeek's "Failed to buffer the request body:
// length limit exceeded", celestial_eagle_99230 on Discord) or past the
// model's window. Codex's remote compaction asks nothing smaller after
// either (it trims only by its token estimate against the catalog's
// window, and a 1M window holds more bytes than the cap takes), so told
// of it, Codex could neither compact nor go on. The summary is asked
// again as text, its images left out and long outputs cut
// (codex.PlainCompact), and compacted without a model when that is refused
// too.
func summaryTooLarge(rec *codex.Recorder) bool {
	return rec.Status == http.StatusRequestEntityTooLarge || overflowed(rec.Status, rec.Body.Bytes())
}

// compactFailure names who answered a summary request with a failure — the
// provider, the model and the provider's base URL — and what it said.
func compactFailure(body []byte, rec *codex.Recorder) (who, msg string) {
	model := modelOf(body)
	who = cmp.Or(rec.Header().Get(providerHeader), strings.SplitN(model, "/", 2)[0]) +
		" (" + cmp.Or(rec.Header().Get(modelHeader), model)
	if p, _, ok := provider.Resolve(model); ok {
		if u := cmp.Or(p.Base(provider.Responses), p.Base(provider.Chat), p.Base(provider.Anthropic)); u != "" {
			who += ", " + u
		}
	}
	return who + ")", provider.APIError(rec.Body.Bytes(), http.StatusText(rec.Status))
}

// localSummary is a summary made without a model: what the user asked (the
// summaries before this one with it), the latest of it kept, and the last
// reply.
func localSummary(body []byte, why string) string {
	_, items := codex.CompactItems(body)
	var asked []string
	last := ""
	for _, it := range items {
		role, text := codex.ItemText(it)
		if role == "user" {
			text = itemUserWords(it, text)
		}
		text = strings.TrimSpace(text)
		switch {
		case text == "" || text == codex.CompactPrompt:
		case role == "user":
			asked = append(asked, text)
		case role == "assistant":
			last = text
		}
	}
	from, n := len(asked), 0
	for from > 0 && n+len(asked[from-1]) <= codex.LocalSummaryMax {
		from--
		n += len(asked[from])
	}
	var b strings.Builder
	b.WriteString("magpie compacted this conversation without a model (" + why + "), so this is no summary: it is what the user asked")
	if from > 0 {
		fmt.Fprintf(&b, " (the latest %d of %d messages)", len(asked)-from, len(asked))
	}
	b.WriteString(" and the last reply. Look at the workspace for where the work stands before going on.\n\n## The user's messages\n")
	for _, a := range asked[from:] {
		b.WriteString("\n" + a + "\n")
	}
	if last != "" {
		b.WriteString("\n## The last reply\n\n" + last + "\n")
	}
	return b.String()
}

// itemUserWords is what the user said in a user message, part by part
// (userWords): the context Codex puts in as the user (AGENTS.md, the
// environment, a turn aborted) is left out, as Codex's own local
// compaction leaves it out (collect_user_messages) and puts it back after
// the compaction; a summary holding it carries it twice, and a large
// AGENTS.md takes the room of what the user asked (plugins#1414). A
// summary before this one is kept. A subagent's task, an agent_message,
// is kept as it is.
func itemUserWords(it map[string]any, text string) string {
	if s, _ := it["type"].(string); s != "message" && s != "" {
		return text
	}
	ps, ok := it["content"].([]any)
	if !ok {
		return userWords(text)
	}
	var said []string
	for _, p := range ps {
		m, _ := p.(map[string]any)
		if t, _ := m["text"].(string); t != "" {
			if w := userWords(t); w != "" {
				said = append(said, w)
			}
		}
	}
	return strings.Join(said, "\n")
}
