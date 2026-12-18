package gateway

import (
	"encoding/json"
	"net/http"
	"slices"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// A tool call through the router can take a while, and the server behind
// it may say how far along it is (notifications/progress) or log what it
// does (notifications/message) while it runs (uratmangun2 on X, #7920).
// An agent that asked for progress on its call (_meta.progressToken), or
// set a log level for its session (logging/setLevel), and takes an event
// stream back for its POST, is told them on that call's stream, before its
// result: the library hands each one to the call's HubNote, a mcpserver.HubRelay.
// An agent that did neither, or takes JSON only, gets its result as before.

func hubLevelKey(r *http.Request, agent string) string {
	sid := boundedSession(r.Header.Get("Mcp-Session-Id"))
	if sid == "" {
		return ""
	}
	return agent + "\x00" + sid
}

// hubSetLevel answers logging/setLevel: the level kept for the session r
// is of. A client with no session is answered too, and told every level.
func hubSetLevel(r *http.Request, agent string, params json.RawMessage) (any, map[string]any) {
	var p struct {
		Level string `json:"level"`
	}
	json.Unmarshal(params, &p)
	i := slices.Index(mcpserver.HubLogLevels, p.Level)
	if i < 0 {
		return nil, map[string]any{"code": -32602, "message": "invalid params: level is one of debug, info, notice, warning, error, critical, alert, emergency"}
	}
	if k := hubLevelKey(r, agent); k != "" {
		mcpserver.HubLevels.Lock()
		if _, had := mcpserver.HubLevels.M[k]; !had && len(mcpserver.HubLevels.M) >= mcpserver.HubLevelsMost {
			for old := range mcpserver.HubLevels.M {
				delete(mcpserver.HubLevels.M, old)
				break
			}
		}
		mcpserver.HubLevels.M[k] = i
		mcpserver.HubLevels.Unlock()
	}
	return map[string]any{}, nil
}

// hubLevelOf is the level the session r is of set, and whether it set one.
func hubLevelOf(r *http.Request, agent string) (int, bool) {
	// a request of a version with no initialize says its own
	if md := mcpserver.ModernOf(r.Context()); md != nil {
		i := slices.Index(mcpserver.HubLogLevels, md.LogLevel)
		return i, i >= 0
	}
	k := hubLevelKey(r, agent)
	if k == "" {
		return 0, false
	}
	mcpserver.HubLevels.Lock()
	defer mcpserver.HubLevels.Unlock()
	i, ok := mcpserver.HubLevels.M[k]
	return i, ok
}

// newHubRelay is the relay of the tools/call r is, when its agent asked for
// progress (token) or set a log level, and takes an event stream back;
// nil when it can't be told anything. progress false relays log lines
// only: run_code runs several tools under one call, and one token's
// progress must only grow.
func newHubRelay(r *http.Request, agent string, token json.RawMessage, progress bool) *mcpserver.HubRelay {
	x, _ := r.Context().Value(mcpserver.ExchangeKey{}).(*mcpserver.Exchange)
	if x == nil || !x.CanStream {
		return nil
	}
	token = mcpserver.HubProgressToken(token)
	level, set := hubLevelOf(r, agent)
	if token == nil && !set {
		return nil
	}
	if !progress {
		token = nil
	}
	h := &mcpserver.HubRelay{X: x, Token: token, Progress: progress && token != nil, Level: level, Q: make(chan any, mcpserver.HubRelayQueue), Done: make(chan struct{})}
	go func() {
		defer close(h.Done)
		for m := range h.Q {
			h.X.Send(m)
		}
	}()
	return h
}

// withHubRelay is r carrying the relay of its call, and the end of it; r
// as it is, and an end that does nothing, when the call is told nothing.
func withHubRelay(r *http.Request, agent string, token json.RawMessage, progress bool) (*http.Request, func()) {
	h := newHubRelay(r, agent, token, progress)
	if h == nil {
		return r, func() {}
	}
	return r.WithContext(mcpserver.WithHubNote(r.Context(), h.Note, h.Progress)), h.End
}
