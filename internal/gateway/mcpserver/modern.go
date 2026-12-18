package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"
)

// MCP 2026-07-28 has no initialize: every request carries its protocol
// version and the client's capabilities in _meta (and, over HTTP, its
// version, method and name in headers too), server/discover stands for
// the handshake, there are no sessions, a long-lived subscriptions/listen
// stands for the GET stream, and a server asks its client for input in a
// result (input_required) rather than in a request of its own. magpie's
// own servers speak it beside the versions with initialize
// (SearchVersions): a request whose _meta names a version is served
// statelessly at it, an initialize as before (spec basic/versioning.mdx,
// "Dual-era").

// ModernVersions are the versions with no initialize the servers speak.
var ModernVersions = []string{"2026-07-28"}

// The _meta keys of the versions with no initialize.
const (
	MetaVersion        = "io.modelcontextprotocol/protocolVersion"
	MetaClientCaps     = "io.modelcontextprotocol/clientCapabilities"
	MetaClientInfo     = "io.modelcontextprotocol/clientInfo"
	MetaLogLevel       = "io.modelcontextprotocol/logLevel"
	MetaServerInfo     = "io.modelcontextprotocol/serverInfo"
	MetaSubscriptionID = "io.modelcontextprotocol/subscriptionId"
)

// The errors of the versions with no initialize (spec basic/index.mdx).
const (
	CodeHeaderMismatch     = -32020
	CodeMissingCapability  = -32021
	CodeUnsupportedVersion = -32022
)

// ListTTL is how long a client may keep a list it was given (ttlMs): a
// change within it is told on subscriptions/listen.
const ListTTL = time.Minute

// Modern is a request of a version with no initialize, as its _meta says.
type Modern struct {
	Version string
	// Caps are the client's capabilities, by name
	Caps     map[string]json.RawMessage
	LogLevel string
}

// Declared is whether the client declared the capability called name.
func (md *Modern) Declared(name string) bool {
	v, ok := md.Caps[name]
	return ok && string(v) != "null"
}

type modernKey struct{}

// WithModern is ctx for a request of a version with no initialize.
func WithModern(ctx context.Context, md *Modern) context.Context {
	return context.WithValue(ctx, modernKey{}, md)
}

// ModernOf is the request ctx is of, nil for one of a version with
// initialize.
func ModernOf(ctx context.Context) *Modern {
	md, _ := ctx.Value(modernKey{}).(*Modern)
	return md
}

// IsModern is whether m, POSTed in r, is a message of a version with no
// initialize: one whose _meta names a protocol version, one of the
// methods only those versions have, or one whose MCP-Protocol-Version
// header names one of them.
func IsModern(r *http.Request, m Message) bool {
	if m.Method == "server/discover" || m.Method == "subscriptions/listen" {
		return true
	}
	if v := r.Header.Get("MCP-Protocol-Version"); v != "" && v >= ModernVersions[0] {
		return true
	}
	var p struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	json.Unmarshal(m.Params, &p)
	_, ok := p.Meta[MetaVersion]
	return ok
}

// ModernError is an error of the versions with no initialize, with the
// HTTP status it is answered with.
type ModernError struct {
	Status int
	Err    map[string]any
}

func modernErr(status, code int, msg string, data any) *ModernError {
	e := map[string]any{"code": code, "message": msg}
	if data != nil {
		e["data"] = data
	}
	return &ModernError{Status: status, Err: e}
}

// CheckModern reads m, a request POSTed in r, as a request of a version
// with no initialize: its _meta, held against the headers that mirror it
// (spec basic/transports/streamable-http.mdx, "Server Validation"). The
// error is what it is refused with.
func CheckModern(r *http.Request, m Message) (*Modern, *ModernError) {
	var p struct {
		Name *string                    `json:"name"`
		URI  *string                    `json:"uri"`
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	if len(m.Params) > 0 && json.Unmarshal(m.Params, &p) != nil {
		return nil, modernErr(http.StatusBadRequest, -32602, "invalid params: they aren't an object", nil)
	}
	var v string
	json.Unmarshal(p.Meta[MetaVersion], &v)
	if v == "" {
		return nil, modernErr(http.StatusBadRequest, -32602, "invalid params: _meta has no "+MetaVersion, nil)
	}
	if !slices.Contains(ModernVersions, v) {
		return nil, modernErr(http.StatusBadRequest, CodeUnsupportedVersion, "unsupported protocol version", map[string]any{"supported": append(slices.Clone(ModernVersions), SearchVersions...), "requested": v})
	}
	if h := r.Header.Get("MCP-Protocol-Version"); h != v {
		return nil, modernErr(http.StatusBadRequest, CodeHeaderMismatch, "header mismatch: MCP-Protocol-Version "+quoted(h)+" isn't _meta's "+quoted(v), nil)
	}
	if h := r.Header.Get("Mcp-Method"); h != m.Method {
		return nil, modernErr(http.StatusBadRequest, CodeHeaderMismatch, "header mismatch: Mcp-Method "+quoted(h)+" isn't the method "+quoted(m.Method), nil)
	}
	var name *string
	switch m.Method {
	case "tools/call", "prompts/get":
		name = p.Name
	case "resources/read":
		name = p.URI
	}
	if name != nil {
		h, ok := headerValue(r.Header.Get("Mcp-Name"))
		if !ok || h != *name {
			return nil, modernErr(http.StatusBadRequest, CodeHeaderMismatch, "header mismatch: Mcp-Name "+quoted(r.Header.Get("Mcp-Name"))+" isn't "+quoted(*name), nil)
		}
	}
	caps, ok := p.Meta[MetaClientCaps]
	if !ok {
		return nil, modernErr(http.StatusBadRequest, -32602, "invalid params: _meta has no "+MetaClientCaps, nil)
	}
	md := &Modern{Version: v}
	if json.Unmarshal(caps, &md.Caps) != nil {
		return nil, modernErr(http.StatusBadRequest, -32602, "invalid params: "+MetaClientCaps+" isn't an object", nil)
	}
	json.Unmarshal(p.Meta[MetaLogLevel], &md.LogLevel)
	return md, nil
}

func quoted(s string) string { return "\"" + s + "\"" }

// headerValue is a header's value as the body has it: a value in the
// Base64 sentinel (=?base64?…?=) decoded; false when it can't be.
func headerValue(h string) (string, bool) {
	enc, ok := strings.CutPrefix(h, "=?base64?")
	if !ok || !strings.HasSuffix(enc, "?=") {
		return h, true
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(enc, "?="))
	return string(b), err == nil
}

// Complete is result, a result of the server's, as the versions with no
// initialize answer it: resultType complete (unless it is another), the
// server's name in _meta, and a list's caching hints (spec
// server/utilities/caching.mdx): private, as each list is cut to the
// caller's key.
func Complete(result any, method string, serverInfo map[string]any) any {
	var m map[string]any
	switch v := result.(type) {
	case map[string]any:
		m = make(map[string]any, len(v)+3)
		for k, x := range v {
			m[k] = x
		}
	default:
		b, err := json.Marshal(result)
		if err != nil || json.Unmarshal(b, &m) != nil || m == nil {
			return result
		}
	}
	if _, ok := m["resultType"]; !ok {
		m["resultType"] = "complete"
	}
	if m["resultType"] != "complete" {
		return m
	}
	meta := map[string]any{}
	if old, ok := m["_meta"].(map[string]any); ok {
		for k, x := range old {
			meta[k] = x
		}
	}
	if serverInfo != nil {
		meta[MetaServerInfo] = serverInfo
	}
	if len(meta) > 0 {
		m["_meta"] = meta
	}
	switch method {
	case "server/discover", "tools/list", "prompts/list", "resources/list", "resources/templates/list", "resources/read":
		m["ttlMs"] = ListTTL.Milliseconds()
		m["cacheScope"] = "private"
	}
	return m
}
