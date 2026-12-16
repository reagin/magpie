package gateway

import (
	"context"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/antigravity"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

var claudeClones = []claude.Clone{{
	Agent: "omp",
	Lines: []string{
		// omp 19's system prompt (pi-coding-agent 19.1.1)
		"you are omp's trusted coding assistant.",
		// omp 18's (18.15.0, 18.20.0), the line antigravity_cloak.go knows
		antigravity.RFCLine,
	},
}}

// cloneOf is the clone r is a request of: the one its body named
// (withClone), else the one its session was known as. "" for anything
// else, Claude Code's own requests among them.
func cloneOf(r *http.Request) string {
	if a, ok := r.Context().Value(claude.CloneCtx{}).(string); ok {
		return a
	}
	if !fromClaudeCode(r.Header) {
		return ""
	}
	id := sessionOf(r.Header)
	if id == "" {
		return ""
	}
	claude.CloneSessions.Lock()
	defer claude.CloneSessions.Unlock()
	return claude.CloneSessions.M[id]
}

// cloneByPrompt is the clone whose own words begin one of body's system
// blocks, "" when none's do.
func cloneByPrompt(body []byte) string {
	sys := fastjson.TopGet(body, "system")
	var texts []string
	switch {
	case sys.Type == gjson.String:
		texts = []string{sys.Str}
	case sys.IsArray():
		for _, b := range sys.Array() {
			texts = append(texts, b.Get("text").Str)
		}
	}
	for _, t := range texts {
		t = strings.ToLower(strings.TrimSpace(t))
		for _, c := range claudeClones {
			for _, l := range c.Lines {
				if strings.HasPrefix(t, l) {
					return c.Agent
				}
			}
		}
	}
	return ""
}

// withClone is r named as the Claude Code clone its body shows it to be:
// on its context for agentOf, in the caller it is recorded as
// (callerOf), and its session remembered. r as it came when it is not
// one, when its key or address names its agent already, or when another
// magpie passed it on (which named it).
func withClone(r *http.Request, from provider.Protocol, body []byte) *http.Request {
	if from != provider.Anthropic || !fromClaudeCode(r.Header) {
		return r
	}
	c := callerOf(r)
	// named by its User-Agent alone: not by a key, an address, Claude
	// Desktop's or Claude Science's marks, or another magpie
	if c.agent != usage.AgentOf(r.Header.Get("User-Agent")) || c.via != "" || pathAgent(r) != "" {
		return r
	}
	if id, ok := keyNamed(r); ok && id != "" {
		return r
	}
	agent := cloneByPrompt(body)
	if agent == "" {
		return r
	}
	if id := sessionOf(r.Header); id != "" {
		claude.CloneSessions.Lock()
		if _, ok := claude.CloneSessions.M[id]; !ok && len(claude.CloneSessions.M) >= claude.CloneSessionsMax {
			for k := range claude.CloneSessions.M {
				delete(claude.CloneSessions.M, k)
				break
			}
		}
		claude.CloneSessions.M[id] = agent
		claude.CloneSessions.Unlock()
	}
	c.agent = agent
	ctx := context.WithValue(r.Context(), claude.CloneCtx{}, agent)
	return r.WithContext(context.WithValue(ctx, callerCtx{}, c))
}
