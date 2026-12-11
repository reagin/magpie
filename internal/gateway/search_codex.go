package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/provider"
)

// A ChatGPT account searches the web for a model that can't by the ChatGPT
// backend's own search, the one Codex's web.run tool runs (AlphaSearchPath),
// not by a model of the account asked to search: the search is answered by
// itself, with no model turn, as Codex asks it (codex-rs ext/web-search,
// tool.rs: a SearchRequest, the response's output given to the model as the
// tool's result). On a real Plus account (2026-11-03) 151 such searches
// left the 5-hour window where it was, each answered in about 2s, while 51
// searches by gpt-6-luna through /responses (about 9k tokens in each) took
// 1% of it, each in 7-15s (lucy_85908 on Discord). The account's model
// searches only when the backend's search fails, or when Settings names a
// model of it.

// codexSearchBy searches with a ChatGPT account: by the backend's search,
// then, when it fails, by the account's small model.
func (s *Server) codexSearchBy(ctx context.Context, p provider.Provider, query string) (string, []ir.Hit, error) {
	said, hits, err := s.askOwnSearch(ctx, p, provider.CodexBase, query, s.codexSearch)
	if err == nil || ctx.Err() != nil {
		return said, hits, err
	}
	m := searcherModel(p)
	if m == "" {
		return "", nil, err
	}
	log.Printf("web search on ChatGPT (%s) failed, searching with %s: %v", p.Name, m, err)
	said, hits, next := s.searchWith(ctx, p, m, query, searchEffort(p, m))
	if next != nil {
		return "", nil, errors.Join(err, next)
	}
	return said, hits, nil
}

// codexSearch asks the ChatGPT backend's search, as Codex's web.run does.
func (s *Server) codexSearch(ctx context.Context, p provider.Provider, query string) (string, []ir.Hit, error) {
	ctx, cancel := context.WithTimeout(s.metered(p.Via(ctx), p, ""), searchTimeout/2)
	defer cancel()
	q, err := maskedQuery(ctx, websearch.Unscoped(ctx, query), &p)
	if err != nil {
		return "", nil, err
	}
	// the model a search names is the turn's in Codex; the backend answers
	// the same whichever it is, so the account's own small model
	model := searcherModel(p)
	if model == "" {
		model = "gpt-5"
	}
	sc := websearch.ScopeOf(ctx)
	query1 := map[string]any{"q": q}
	settingsBody := map[string]any{
		"allowed_callers":     []string{"direct"},
		"external_web_access": websearch.Access(ctx),
	}
	kind := "search_query"
	if sc != nil {
		if sc.RecencyDays > 0 {
			query1["recency"] = sc.RecencyDays
		}
		if len(sc.Allowed) > 0 {
			query1["domains"] = sc.Allowed
		}
		filters := map[string]any{}
		if len(sc.Allowed) > 0 {
			filters["allowed_domains"] = sc.Allowed
		}
		if len(sc.Blocked) > 0 {
			filters["blocked_domains"] = sc.Blocked
		}
		if len(filters) > 0 {
			settingsBody["filters"] = filters
		}
		if sc.Size != "" {
			settingsBody["search_context_size"] = sc.Size
		}
		if sc.Images {
			kind = "image_query"
			settingsBody["image_settings"] = map[string]any{"max_results": searchCount(ctx), "caption": true}
		}
	}
	body, _ := json.Marshal(map[string]any{
		"id":                newUUID(),
		"model":             model,
		"commands":          map[string]any{kind: []map[string]any{query1}},
		"settings":          settingsBody,
		"max_output_tokens": websearch.CodexBudget,
	})
	who := p.Name + ": "
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, provider.CodexBase+codex.AlphaSearchPath, bytes.NewReader(body))
	if err != nil {
		return "", nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	// a nil body: the search is answered in JSON, not streamed
	if err := p.Sign(ctx, r, provider.Responses, nil); err != nil {
		return "", nil, errors.New(who + err.Error())
	}
	if why, revoked := provider.RevokedSignIn(p.Account, r); revoked {
		return "", nil, errors.New(who + why)
	}
	res, err := s.client.Do(r)
	res = tapSearch(ctx, r, body, res)
	if err != nil {
		if ctx.Err() != nil {
			return "", nil, fmt.Errorf("%sno answer in time", who)
		}
		return "", nil, fmt.Errorf("%s%w", who, err)
	}
	defer res.Body.Close()
	noteSignIn(ctx, p.Account, r, res)
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode >= 300 {
		err := errors.New(who + provider.APIError(b, res.Status))
		if res.StatusCode == http.StatusTooManyRequests {
			err = cantServe{err}
		}
		return "", nil, err
	}
	var out websearch.CodexReply
	if err := json.Unmarshal(b, &out); err != nil || out.Output == nil {
		return "", nil, fmt.Errorf("%sunexpected reply: %s", who, provider.APIError(b, res.Status))
	}
	pages := websearch.CodexPages(*out.Output, out, searchCount(ctx))
	if len(pages) == 0 {
		return "", nil, fmt.Errorf("%s%w", who, errFoundNothing)
	}
	said, hits := websearch.PagesSaid(pages)
	return said, hits, nil
}
