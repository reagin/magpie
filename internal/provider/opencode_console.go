package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider/opencode"
)

// What OpenCode holding a key sends Zen besides the key (CorrectRoad on X,
// v0.1.5573: OpenCode 2.4.3's request to Zen's free tier, which was
// served, carried x-opencode-org-id; magpie's, refused 429 "Free usage
// limit reached", didn't).
//
// No line of OpenCode's sets that header on a chat request (2.4.3 and
// 2.4.4, packages/core/src/session/model-request.ts). It comes from the
// OpenCode Console: OpenCode holding a credential for its opencode
// integration (an OpenCode account signed in, or a key saved for it) asks
// GET {console}/api/v2/config with it (plugin/provider/opencode.ts,
// fetchConfig) every five minutes, and the providers that answer names
// are layered under the user's own config ("Its providers authenticate
// with, and only exist for, that connection", config/integration.ts), so
// a header the Console gives the opencode provider goes on each of its
// requests (model.ts, Provider.mergeHeaders). A key's Console request
// carries the key alone: x-org-id goes only with an account's orgID
// (console-access.ts). OpenCode signed out, or holding a Go key saved for
// OpenCode Go alone, asks no Console and sends "public" and no such
// header (testdata/opencode-2.4.4-credentials.json).
//
// So a request magpie signs with the user's own key to Zen's free tier
// (zenFreeTier) asks the Console's config with that key, as OpenCode
// holding it does, and carries the x- headers its opencode provider
// names (OpenCodeFreeAuth). The answer is kept per key for five minutes,
// as OpenCode keeps it, and asked again in the background past that. A
// Console that answers no such provider, refuses the key or can't be
// reached adds nothing, and the request goes as it did. Asked again
// signed out (RetryZenFreePublic), the request carries none of them.
// OpenCode retries no refusal with "public", a 429 included, so neither
// does magpie past the key refusals it already took.

// openCodeConsoleServer is the Console OpenCode asks
// (ConsoleAccess.defaultServer).
var openCodeConsoleServer = openCodeConsoleDefault

const openCodeConsoleDefault = OpenCodeConsole

// openCodeConsoleDo sends a Console request: through Bun's fetch, as
// OpenCode's own goes, where Bun can be had, else Go's (a var for tests).
var openCodeConsoleDo = func(ctx context.Context, method, url string, h map[string]string, body []byte) (*http.Response, error) {
	if hasBun() {
		res, err := bunFetch(ctx, plugin.FetchRequest{Provider: zenBunProvider, URL: url, Method: method, Headers: h, Body: body})
		if err == nil || hasBun() {
			return res, err
		}
	}
	return opencode.ConsoleGo(ctx, method, url, h, body)
}

// OpenCodeConsoleForTests points the Console, its sign-in included, at
// url, asked through Go's client, with no answer kept, and returns what
// puts it back.
func OpenCodeConsoleForTests(url string) (restore func()) {
	server, do := openCodeConsoleServer, openCodeConsoleDo
	openCodeConsoleServer, openCodeConsoleDo = url, opencode.ConsoleGo
	opencode.ConsoleClear()
	return func() { openCodeConsoleServer, openCodeConsoleDo = server, do; opencode.ConsoleClear() }
}

// OpenCodeFreeAuth signs a request to Zen's free tier as OpenCode signs
// it. With an OpenCode account signed in (opencode_account.go), the
// account's access token goes in place of the key, with the headers the
// Console gives the token and the account's org. Else, signed with the
// user's own key, it carries the headers the Console gives that key, as
// OpenCode holding the key sends them. A header req has already stays as
// it is. Any other request is left alone, a paid one with its key.
func OpenCodeFreeAuth(req *http.Request) {
	if req == nil || !zenFreeTier(req) {
		return
	}
	key, org := opencode.SentKey(req), ""
	if access, o, ok := openCodeAccountToken(req.Context()); ok {
		opencode.SignWith(req, access)
		key, org = access, o
	}
	if key == "" {
		return
	}
	for k, v := range openCodeConsoleFor(req.Context(), key, org) {
		if req.Header.Get(k) == "" {
			req.Header.Set(k, v)
		}
	}
}

// openCodeConsoleFor is what the Console's opencode provider names for
// key, with an account's org: the kept answer, asked first when there is none (waiting at most
// opencode.ConsoleWait), and again in the background once it is older
// than opencode.ConsoleEvery. A test binary never asks the real Console.
func openCodeConsoleFor(ctx context.Context, key, org string) map[string]string {
	if openCodeConsoleTestOnly() {
		return nil
	}
	id := opencode.ConsoleID(key, org)
	opencode.ConsoleKeys.Lock()
	if opencode.ConsoleKeys.M == nil {
		opencode.ConsoleKeys.M = map[string]*opencode.ConsoleEntry{}
	}
	e := opencode.ConsoleKeys.M[id]
	first := e == nil
	if first {
		e = &opencode.ConsoleEntry{Key: opencode.ConsoleKeyID(key), Ready: make(chan struct{})}
		opencode.ConsoleKeys.M[id] = e
	}
	ask := !e.Asking && (first || time.Since(e.At) >= opencode.ConsoleEvery)
	if ask {
		e.Asking = true
	}
	ready := e.Ready
	opencode.ConsoleKeys.Unlock()
	if ask {
		go func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), opencode.ConsoleWait)
			defer cancel()
			got, ok := openCodeConsoleAsk(ctx, key, org)
			opencode.ConsoleKeys.Lock()
			if ok || e.At.IsZero() {
				e.Headers = got // a failed ask keeps the last answer
			}
			e.At, e.Asking = time.Now(), false
			select {
			case <-e.Ready:
			default:
				close(e.Ready)
			}
			opencode.ConsoleKeys.Unlock()
		}()
	}
	select {
	case <-ready:
	case <-ctx.Done():
		return nil
	case <-time.After(opencode.ConsoleWait):
	}
	opencode.ConsoleKeys.Lock()
	defer opencode.ConsoleKeys.Unlock()
	return e.Headers
}

// openCodeConsoleAsk asks the Console's config with key as OpenCode does
// (fetchConfig: Accept JSON, the key or an account's token as bearer,
// the account's org as x-org-id, OpenCode's User-Agent),
// and returns the x- headers its opencode provider names. ok is false
// when the Console couldn't be asked or answered past a refusal (a 5xx,
// an unreadable body), so the last answer is kept; a refusal or a 404 is
// an answer of none.
func openCodeConsoleAsk(ctx context.Context, key, org string) (map[string]string, bool) {
	h := map[string]string{
		"accept":        "application/json",
		"authorization": "Bearer " + key,
		"user-agent":    opencode.OpenCodeUserAgent(),
	}
	if org != "" {
		h["x-org-id"] = org
	}
	res, err := openCodeConsoleDo(ctx, http.MethodGet, strings.TrimSuffix(openCodeConsoleServer, "/")+"/api/v2/config", h, nil)
	if err != nil {
		return nil, false
	}
	defer res.Body.Close()
	if res.StatusCode >= 500 {
		return nil, false
	}
	if res.StatusCode != http.StatusOK {
		return nil, true
	}
	var got struct {
		Providers map[string]struct {
			Headers map[string]any `json:"headers"`
		} `json:"providers"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&got) != nil {
		return nil, false
	}
	var out map[string]string
	for k, v := range got.Providers["opencode"].Headers {
		s, _ := v.(string)
		k = strings.ToLower(strings.TrimSpace(k))
		if !opencode.ConsoleHeader(k, s) {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[k] = s
		if len(out) == 8 {
			break
		}
	}
	return out, true
}
