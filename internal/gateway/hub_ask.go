package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// A server behind the router may ask its client something while it runs
// a call: elicitation/create, a question for the user (a confirmation, a
// form), as Claude Code shows in a dialog of its own (#6137, bolin12). The
// router asks the agent of the call the same, on that call's own event
// stream (mcpserver.AskClient), and hands the server the agent's answer: when the
// agent declared elicitation at initialize, and takes an event stream
// back for its POST. Any other agent's server is answered as before, that
// the method isn't offered. The question's message starts with the
// server's name, as the agent sees the router's, magpie, asking. The
// call's wait (hubWait) stops while the user is asked, and starts again
// once they answer.
//
// An agent of a version with no initialize declares elicitation in each
// request's _meta, and is asked in the call's result instead
// (input_required, mcp_modern.go): the call goes on when it sends the call
// again with the answer.
//
// sampling/createMessage and roots/list aren't asked on: a server the
// router runs once for every agent is told of one set of capabilities at
// its initialize, so a server that samples, or reads its roots, whenever
// its client offers it would do so for every agent, most of which can't
// answer, and one agent's roots would stand for every agent's. A server
// that needs them is kept direct (HubDirect).

// hubSessionKey is hubLevelKey with the session initialize was just
// given, which the client sends from its next request on.
func hubSessionKey(r *http.Request, agent string) string {
	if k := hubLevelKey(r, agent); k != "" {
		return k
	}
	if x, _ := r.Context().Value(mcpserver.ExchangeKey{}).(*mcpserver.Exchange); x != nil {
		if sid := boundedSession(x.W.Header().Get("Mcp-Session-Id")); sid != "" {
			return agent + "\x00" + sid
		}
	}
	return ""
}

// hubMet keeps what the client initializing in r declares it answers.
func hubMet(r *http.Request, agent string, params json.RawMessage) {
	var p struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	json.Unmarshal(params, &p)
	k := hubSessionKey(r, agent)
	if k == "" {
		return
	}
	caps := map[string]bool{}
	if v, ok := p.Capabilities["elicitation"]; ok && string(v) != "null" {
		caps["elicitation/create"] = true
	}
	mcpserver.HubAsks.Lock()
	defer mcpserver.HubAsks.Unlock()
	if _, had := mcpserver.HubAsks.M[k]; !had && len(mcpserver.HubAsks.M) >= mcpserver.HubLevelsMost {
		for old := range mcpserver.HubAsks.M {
			delete(mcpserver.HubAsks.M, old)
			break
		}
	}
	mcpserver.HubAsks.M[k] = caps
}

// hubDeclared is whether the session r is of declared it answers method.
func hubDeclared(r *http.Request, agent, method string) bool {
	k := hubLevelKey(r, agent)
	if k == "" {
		return false
	}
	mcpserver.HubAsks.Lock()
	defer mcpserver.HubAsks.Unlock()
	return mcpserver.HubAsks.M[k][method]
}

// hubAsker is the HubAsk of the call r is, run by server, whose wait is
// held while the agent is asked; nil when the agent can't be asked.
// hubAnswers is whether the call's client takes an event stream back and
// said at initialize that it answers some question a server may ask.
func hubAnswers(r *http.Request, agent string) bool {
	if md := mcpserver.ModernOf(r.Context()); md != nil {
		return md.Declared("elicitation") && mrtrOf(r.Context()) != nil
	}
	x, _ := r.Context().Value(mcpserver.ExchangeKey{}).(*mcpserver.Exchange)
	return x != nil && x.CanStream && slices.ContainsFunc(mcpserver.HubAsked, func(m string) bool { return hubDeclared(r, agent, m) })
}

func hubAsker(r *http.Request, agent, server string, w *mcpserver.HubWaitTimer) mcpserver.HubAsk {
	named := func(params json.RawMessage) map[string]json.RawMessage {
		p := map[string]json.RawMessage{}
		if json.Unmarshal(params, &p) != nil {
			p = map[string]json.RawMessage{}
		}
		var msg string
		if json.Unmarshal(p["message"], &msg) == nil && server != "" && !strings.HasPrefix(msg, server+": ") {
			p["message"], _ = json.Marshal(server + ": " + msg)
		}
		return p
	}
	if md := mcpserver.ModernOf(r.Context()); md != nil {
		c := mrtrOf(r.Context())
		if c == nil || w == nil || !md.Declared("elicitation") {
			return nil
		}
		return func(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, json.RawMessage, error) {
			if method != "elicitation/create" {
				return nil, nil, errors.New("the agent wasn't asked whether it answers it")
			}
			b, _ := json.Marshal(named(params))
			w.Hold()
			defer w.Again()
			res, err := c.ask(ctx, method, b)
			return res, nil, err
		}
	}
	x, _ := r.Context().Value(mcpserver.ExchangeKey{}).(*mcpserver.Exchange)
	if x == nil || !x.CanStream {
		return nil
	}
	return func(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, json.RawMessage, error) {
		if w == nil || !hubDeclared(r, agent, method) {
			return nil, nil, errors.New("the agent didn't say at initialize that it answers it")
		}
		p := named(params)
		w.Hold()
		defer w.Again()
		m, err := mcpserver.AskClient(ctx, method, p, mcpserver.HubAskWait)
		if err != nil {
			return nil, nil, err
		}
		return m.Result, m.Error, nil
	}
}
