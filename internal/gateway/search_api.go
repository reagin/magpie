package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
	"github.com/yetone/magpie/internal/usage/budget"
)

// When no provider can search, magpie's web_search tool is answered by a
// search API the user gave a key to (#419): what it found goes to the
// model as it came, each page's title, address and what it says, with no
// model asked to read it first.

// searchHits is how many pages a search API is asked for when the search
// names no count and the user set none (settings.SearchCount), and
// searchHitsMost the most one may name (web_search's count): Brave and
// Tavily take no more than 20.
const (
	searchHits     = settings.SearchCountDefault
	searchHitsMost = settings.SearchCountMost
)

type searchCountKey struct{}

// withSearchCount is ctx with the search in it asking for n pages, held
// to 1 through searchHitsMost.
func withSearchCount(ctx context.Context, n int) context.Context {
	return context.WithValue(ctx, searchCountKey{}, min(max(n, 1), searchHitsMost))
}

// searchCount is how many pages the search in ctx asks for: the count it
// named (withSearchCount), else the count the user set in Settings › Web
// search (#5545), searchHits when they set none.
func searchCount(ctx context.Context) int {
	if n, ok := ctx.Value(searchCountKey{}).(int); ok {
		return n
	}
	return settings.Shared().SearchPages()
}

// canSearch is whether magpie can answer its web_search tool: a provider
// searches for it, or a search API does.
func canSearch() bool {
	if _, _, ok := searcher(); ok {
		return true
	}
	return len(provider.SearchAPIs()) > 0
}

// CanSearch is canSearch for the agents' rows: whether a web_search
// server tool asked of any model here is answered.
func CanSearch() bool { return canSearch() }

// Searcher names the provider and model magpie searches with for a model
// that can't, "" when none can.
func Searcher() string {
	if p, m, ok := searcher(); ok {
		return searcherName(p, m)
	}
	return ""
}

// searcherName is a searcher by its model and provider, as the admin page
// writes every model it lists ("model · provider"); a Kimi Code plan,
// which searches with no model, and a ChatGPT account by the backend's
// search, by its name.
func searcherName(p provider.Provider, model string) string {
	if model == "" || model == websearch.CodexModel {
		return p.Name
	}
	if e, ok := provider.ServedEntryOf(p.ID + "/" + model); ok && e.Name != "" {
		model = e.Name
	}
	return model + " · " + p.Name
}

// AutoSearcher names the provider and model magpie picks to search with
// when Settings names none, "" when none can.
func AutoSearcher() string {
	if p, m, ok := autoSearcher(); ok {
		return searcherName(p, m)
	}
	return ""
}

// NamedSearchModel is the model the searcher Settings names searches with,
// as "<provider>/<model>": what an agent's own web search row asks, so a
// search goes to the searcher the user picked rather than first to the
// agent's model (dsh, 我只会玩单机 on Discord). "" when Settings names
// none, provider search is off, the one named can't be used, or it
// searches with no model (a Kimi Code plan's search service).
func NamedSearchModel() string {
	p, m, why := chosenSearcher()
	if p == nil || why != "" || m == "" || m == websearch.CodexModel {
		return ""
	}
	return p.ID + "/" + m
}

// SearcherUnused is why the searcher Settings names isn't used (one of
// the Searcher* reasons), "" when it is or none is named.
func SearcherUnused() string {
	_, _, why := chosenSearcher()
	return why
}

// apiSearch asks the search APIs, in their order, until one answers. Two
// or more marked mix (SearchAPI.Mix, #2845) are asked first, together,
// and what they found is merged (askSearchAPIsTogether); the others are
// asked, in order, only when none of those found anything.
func (s *Server) apiSearch(ctx context.Context, query string) (string, []ir.Hit, error) {
	query, err := maskedQuery(ctx, query, nil)
	if err != nil {
		return "", nil, err
	}
	var errs []error
	apis := provider.SearchAPIs()
	if mixed := slices.DeleteFunc(slices.Clone(apis), func(a provider.SearchAPI) bool { return !a.Mix }); len(mixed) > 1 {
		pages, err := s.askSearchAPIsTogether(ctx, mixed, query)
		if len(pages) > 0 {
			said, hits := websearch.PagesSaid(pages)
			return said, hits, nil
		}
		errs = append(errs, err)
		apis = slices.DeleteFunc(apis, func(a provider.SearchAPI) bool { return a.Mix })
	}
	for _, a := range apis {
		pages, err := s.askSearchAPIKeys(ctx, a, query)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", a.Name(), err))
			continue
		}
		if len(pages) == 0 {
			errs = append(errs, fmt.Errorf("%s found nothing", a.Name()))
			continue
		}
		said, hits := websearch.PagesSaid(pages)
		return said, hits, nil
	}
	return "", nil, errors.Join(errs...)
}

// searchMixMost is the most pages a mixed search gives the model: two
// search APIs' worth of the count the search asks for (searchCount: the
// one it named, else the user's, 6 by default), never more than one
// search may name (searchHitsMost).
func searchMixMost(ctx context.Context) int {
	return min(2*searchCount(ctx), searchHitsMost)
}

// askSearchAPIsTogether asks each search API at once, each with its own
// keys and timeouts as when it is asked alone (askSearchAPIKeys), and
// merges what they found (websearch.Mix). One that fails or finds nothing
// leaves the others' pages; the error says what each of those said.
func (s *Server) askSearchAPIsTogether(ctx context.Context, apis []provider.SearchAPI, query string) ([]websearch.Page, error) {
	found := make([][]websearch.Page, len(apis))
	errs := make([]error, len(apis))
	var wg sync.WaitGroup
	for i, a := range apis {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pages, err := s.askSearchAPIKeys(ctx, a, query)
			switch {
			case err != nil:
				errs[i] = fmt.Errorf("%s: %w", a.Name(), err)
			case len(pages) == 0:
				errs[i] = fmt.Errorf("%s found nothing", a.Name())
			}
			found[i] = pages
		}()
	}
	wg.Wait()
	return websearch.Mix(found, searchMixMost(ctx)), errors.Join(errs...)
}

// askSearchAPIKeys asks a search API with its keys, in websearch.KeyOrder:
// on to the next while one is refused (out of credit, rate limited,
// turned away; #1477), which then rests (websearch.RestFor). Anything else, such as
// no answer in time, isn't about the key, and the next isn't tried.
func (s *Server) askSearchAPIKeys(ctx context.Context, a provider.SearchAPI, query string) ([]websearch.Page, error) {
	if v, ok := provider.SearchVendorOf(a.Vendor); ok && v.Plugin != "" && v.Auth != "" {
		return s.askSearchSignedIn(ctx, a, v, query)
	}
	keys := a.Keys()
	if len(keys) == 0 {
		keys = []string{""}
	}
	var errs []error
	for _, i := range websearch.KeyOrder(a, keys, time.Now()) {
		one := a
		one.Key = keys[i]
		ctx, _ := withSearchWire(ctx, one.Key)
		ctx, cancel := context.WithTimeout(ctx, searchTimeout/4)
		start := time.Now()
		pages, err := s.askSearchAPI(ctx, one, query)
		cancel()
		s.logSearchAPI(ctx, one, query, start, len(pages), err)
		if err == nil {
			websearch.WakeKey(a.Vendor, keys[i])
			return pages, nil
		}
		var r websearch.Refused
		refused := errors.As(err, &r)
		if refused && keys[i] != "" {
			d, why := websearch.RestFor(a.Vendor, r.Status, r.RetryAfter, time.Now())
			websearch.RestKey(a.Vendor, keys[i], d, why, time.Now())
		}
		if len(keys) > 1 {
			err = fmt.Errorf("%s: %w", websearch.KeyLabel(i, keys[i]), err)
		}
		errs = append(errs, err)
		if !refused {
			break
		}
	}
	return nil, errors.Join(errs...)
}

// logSearchAPI writes the request log's row of one ask of a search API
// with one key (usage.SourceSearch; cybercaius on Discord: which search
// API each search used, and how much, couldn't be seen): the API by name,
// where it was asked, the key masked, how long it took and how it ended.
func (s *Server) logSearchAPI(ctx context.Context, a provider.SearchAPI, query string, start time.Time, found int, err error) {
	rec := usage.Record{Requested: a.Name(), Host: provider.HostOf(a.Base())}
	if a.Key != "" {
		rec.ProviderKeyID, rec.ProviderKeyName = websearch.KeyID(a.Vendor, a.Key), provider.MaskSearchKey(a.Key)
	}
	s.logSearch(ctx, rec, query, start, found, err)
}

// logSearch writes rec, a search magpie ran with a search API or a plan's
// own search service, as the request log's row of it: the agent it was
// for, how long it took and how it ended (200, the API's refusal, the
// error, "found nothing"). The query is never kept, nor said in the
// error: the row may go to another computer the usage syncs with. The
// ask is a request of the Routing page's and Recent calls', its exchange
// kept by the request archive when it is on (keepSearch).
func (s *Server) logSearch(ctx context.Context, rec usage.Record, query string, start time.Time, found int, err error) {
	// a read of a page (kindWebFetch) says so; every other row is a search
	rec.Time, rec.Agent, rec.Kind, rec.Source = start, "magpie", cmp.Or(rec.Kind, "web_search"), usage.SourceSearch
	rec.Millis = time.Since(start).Milliseconds()
	if f := searchFor(ctx); f != nil && f.Agent != "" {
		rec.Agent = f.Agent
	}
	f, _ := ctx.Value(adviseForKey{}).(adviseFor)
	rec.Session, rec.NativeSession = cmp.Or(rec.Session, f.session), cmp.Or(rec.NativeSession, f.native)
	who := access.Caller(ctx)
	rec.CallerKeyID, rec.CallerKeyName, rec.CallerIssuerID = who.KeyID, who.KeyName, who.IssuerID()
	switch {
	case err != nil && found == 0 && errors.Is(err, errFoundNothing):
		rec.Error = "found nothing"
	case err != nil:
		said := err.Error()
		var ue *url.Error // its URL holds the query of an API asked by GET
		if errors.As(err, &ue) {
			said = ue.Op + " " + provider.HostOf(ue.URL) + ": " + ue.Err.Error()
		}
		if q := strings.TrimSpace(query); q != "" {
			for _, form := range []string{q, url.QueryEscape(q), url.PathEscape(q)} {
				said = strings.ReplaceAll(said, form, "…")
			}
		}
		rec.Error = keepMsg(said)
		var r websearch.Refused
		if errors.As(err, &r) {
			rec.Status = r.Status
		}
	case found == 0:
		rec.Error = "found nothing"
	default:
		rec.Status = http.StatusOK
	}
	s.keepSearch(ctx, &rec, start)
	budget.Append(rec)
}

// askSearchAPI asks one search API for the query.
func (s *Server) askSearchAPI(ctx context.Context, a provider.SearchAPI, query string) ([]websearch.Page, error) {
	if v, ok := provider.SearchVendorOf(a.Vendor); ok && v.Plugin != "" {
		return s.askPluginSearch(ctx, a, v, query)
	}
	n := searchCount(ctx)
	var r *http.Request
	var err error
	var sent []byte
	post := func(path string, body any) {
		b, _ := json.Marshal(body)
		sent = b
		if r, err = http.NewRequestWithContext(ctx, http.MethodPost, a.Base()+path, bytes.NewReader(b)); err == nil {
			r.Header.Set("Content-Type", "application/json")
		}
	}
	getAt := func(at string, q url.Values) {
		r, err = http.NewRequestWithContext(ctx, http.MethodGet, at+"?"+q.Encode(), nil)
	}
	get := func(path string, q url.Values) { getAt(a.Base()+path, q) }
	switch a.Vendor {
	case "tavily":
		post("/search", map[string]any{"query": query, "max_results": n, "search_depth": "basic"})
	case "brave":
		get("/res/v1/web/search", url.Values{"q": {query}, "count": {fmt.Sprint(n)}})
	case "exa":
		post("/search", map[string]any{"query": query, "numResults": n,
			"contents": map[string]any{"text": map[string]any{"maxCharacters": websearch.PageText}}})
	case "firecrawl":
		post("/v2/search", map[string]any{"query": query, "limit": n})
	case "deepseek":
		// DeepSeek's Search API takes a query of 1 to 128 characters
		// (api-docs.deepseek.com/guides/search); its page text is its
		// summary, so need_content is left false
		post("/v1/tools/search", map[string]any{"query": websearch.FirstRunes(query, websearch.DeepSeekQueryMax), "count": n})
	case "ollama":
		// Ollama's web search (docs.ollama.com/capabilities/web-search)
		// gives at most 10 results a call; the reply is cut to n below
		post("/api/web_search", map[string]any{"query": query, "max_results": min(n, 10)})
	case "volcengine":
		// Doubao Search Custom (volcengine.com/docs/87772/2272953): a
		// query of 1 to 100 characters, web pages only, and only those
		// with a URL (NeedUrl leaves out its 火山如意 cards, which have none)
		post("/search_api/web_search", map[string]any{"Query": websearch.FirstRunes(query, websearch.VolcQueryMax), "SearchType": "web",
			"Count": n, "Filter": map[string]any{"NeedUrl": true}})
	case "wsa":
		// Tencent Cloud's Yuanbao Search by its service API key
		// (cloud.tencent.com/document/product/1806/130615): Cnt is one of
		// 10/20/30/40/50 (cloud.tencent.com/document/api/1806/121811), and
		// a smaller one is turned away, so the fewest that covers n, cut
		// to n below
		post("/SearchPro", map[string]any{"Query": query, "Cnt": websearch.WSACount(n)})
	case "tinyfish":
		// TinyFish's Search API (docs.tinyfish.ai/search-api/reference): a
		// GET at its root with the query; it takes no count, answers a
		// page of about 10, cut to n below
		get("/", url.Values{"query": {query}})
	case "jina":
		// Jina Reader's s.jina.ai search (s.jinaai.cn in China,
		// jina-ai/reader#1237): X-Respond-With: no-content asks for the
		// SERP's snippets without crawling each page
		post("/", map[string]any{"q": query, "num": n})
	case "contextdev":
		// Context.dev's Web Search (docs.context.dev/api-reference/
		// web-scraping/search): a query of 1 to 500 characters and 1 to
		// 100 results; no markdownOptions or highlightsOptions, which cost
		// more and need a key, so its pages are their descriptions
		post("/v1/web/search", map[string]any{"query": websearch.FirstRunes(query, websearch.ContextDevQueryMax), "numResults": n})
	case "searxng":
		get("/search", url.Values{"q": {query}, "format": {"json"}})
	case "you":
		// with a key, its Search API; without one, its free search (#1626),
		// at an address of the user's own when one is set
		switch {
		case a.Key != "":
			post("/v1/search", map[string]any{"query": query, "count": n})
		case a.URL != "":
			get("/v1/agents/search", url.Values{"query": {query}, "count": {fmt.Sprint(n)}})
		default:
			getAt(provider.YouFreeSearch, url.Values{"query": {query}, "count": {fmt.Sprint(n)}})
		}
	default:
		return nil, fmt.Errorf("magpie can't ask %q", a.Vendor)
	}
	if err != nil {
		return nil, err
	}
	r.Header.Set("Accept", "application/json")
	r.Header.Set("User-Agent", SearchAgent)
	if a.Vendor == "you" {
		// the tag You.com asked for, to tell magpie's searches apart (#1626)
		r.Header.Set("User-Agent", SearchAgent+" youdotcom-integration/yetone-magpie")
	}
	if a.Vendor == "jina" {
		r.Header.Set("X-Respond-With", "no-content")
	}
	if a.Key != "" {
		switch a.Vendor {
		case "brave":
			r.Header.Set("X-Subscription-Token", a.Key)
		case "exa", "you", "tinyfish":
			r.Header.Set("X-API-Key", a.Key)
		default:
			r.Header.Set("Authorization", "Bearer "+a.Key)
		}
	}
	// the key goes to the address the API is set at (#1580) and nowhere
	// else: Go drops only Authorization on a redirect to another host,
	// never Brave's or Exa's own key headers, so such a redirect isn't
	// followed, and its answer is said as the error it is
	c := *s.client
	c.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if next.URL.Scheme != via[0].URL.Scheme || next.URL.Host != via[0].URL.Host {
			return http.ErrUseLastResponse
		}
		return nil
	}
	res, err := c.Do(r)
	res = tapSearch(ctx, r, sent, res)
	if err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("no answer in time")
		}
		return nil, err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode >= 300 && res.StatusCode < 400 && res.Header.Get("Location") != "" {
		return nil, fmt.Errorf("%s: it sends the search on to %s, which isn't given its key; set that address instead", res.Status, res.Header.Get("Location"))
	}
	status := res.StatusCode
	var volcMsg string
	switch a.Vendor {
	case "volcengine":
		// its error is in ResponseMetadata.Error, a code beside the
		// status, and may come with a 200
		status, volcMsg = websearch.VolcError(b, status)
	case "wsa":
		// Tencent Cloud's is in Response.Error, its HTTP status 200
		status, volcMsg = websearch.WSAError(b, status)
	}
	if status >= 300 {
		msg := provider.APIError(b, res.Status)
		if volcMsg != "" {
			msg = volcMsg
		}
		if a.Vendor == "you" {
			// You.com's error is a code ("payment_required"), its message
			// beside it the words
			var e struct{ Message string }
			if json.Unmarshal(b, &e) == nil && e.Message != "" {
				msg = e.Message
			}
		}
		if a.Vendor == "jina" {
			// Jina's ParamValidationError puts the status number ("40001")
			// in message and the words in readableMessage
			var e struct {
				Status          int    `json:"status"`
				Message         string `json:"message"`
				ReadableMessage string `json:"readableMessage"`
			}
			if json.Unmarshal(b, &e) == nil && e.ReadableMessage != "" && (e.Message == "" || e.Message == fmt.Sprint(e.Status)) {
				msg = e.ReadableMessage
			}
		}
		if a.Vendor == "contextdev" {
			if m := websearch.ContextDevMessage(b, status, a.Key != ""); m != "" {
				msg = m
			}
		}
		// an API that says the key back in its error doesn't get it into
		// magpie's logs or the model's turn
		if a.Key != "" {
			msg = strings.ReplaceAll(msg, a.Key, provider.MaskSearchKey(a.Key))
		}
		if websearch.KeyRefusal(status) {
			return nil, websearch.Refused{Status: status, Msg: msg, RetryAfter: res.Header.Get("Retry-After")}
		}
		return nil, errors.New(msg)
	}
	pages, err := websearch.ReadAnswer(a.Vendor, b)
	if err != nil {
		return nil, fmt.Errorf("unexpected reply: %w", err)
	}
	if len(pages) > n {
		pages = pages[:n]
	}
	return pages, nil
}

// runPluginSearch asks a plugin's search API in the host (a test's has no host).
var runPluginSearch = plugin.RunSearch

// askPluginSearch asks a search API a plugin gives (its search hook) in the
// plugin host. It is asked as a built-in is: from askSearchAPIKeys, so with
// the user's keys in their order, the same time to answer, the same rest of
// a key it refused (the plugin throws an error with a status) and the same
// row in the request log; and with the query apiSearch masked. What it
// found is cut and cleaned as a built-in's pages are.
func (s *Server) askPluginSearch(ctx context.Context, a provider.SearchAPI, v provider.SearchVendor, query string) ([]websearch.Page, error) {
	n := searchCount(ctx)
	got, err := runPluginSearch(ctx, v.Plugin, v.PluginID, query, n, a.Key, a.Base())
	notePluginSearch(ctx, v.Plugin, pluginSearchAsked(v, query, n, a.Base(), a.Key, ""), map[string]any{"results": got}, err)
	if err != nil {
		var r plugin.SearchRefused
		if errors.As(err, &r) {
			msg := r.Msg
			if a.Key != "" {
				msg = strings.ReplaceAll(msg, a.Key, provider.MaskSearchKey(a.Key))
			}
			if websearch.KeyRefusal(r.Status) {
				return nil, websearch.Refused{Status: r.Status, Msg: msg, RetryAfter: r.RetryAfter}
			}
			return nil, errors.New(msg)
		}
		if ctx.Err() != nil {
			return nil, errors.New("no answer in time")
		}
		if a.Key != "" {
			err = errors.New(strings.ReplaceAll(err.Error(), a.Key, provider.MaskSearchKey(a.Key)))
		}
		return nil, err
	}
	return pluginPages(got, n), nil
}

// pluginPages are the pages a plugin's search found, cut and cleaned as a
// built-in's are, at most n.
func pluginPages(got []plugin.SearchPage, n int) []websearch.Page {
	var pages []websearch.Page
	for _, r := range got {
		if r.URL == "" {
			continue
		}
		title := websearch.Plain(r.Title)
		if title == "" {
			title = r.URL
		}
		pages = append(pages, websearch.Page{Title: title, URL: r.URL, Text: websearch.Clip(websearch.Plain(r.Text), websearch.PageText), Age: r.Age})
		if len(pages) == n {
			break
		}
	}
	return pages
}
