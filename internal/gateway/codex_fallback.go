package gateway

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
	providercodex "github.com/yetone/magpie/internal/provider/codex"
)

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
