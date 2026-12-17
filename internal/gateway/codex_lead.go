package gateway

import (
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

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
func (s *Server) leadProvider(scope, parent string) string {
	parent = strings.TrimSpace(parent)
	if parent == "" {
		return ""
	}
	s.sticks.Lock()
	defer s.sticks.Unlock()
	st, had := s.stickOf(scope + "|" + parent) // reads what's kept on disk too
	if !had {
		for k, v := range s.sticks.m {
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

// loggedAnswers are the answers kept of these conversations (a lead's
// thread, a request's own) in the last codex.SealerKeep, the latest first:
// who could have sealed a message in them when affinity has let it go — a
// day and more since, a restart past the conversations affinity.json
// keeps, or the lead's last reply breaking off (unanswered), after which
// nothing could answer the lead again to be remembered (#1367). They are
// kept apart from the usage the pages count (usage.AnsweredIn), so clearing
// that never sends a conversation to an account that can't read it. A call
// refused or failed answered nothing (left out as it is kept), a title
// isn't the conversation's own turn, and Codex's own sign-in (the ChatGPT
// backend, relayed as it came) is no provider here: a lead it answered is
// told of as one sealed by the ChatGPT backend. That relay is an answer
// whose provider is openai (one written before it named the account, or a
// call sent with an API key) or codex with the API host alone. An answer
// an account gave names that account in Host ("host as email",
// provider.Where) and still counts.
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
	for _, r := range usage.AnsweredIn(time.Now().Add(-codex.SealerKeep), convs) {
		// the provider that answered, not one a deleted provider's
		// calls were merged into on the Usage page (Renames.Own)
		r.Provider = renamed.Own(r.Provider, r.At)
		if r.Provider == "" || r.Provider == "magpie" || isTitleKind(r.Kind) {
			continue
		}
		// ponytail: host " as " is provider.Where. A relay that starts
		// writing Host that way would be counted as a lead's answerer.
		ownRelay := r.Provider == "openai" || (r.Provider == "codex" && !strings.Contains(r.Host, " as "))
		if ownRelay && strings.HasPrefix(r.Endpoint, codex.Path) {
			continue // Codex's own sign-in
		}
		a := codex.LoggedAnswer{Provider: r.Provider, At: r.At}
		switch {
		case r.Account != "":
			a.Who = r.Provider + "@" + strings.ToLower(r.Account)
		case r.KeyID != "":
			a.Who = r.Provider + "#" + r.KeyID
		}
		all = append(all, a)
	}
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
func (s *Server) leadFirst(scope, parent string, cands []candidate, pl planned) ([]candidate, planned, string) {
	parent = strings.TrimSpace(parent)
	if parent == "" {
		return cands, pl, ""
	}
	s.sticks.Lock()
	st, had := s.stickOf(scope + "|" + parent)
	if !had {
		// a group with rules keeps the lead's conversation under its
		// first words too
		for k, v := range s.sticks.m {
			if strings.HasPrefix(k, scope+"|") && strings.HasSuffix(k, "|"+parent) {
				st, had = v, true
				break
			}
		}
	}
	s.sticks.Unlock()
	if !had || time.Since(st.at) > stickKeep {
		// affinity let the lead go: the answers kept still have which key
		// or account answered it (#1367)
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
