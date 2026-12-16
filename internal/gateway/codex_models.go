package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/bridge/codexcat"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
)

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
