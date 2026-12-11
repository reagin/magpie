package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
)

// MCPCalledMethod is the JSON-RPC method the Magpie Image server an agent
// runs tells the gateway's image MCP server of a tool call it answered:
// MCPCalled, as params. It is answered with an empty result.
const MCPCalledMethod = "magpie/toolCalled"

// MCPCalled is one tool call the Magpie Image server answered.
type MCPCalled struct {
	Tool string `json:"tool"`
	// Millis is how long the call took, to its answer
	Millis int64 `json:"ms"`
	// Model is what the gateway's answer named the model by: provider/model
	Model string `json:"model,omitempty"`
	// Error is what a failed call said
	Error string `json:"error,omitempty"`
}

// ImageServerName is what the request log names both image servers by.
const ImageServerName = "magpie-image"

// UseKey holds a tool call's *Use in its request's context.
type UseKey struct{}

// Use is what one tool call was: its server, and the provider and
// model of the last gateway request it made (appendUsage), which may run
// after the call has answered (an image still drawing).
type Use struct {
	Mu                             sync.Mutex
	agent, Server, provider, model string
	// tool is the tool that ran, when the call named another: the hub's
	// call_tool runs the tool it names
	Tool string
}

func UseOf(ctx context.Context) *Use {
	u, _ := ctx.Value(UseKey{}).(*Use)
	return u
}

// Used is that the call's request went to provider's model.
func (u *Use) Used(provider, model string) {
	if u == nil || provider == "" {
		return
	}
	u.Mu.Lock()
	u.provider, u.model = provider, model
	u.Mu.Unlock()
}

// UsedRef is used with the provider/model an answer names the model by.
func (u *Use) UsedRef(ref string) {
	if p, m, ok := strings.Cut(ref, "/"); ok {
		u.Used(p, m)
	}
}

// From is that the call was of what o, an earlier call's, used: a
// generation_result's, of the generate call that started the job.
func (u *Use) From(o *Use) {
	if u == nil || o == nil || u == o {
		return
	}
	o.Mu.Lock()
	p, m := o.provider, o.model
	o.Mu.Unlock()
	u.Used(p, m)
}

// On names the server the call went to, for the hub's, whose tools are
// of the servers in the Library.
func (u *Use) On(server string) {
	if u == nil || server == "" {
		return
	}
	u.Mu.Lock()
	u.Server = server
	u.Mu.Unlock()
}

// As names the agent the call was for, for the hub's, mounted per agent.
func (u *Use) As(agent string) {
	if u == nil || agent == "" {
		return
	}
	u.Mu.Lock()
	u.agent = agent
	u.Mu.Unlock()
}

// Named names the tool that ran, for the hub's call_tool.
func (u *Use) Named(tool string) {
	if u == nil || tool == "" {
		return
	}
	u.Mu.Lock()
	u.Tool = tool
	u.Mu.Unlock()
}

func (u *Use) Get() (agent, server, provider, model string) {
	u.Mu.Lock()
	defer u.Mu.Unlock()
	return u.agent, u.Server, u.provider, u.model
}

// Failure is what a failed call said: its JSON-RPC error's message, or
// the text of a result that is an error; "" for one that worked.
func Failure(result any, rpcErr map[string]any) string {
	if rpcErr != nil {
		if s, _ := rpcErr["message"].(string); s != "" {
			return s
		}
		return "failed"
	}
	var res struct {
		IsError bool `json:"isError"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	switch v := result.(type) {
	case map[string]any:
		if e, _ := v["isError"].(bool); !e {
			return ""
		}
	case nil:
		return ""
	}
	b, err := json.Marshal(result)
	if err != nil || json.Unmarshal(b, &res) != nil || !res.IsError {
		return ""
	}
	for _, c := range res.Content {
		if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
			return c.Text
		}
	}
	return "failed"
}
