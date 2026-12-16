package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/probelog"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// a fetched list: every endpoint's models merged, the base kept for
// routing, what each endpoint listed of its own (sides), and which of them
// answered at all, so that one which can't be asked keeps its own models
// next time (#904).
type fetched struct {
	models   []catalog.Model
	base     string
	sides    map[string][]catalog.Model
	answered map[string]bool
}

// fetchOne asks every endpoint the provider speaks with p's key, and merges
// the lists (#904): a vendor serves its models on several protocols, and
// each protocol's base lists its own (Kimi's Claude models at its Anthropic
// base, its GPT models at its Chat base). Keeping only the first list that
// answered left every other endpoint's models out of the catalog, and so out
// of the agents' model lists and of a model's own protocol setting.
func (p Provider) fetchOne(ctx context.Context) (fetched, error) {
	ctx = p.ownRequests(ctx, probelog.KindList) // a detection's list too
	if p.SignsWithAccessKey() {
		// Mantle's list, signed as its requests are (#7687)
		ctx = catalog.WithListSigner(ctx, func(r *http.Request) error { return p.signAWS(r, nil) })
	}
	if u := strings.TrimSpace(p.ModelsURL); u != "" {
		// asked where the user said, and nowhere else: the base URLs
		// list nothing, or the wrong thing
		anthropic := p.Chat == "" && p.Responses == ""
		if anthropic {
			ctx = p.listAuth(ctx)
		}
		ms, err := catalog.FetchURL(ctx, u, p.Key, anthropic, p.listHeadersAt(u))
		if err != nil {
			return fetched{}, err
		}
		return fetched{catalog.WithDrawers(p.planModels(ms), catalog.PublicDrawers(ctx, u)), u, nil, nil}, nil
	}
	if p.IsAzure() && (p.Chat != "" || p.Responses != "") {
		// its deployments, asked with the key in api-key
		ms, base, err := p.azureModels(ctx)
		if err != nil {
			return fetched{}, err
		}
		return fetched{ms, base, nil, nil}, nil
	}
	var errs []string
	var refused *catalog.ListError // the first list the vendor answered with an error status
	var out []catalog.Model
	byID := map[string]int{}
	add := func(m catalog.Model) {
		i, ok := byID[m.ID]
		if !ok {
			byID[m.ID], i = len(out), len(out)
			out = append(out, m)
			return
		}
		// a model of both protocols' lists is one model: its image
		// capability is merged as the keys' lists are merged
		out[i].ImageInput = sharedImageInput(out[i].ImageInput, m.ImageInput)
		out[i].Images = out[i].Images && m.Images
	}
	var base string
	var sides []side  // the bases that answered, in the order asked
	var dead []string // the bases that could not be asked this time
	// the bases this fetch reached, whether or not their list was one
	// another base of the same provider had already listed (#1006):
	// the dedup is by the URL a list answered at and how it was asked,
	// which is catalog.FetchAtListed's, and a base string is not a list
	asked := map[string]bool{}
	answered := map[string]bool{} // of the bases that answered, not those kept from
	got := map[string]bool{}      // of the list URLs merged in, by the URL each answered at
	// the lists already fetched for this key, by the URL each answered at:
	// two of the provider's bases that are one list are one request (#1006)
	listed := catalog.NewListed()
	codexAt := "" // the list URL the Responses base answered at
	for _, proto := range p.Speaks() {
		protoBase := p.Base(proto)
		if proto == Gemini {
			if p.Gemini == "" {
				continue // Factory's, whose list is its sign-in's
			}
			if p.AIStudioPair() {
				// AI Studio's OpenAI-compatible list is its Gemini API's
				// list, asked once
				continue
			}
			if p.IsOpenCode() {
				// OpenCode's Gemini models are in the list its other
				// APIs share, asked at its chat URL; it has no Gemini
				// list of its own
				continue
			}
			// listed as the Gemini API lists them, the key in its header,
			// and merged like any other protocol's list (#1346)
			asked[protoBase] = true
			ms, _, err := catalog.FetchGeminiAs(ctx, protoBase, p.Key, p.listHeadersAt(protoBase), p.geminiListAuth(protoBase))
			if err != nil {
				if !slices.Contains(errs, err.Error()) {
					errs = append(errs, err.Error())
				}
				// a base that could not be asked keeps the models it listed
				// last time, as any other protocol's does (#904)
				dead = append(dead, protoBase)
				continue
			}
			if base == "" {
				// the base it answered at, as it will be asked next time
				base = protoBase
			}
			// what it listed is a side like any other protocol's, so that a
			// fetch finding this base down keeps its own models instead of
			// reading a picked Gemini model as gone (#904, yetone's review
			// of #1006)
			sides = append(sides, side{protoBase, ms})
			answered[protoBase] = true
			for _, m := range ms {
				add(m)
			}
			continue
		}
		lctx := ctx
		if proto == Anthropic {
			lctx = p.listAuth(ctx) // a vendor that takes one key header alone
		}
		// OpenRouter's Anthropic base is not asked for the list, when the
		// provider asks at another base: with the Anthropic version header
		// OpenRouter's /models answers with its own catalog again, twenty
		// newest first, every id namespaced under `anthropic/` — ids
		// OpenRouter does not serve, so merged they are entries of the
		// model picker that name no model, and a cluttered list to choose
		// from (2026-10-06, #904). What the rule reads is the base being
		// asked, not the provider's other bases: a Chat base of
		// OpenRouter's says nothing of an Anthropic base that belongs to
		// another vendor, whose models are merged as they are. One of
		// OpenRouter's asked because it is the only base there is is asked
		// after all, and refused with what it answers
		// (openRouterNamespacedErr).
		if proto == Anthropic && p.skipOpenRouterAnthropic(protoBase) {
			continue
		}
		asked[protoBase] = true
		ms, u, err := catalog.FetchAtListed(lctx, protoBase, p.Key, proto == Anthropic, p.listHeadersAt(protoBase), listed)
		if err == nil && proto == Anthropic && HostOf(protoBase) == openRouterHost {
			// the pages of the list are followed to its end, and what
			// comes back is still not a list of models to serve
			err = openRouterNamespacedErr(protoBase)
		}
		if err != nil {
			if errors.Is(err, catalog.ErrAsked) {
				// every list this base would ask was asked already, and
				// none of them answered: the base says nothing new, which
				// is not a refusal of it and is not reported as one
				continue
			}
			if !slices.Contains(errs, err.Error()) {
				errs = append(errs, err.Error())
			}
			if le := (*catalog.ListError)(nil); errors.As(err, &le) && refused == nil {
				refused = le
			}
			dead = append(dead, protoBase)
			continue
		}
		if proto == Responses {
			codexAt = u // asked again as Codex asks it (codexEntries)
		}
		if got[u] {
			// one list, already asked and merged under another base's
			// spelling of the same URL: not a second endpoint (#1006)
			continue
		}
		sideBase := protoBase
		if base == "" {
			// the first protocol that answered keeps the base: the drawer
			// list is fetched beside it, and it is saved with the models
			base = protoBase
			if proto != Anthropic {
				base = p.fixV1(ctx, base, u)
			}
			// the base as it will be asked next time, /v1 and all, so
			// this side is found again by the fetch after this one
			sideBase = base
		}
		sides = append(sides, side{sideBase, ms})
		answered[sideBase] = true
		got[u] = true
		for _, m := range ms {
			add(m)
		}
	}
	if base == "" {
		if len(errs) == 0 {
			return fetched{}, errorf("%s has no endpoint to ask", p.Name)
		}
		// the endpoints are kept as they were: a vendor with no list (or one
		// that wants what the key can't give) still serves the models typed in
		return fetched{}, catalog.ListsFailed{Msg: fmt.Sprintf("%s — type its model ids in by hand, or give the URL its list is at", strings.Join(errs, "; ")), Status: refused}
	}
	if len(dead) > 0 {
		kept, saved := p.keepDeadSides(dead, sides)
		for _, m := range kept {
			add(m)
		}
		sides = append(sides, saved...)
	}
	if codexAt != "" {
		out = p.codexEntries(ctx, codexAt, out)
	}
	// the image models its list leaves out (AIHubMix's gpt-image-2)
	// the parts are kept only where several bases were asked: a single one
	// that fails is the fetch that fails, and its list is kept as it is
	var parts map[string][]catalog.Model
	if len(asked) > 1 {
		parts = sidesOf(sides)
	}
	out = p.withOllamaWindows(ctx, base, out)
	// and the video models listed apart from /models (OpenRouter's /videos/models)
	return fetched{
		catalog.WithVideomakers(catalog.WithDrawers(p.planModels(out), catalog.PublicDrawers(ctx, base)), catalog.PublicVideomakers(ctx, base)),
		base,
		parts,
		answered,
	}, nil
}

// side is what one of a provider's base URLs listed.
type side struct {
	base   string
	models []catalog.Model
}

// openRouterHost is OpenRouter's, whose Anthropic base answers the
// Anthropic version header with a namespaced re-listing of the catalog.
const openRouterHost = "openrouter.ai"

// openRouterNamespacedErr says why the list OpenRouter's Anthropic base
// answers with is not one to serve. The header asks for Anthropic's own
// catalog, and OpenRouter answers with its catalog namespaced under
// `anthropic/` instead. Asked on 2026-10-06 that was a first page of the
// twenty newest and, under the cursor that page ended at, a second page
// with nothing after it; the two shared no id, and of all of them four
// were in the catalog the same host serves without the header. Those
// counts move with the catalog every day and are of no use to anyone: what
// does not move is the shape. Following the pages to the end of the list
// (catalog.Paged) lands deeper in the namespace rather than back at the
// catalog it was namespaced from, so a list read whole is no better a
// catalog than a page of it — the whole namespaced list, where the rule
// used to keep the twenty — and a provider whose only base is that one is
// left with the models it listed last time, as it is for any base it could
// not ask (#904).
//
// The message says what to do instead; the caller's own suffix adds the
// other way round, which is the same advice: a Chat base of OpenRouter's
// lists that very catalog under the ids OpenRouter serves.
func openRouterNamespacedErr(base string) error {
	return fmt.Errorf("%s: with the Anthropic version header this base answers with OpenRouter's own "+
		"catalog namespaced under `anthropic/`, which is not a list of models to serve; give this "+
		"provider OpenRouter's Chat base (https://openrouter.ai/api/v1), which lists those models "+
		"under the ids OpenRouter serves", base)
}

// skipOpenRouterAnthropic reports whether the Anthropic base at base is
// one of OpenRouter's, whose reply is its own catalog namespaced and of no
// use to the union, and the provider asks at a base of its own besides it
// (fetchOne). The host of the base being asked is the whole of the input:
// another vendor's Anthropic base is merged as it always was, and one of
// OpenRouter's under a provider that asks nowhere else is asked after all —
// there is then no other list to take, so it is asked rather than left
// unanswered, and refused with what it answers (openRouterNamespacedErr).
func (p Provider) skipOpenRouterAnthropic(base string) bool {
	if HostOf(base) != openRouterHost {
		return false
	}
	return strings.TrimSpace(p.Chat) != "" || strings.TrimSpace(p.Responses) != ""
}

// sidesOf is what each base listed, for the fetch to be saved with. A base
// that answered with nothing keeps its empty part: it is a base that listed
// nothing, which is what tells the next fetch not to look for its models
// among the ones another base dropped.
func sidesOf(sides []side) map[string][]catalog.Model {
	if len(sides) == 0 {
		return nil
	}
	out := make(map[string][]catalog.Model, len(sides))
	for _, s := range sides {
		out[s.base] = s.models
		if s.models == nil {
			out[s.base] = []catalog.Model{}
		}
	}
	return out
}

// keepDeadSides is what a base that could not be asked this time keeps: the
// models it listed last time, as fetchPerKey's keys keep theirs. A read that
// failed says nothing about what the vendor serves today, and a model of a
// failed endpoint read as gone is dropped from the user's picks for good,
// with no way back (#904).
//
// What is kept is that base's own models alone: a model the bases that
// answered have dropped is dropped here too, however many of them dropped
// it, and however many endpoints are down. Keeping every model of the list
// saved before would bring such a model back, which is the same fault the
// other way round (#904, yetone's review).
//
// A base in none of the saved parts is one that has never answered, and
// keeps nothing: the whole list saved before is not its own. Reading an
// absent part as the whole list kept a model its vendor had already
// dropped, and then saved that guess as what the base listed, so from then
// on the model was a base's own and could never be dropped again (#904,
// yetone's review of #1006).
//
// A list saved without its parts (before this kept them) says nothing about
// which base listed what, so the models no answering base lists are kept
// this once, and the next fetch with every base answering says which they
// are.
//
// kept are the models this fetch's list is made of, saved the parts to
// write beside it: not every base kept from is saved, only one whose part
// was read out of the file rather than stood in for.
func (p Provider) keepDeadSides(dead []string, answered []side) (kept []catalog.Model, saved []side) {
	old, last, ok := catalog.LiveSplit(p.ID)
	if !ok || len(last) == 0 {
		return nil, nil
	}
	listed := map[string]bool{}
	for _, s := range answered {
		for _, m := range s.models {
			listed[m.ID] = true
		}
	}
	// a model another of the provider's keys alone sees is not this key's
	// to keep (fetchPerKey's Keys)
	mine := func(m catalog.Model) bool {
		return p.Key == "" || len(m.Keys) == 0 || slices.Contains(m.Keys, keyID(p.Key))
	}
	var out []side
	for _, base := range dead {
		own, had := old[base]
		if !had {
			if old != nil {
				// the parts are saved and this base is in none of them: it
				// has never answered, so it has no models of its own
				continue
			}
			// no parts at all: what no answering base lists is kept, this
			// once, and not saved as this base's own
			own = last
		}
		var part []catalog.Model
		for _, m := range own {
			if (had || !listed[m.ID]) && mine(m) {
				part = append(part, m)
			}
		}
		kept = append(kept, part...)
		if had {
			out = append(out, side{base, part})
		}
	}
	return kept, out
}

// fixV1 adds the /v1 an OpenAI-style base URL was given without, when
// the models were found only under it: base/models didn't answer and
// base/v1/models did. The list is asked for at both, but a request goes
// to the base as written, so base/chat/completions would miss what
// base/v1/chat/completions serves. Both OpenAI URLs that were base are
// set right, and the base the models are at is returned. A base with a
// version in its path (Ark's …/api/plan/v3, Zhipu's …/api/paas/v4) is
// the vendor's API as written and is never given a /v1: no list is asked
// for under one there (catalog.FetchAt), and none is added here.
func (p Provider) fixV1(ctx context.Context, base, at string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" || at != base+"/v1/models" && at != catalog.RelayOpenAIList(base) || catalog.Versioned(base) {
		return base
	}
	if p.servesAtBase(ctx, base) {
		// a URL the user typed is kept as typed: a vendor that lists its
		// models under /v1 but serves chat at the base has no /v1 to add
		// (JNDliuliuM on X)
		return base
	}
	return p.setV1(base)
}

// servesAtBase reports whether p's OpenAI URL that is base has its
// endpoint there: a POST of an empty body to base/chat/completions (or
// /responses) that is answered with anything but 404, 405 or a web page
// served 200 — a 400 for the missing model, a 401 for the key — names a
// route that exists. A request that fails to connect says nothing, and is
// taken as the URL being right.
func (p Provider) servesAtBase(ctx context.Context, base string) bool {
	for _, e := range []struct{ at, end string }{{p.Base(Chat), "/chat/completions"}, {p.Base(Responses), "/responses"}} {
		if strings.TrimRight(strings.TrimSpace(e.at), "/") != base {
			continue
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+e.end, strings.NewReader("{}"))
		if err != nil {
			cancel()
			return true
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range AuthHeaders(p, Chat) {
			req.Header.Set(k, v)
		}
		res, err := p.Do(http.DefaultClient, req)
		if err != nil {
			cancel()
			return true
		}
		// a relay's site answers any path its API isn't at 200 with its
		// own page (new-api's and one-api's web app): no route of the
		// API's (sarosaka1023 on X)
		res = NotAnAPIReply(res, "")
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
		res.Body.Close()
		cancel()
		if res.StatusCode == http.StatusBadGateway && ServedPage(string(b)) {
			continue
		}
		if res.StatusCode != http.StatusNotFound && res.StatusCode != http.StatusMethodNotAllowed {
			return true
		}
	}
	return false
}

// setV1 is base with the /v1 it was given without, set on p's OpenAI
// URLs that were base, as saved; base when p can't be saved.
func (p Provider) setV1(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	fixed := base + "/v1"
	f, err := read()
	if err != nil {
		return base
	}
	for i := range f.Providers {
		q := &f.Providers[i]
		if q.ID != p.ID {
			continue
		}
		changed := false
		for _, u := range []*string{&q.Chat, &q.Responses} {
			if strings.TrimRight(strings.TrimSpace(*u), "/") == base {
				*u, changed = fixed, true
			}
		}
		if changed {
			if err := store(f); err != nil {
				return base
			}
		}
		return fixed
	}
	return base
}

// An explicit text-only answer wins. Without one, an unknown answer stays
// unknown; the caller can still use the catalog's image capability estimate.
func sharedImageInput(a, b *bool) *bool {
	if a != nil && !*a {
		return a
	}
	if b != nil && !*b {
		return b
	}
	if a == nil || b == nil {
		return nil
	}
	return a
}

// anyImageInput is a group's answer from two of its members': it takes
// images when one of them does (the gateway sends a request with an image
// to the members that see, #756), is text-only when both are, and is
// unknown otherwise.
func anyImageInput(a, b *bool) *bool {
	if a != nil && *a {
		return a
	}
	if b != nil && *b {
		return b
	}
	if a != nil && b != nil {
		return a
	}
	return nil
}
