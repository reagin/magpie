package provider

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/opencode"
)

// OpenCodeClient makes a request to OpenCode's gateway (Zen or Go) carry
// what OpenCode 2.4.4 itself sends there, as captured on 2026-12-02
// (testdata/opencode-2.4.4-chat.json; packages/core/src/session/
// model-request.ts:327-335): its User-Agent (OpenCodeUserAgent),
// trace headers b3 and traceparent (one trace a session, a new span each
// request), x-opencode-client cli, the project dir is in
// (OpenCodeProject), and the session in x-opencode-session,
// x-opencode-session-id, x-session-affinity and x-session-id, with Accept
// */*. 1.x's x-opencode-request and its project "global" (which 2.x sends
// only from a git repository with no remote and no commit) don't go: Zen's
// free tier answers 429 FreeUsageLimitError to 1.x's shape (#3491). Zen
// reads the session id as OpenCode lays one out (openCodeSession); session
// names the conversation, whose turns keep one session id, which Zen routes
// and caches by. dir is the folder the agent works in, the home folder
// when "". Its body goes gzipped (OpenCodeCompressed). The order 2.4.4
// sends them in isn't kept: Go's HTTP/1 writes
// headers sorted and HTTP/2 in no fixed order.
//
// parent, when not "", names the conversation session is a subagent of
// (a child session, in OpenCode's words): its own id goes in
// x-opencode-session-id, the parent's in x-opencode-parent-session-id
// and x-parent-session-id, and the parent's in x-opencode-session,
// x-session-affinity and x-session-id too, which group a session's
// requests for the gateway's cache: OpenCode's child shares its parent's
// (packages/core/src/session/affinity.ts).
func OpenCodeClient(h http.Header, session, parent, dir string) {
	pid := ""
	if parent != "" && parent != session {
		pid = openCodeSession(parent) // first, as the parent was made first
	}
	id := openCodeSession(session)
	affinity := id
	for _, k := range []string{"x-opencode-parent-session-id", "x-parent-session-id"} {
		h.Del(k)
	}
	if pid != "" && pid != id {
		affinity = pid
		h.Set("x-opencode-parent-session-id", pid)
		h.Set("x-parent-session-id", pid)
	}
	b3, traceparent := openCodeTrace(id)
	h.Set("User-Agent", opencode.OpenCodeUserAgent())
	h.Set("b3", b3)
	h.Set("traceparent", traceparent)
	h.Set("x-opencode-client", "cli")
	h.Set("x-opencode-project", opencode.OpenCodeProject(dir))
	h.Set("x-opencode-session-id", id)
	for _, k := range []string{"x-opencode-session", "x-session-affinity", "x-session-id"} {
		h.Set(k, affinity)
	}
	h.Del("x-opencode-request")
	h.Set("Accept", "*/*")
}

// OpenCodeSession names a session on a request to OpenCode's gateway that
// names none yet: since September 2026 it answers every request without
// x-opencode-session 400 "Request is missing x-opencode-session and
// cannot be routed efficiently" (luci on Discord). A call that is no
// conversation's turn — a model list, a System One decision, a key check —
// gets a session of its own, as OpenCode gives its own stateless calls
// one (packages/core/src/generate.ts: "Gateways require session
// attribution even for a stateless call"). A turn's is named before this,
// by OpenCodeClient, and stays; so does one the user set on the provider.
// Sign calls it, so every signed request has it.
func OpenCodeSession(h http.Header, u string) {
	if !opencode.OpenCodeURL(u) || h.Get("x-opencode-session") != "" {
		return
	}
	id := openCodeSession("")
	h.Set("x-opencode-session", id)
	h.Set("x-opencode-session-id", id)
}

// OpenCodeFree says whether model is one of OpenCode Zen's free ones on p,
// which Zen serves only to what looks like OpenCode: besides the headers
// OpenCodeClient sets, a streamed request offering OpenCode's core tools
// (OpenCodeTools, OpenCodeToolSchemas) with OpenCode's environment block
// in its system prompt (OpenCodeEnvironment), at the paths OpenCode 2
// asks (OpenCodeFreeURL), as checked against Zen in October 2026. The
// gateway asks them so whoever the client is (gateway/zenfree.go), and the
// Test button's probe so (zenFreeProbe). A free model is one whose id ends
// in -free, or one models.dev's opencode prices at nothing, as big-pickle,
// whose id doesn't say so (361 on Discord: it answered 403 "OpenCode's
// free tier can only be used from within OpenCode"); openCodeFreeIDs are
// such ones known without the catalog.
//
// On OpenCode Go's gateway a model Go lists itself (models.dev's
// opencode-go: beam-free and cat-jam-free among them) is none of these:
// Go serves it with the Go key, at Go, under OpenCode's opencode-go
// provider. Go's free ones are shaped as OpenCode shapes them all the same
// (OpenCodeGoOwnFree, OpenCodeShaped), with OpenCode's whole system
// message in front of the client's (OpenCodePrompt), as OpenCode asks
// them. withtee on X saw Go's free models say back the environment block's
// "Prefer /tmp/opencode" line when only the block was added to Claude
// Code's prompt; it now goes inside OpenCode's own message, as OpenCode
// sends it, which a model can still read back. A Zen free
// model Go doesn't list stays one, for Zen's free tier asks it when Go
// refuses it (RetryOpenCodeFreeOnZen).
func (p Provider) OpenCodeFree(model string) bool {
	return p.IsOpenCode() && opencode.ZenFreeModel(model) && !p.openCodeGoLists(model)
}

// openCodeGoLists says p is at OpenCode Go's gateway and models.dev's
// opencode-go lists model.
func (p Provider) openCodeGoLists(model string) bool {
	if !p.atOpenCodeGo() {
		return false
	}
	_, ok := catalog.PriceOf("opencode-go", model)
	return ok
}

// atOpenCodeGo says p is at OpenCode Go's gateway, on one of its APIs.
func (p Provider) atOpenCodeGo() bool {
	return slices.ContainsFunc([]string{p.Chat, p.Responses, p.Anthropic}, func(u string) bool { return opencode.Gateway(u) == "go" })
}

// openCodeGoFree says model is one of OpenCode Go's free models on p, at
// Go's gateway: one models.dev's opencode-go prices at nothing on every
// count (beam-free, hy4-flash-free), as Go's own list gives no monthly
// usage for it. Go's windows don't count it (#7496).
func (p Provider) openCodeGoFree(model string) bool {
	if !p.atOpenCodeGo() {
		return false
	}
	pr, ok := catalog.PriceOf("opencode-go", model)
	return ok && pr.Input == 0 && pr.Output == 0 && pr.CacheRead == 0 && pr.CacheWrite == 0
}

// OpenCodeFreeURL is where a request on proto to Zen's free tier goes,
// given the URL it would go to at Zen (https://opencode.ai/zen/v1/…, or
// under /zen for Messages): where OpenCode 2 sends it, the base_url
// models.dev's v2 catalog (models.opencode.ai/experimental/v2.0/api.json,
// which 2.2.5 reads) gives every opencode model on 2026-11-01:
// /inference/openai/v1 for Chat and Responses, /inference/anthropic/v1 for
// Messages. 1.x's /inference/v1, which no OpenCode 2 request goes to, is
// moved there too. Gemini, on which Zen gives nothing free, goes under
// /inference as before. Any other URL, Go's (/zen/go) among them, is u.
func OpenCodeFreeURL(u string, proto Protocol) string {
	pu, err := url.Parse(strings.TrimSpace(u))
	if err != nil || pu.Scheme == "" || !opencode.Host(pu.Hostname()) {
		return u
	}
	rest, ok := strings.CutPrefix(pu.Path, "/zen")
	if !ok {
		rest, ok = strings.CutPrefix(pu.Path, "/inference")
	}
	under := func(dir string) bool { return rest == dir || strings.HasPrefix(rest, dir+"/") }
	if !ok || rest != "" && rest[0] != '/' || under("/go") || under("/openai") || under("/anthropic") || under("/google") || under("/systemone") {
		return u
	}
	switch proto {
	case Chat, Responses:
		pu.Path = "/inference/openai" + rest
	case Anthropic:
		pu.Path = "/inference/anthropic" + rest
	default:
		pu.Path = "/inference" + rest
	}
	return pu.String()
}

// zenFreeProbe is the Test button's smallest request, body, asked as Zen's
// free tier wants it: streamed, offering OpenCode's core tools, which say
// they aren't to be called (strict false on Chat, as OpenCode's are), with
// system, OpenCode's own system message for the model (OpenCodePrompt).
func zenFreeProbe(proto Protocol, body, system string) string {
	var m map[string]any
	if json.Unmarshal([]byte(body), &m) != nil {
		return body
	}
	var tools []any
	for _, n := range opencode.OpenCodeTools {
		var schema map[string]any
		_ = json.Unmarshal([]byte(opencode.OpenCodeToolSchemas[n]), &schema)
		switch proto {
		case Chat:
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": n, "description": opencode.OpenCodeStub, "parameters": schema, "strict": false}})
		case Responses:
			tools = append(tools, map[string]any{"type": "function", "name": n, "description": opencode.OpenCodeStub, "parameters": schema})
		default:
			tools = append(tools, map[string]any{"name": n, "description": opencode.OpenCodeStub, "input_schema": schema})
		}
	}
	m["stream"], m["tools"] = true, tools
	switch proto {
	case Chat:
		msgs, _ := m["messages"].([]any)
		m["messages"] = append([]any{map[string]any{"role": "system", "content": system}}, msgs...)
		m["stream_options"] = map[string]any{"include_usage": true}
	case Responses:
		m["instructions"] = system
	default:
		m["system"] = system
	}
	b, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return string(b)
}

// openCodeTrace is the b3 and traceparent headers OpenCode's tracer sends
// with a request in session: one trace a session, a new span each request.
func openCodeTrace(session string) (b3, traceparent string) {
	hexOf := func(n int) string {
		b := make([]byte, n)
		if _, err := rand.Read(b); err != nil {
			copy(b, randomUUID())
		}
		return hex.EncodeToString(b)
	}
	trace := hexOf(16)
	opencode.Traces.Lock()
	if e, ok := opencode.Traces.Of[session]; ok {
		opencode.Traces.Order.MoveToBack(e)
		trace = e.Value.(opencode.Kept).Id
	} else {
		if opencode.Traces.Order.Len() >= opencode.Keep {
			oldest := opencode.Traces.Order.Front()
			opencode.Traces.Order.Remove(oldest)
			delete(opencode.Traces.Of, oldest.Value.(opencode.Kept).Seed)
		}
		opencode.Traces.Of[session] = opencode.Traces.Order.PushBack(opencode.Kept{Seed: session, Id: trace})
	}
	opencode.Traces.Unlock()
	span := hexOf(8)
	return trace + "-" + span + "-1-" + hexOf(8), "00-" + trace + "-" + span + "-01"
}

// openCodeNewID is an id as OpenCode makes one (packages/schema/src/
// identifier.ts): prefix_, 12 hex digits of the time in milliseconds times
// 0x1000 plus a count of the ids made in that millisecond (bit-inverted
// for a session, so the newest sorts first), then 14 random opencode.Base62 ones.
func openCodeNewID(prefix string, descending bool, now time.Time) string {
	ms := now.UnixMilli()
	opencode.IDs.Lock()
	if ms != opencode.IDs.Last {
		opencode.IDs.Last, opencode.IDs.Counter = ms, 0
	}
	opencode.IDs.Counter++
	current := uint64(ms)*0x1000 + uint64(opencode.IDs.Counter)
	opencode.IDs.Unlock()
	if descending {
		current = ^current
	}
	var b [14]byte
	if _, err := rand.Read(b[:]); err != nil {
		copy(b[:], randomUUID())
	}
	id := []byte(fmt.Sprintf("%s_%012x", prefix, current&0xffffffffffff))
	for _, c := range b {
		id = append(id, opencode.Base62[int(c)%len(opencode.Base62)])
	}
	return string(id)
}

// openCodeSession is the session id sent for the conversation seed names:
// seed itself when it is one OpenCode could have made, else one made the
// first time seed is seen and kept for its next turns (the last
// opencode.Keep conversations' are kept), or a new one when there is no
// seed.
func openCodeSession(seed string) string {
	if opencode.RealSession(seed) {
		return seed
	}
	if seed == "" {
		return openCodeNewID("ses", true, time.Now())
	}
	id := openCodeNewID("ses", true, time.Now()) // made first: it takes the lock
	opencode.IDs.Lock()
	defer opencode.IDs.Unlock()
	if e, ok := opencode.IDs.Sessions[seed]; ok {
		opencode.IDs.Order.MoveToBack(e)
		return e.Value.(opencode.Kept).Id
	}
	if opencode.IDs.Order.Len() >= opencode.Keep {
		oldest := opencode.IDs.Order.Front()
		opencode.IDs.Order.Remove(oldest)
		delete(opencode.IDs.Sessions, oldest.Value.(opencode.Kept).Seed)
	}
	opencode.IDs.Sessions[seed] = opencode.IDs.Order.PushBack(opencode.Kept{Seed: seed, Id: id})
	return id
}
