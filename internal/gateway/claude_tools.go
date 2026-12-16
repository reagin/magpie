package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/backend"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage/budget"
)

// bridgeSearchTimeout bounds a bridge run's magpie web_search call:
// modelSearch sets its own sideDeadline (searchTimeout per try,
// searchWaitMost total), so this matches searchWaitMost instead of
// cutting slower searchers off at 55s.
var bridgeSearchTimeout = searchWaitMost

func (b *subscriptionBridge) mcpCall(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	b.mu.Lock()
	run := b.runs[token]
	b.mu.Unlock()
	if run == nil {
		http.Error(w, "unknown or expired Claude run", http.StatusNotFound)
		return
	}
	body, status, err := readBoundedRequestBody(w, r, requestLimits{body: 16 << 20})
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	var call struct {
		ToolCallID string          `json:"tool_call_id"`
		Name       string          `json:"name"`
		Arguments  json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(body, &call) != nil || call.ToolCallID == "" {
		http.Error(w, "invalid tool call", http.StatusBadRequest)
		return
	}
	if call.Name == claude.WaitTool && run.patience > 0 {
		run.await(w, r, call.Arguments)
		return
	}
	run.mu.Lock()
	call.Name = claude.DeclaredName(run.names, call.Name)
	search, searchName, answerName := run.search, run.searchName, run.answerName
	fetch, ownFetch, fetchFor := run.fetch, run.fetchNames[call.Name], run.fetchFor
	advice, asker := run.advice, run.asker
	run.mu.Unlock()
	if answerName != "" && call.Name == answerName {
		run.answer(w, call.Arguments)
		return
	}
	if advice != nil && call.Name == advisorTool {
		run.mu.Lock()
		run.advised++
		q, n, who, in := run.adviceReq, run.advised, run.asker, run.askerSession
		said := []ir.Part{{Kind: ir.Text, Text: strings.Join(run.adviceSaid, "")}}
		run.mu.Unlock()
		// asked as the client's request, held to its key, not as this call
		// from the run's own Claude Code, which carries none
		base := context.WithValue(access.WithIdentity(r.Context(), who), adviseForKey{}, in)
		ctx, cancel := sideDeadline(base, "advisor", claude.BridgeAdvisorTimeout, claude.BridgeAdvisorWaitMost)
		defer cancel()
		defer context.AfterFunc(run.sideCalls(), cancel)()
		res, ev := advice(ctx, q, said, ir.Part{Kind: ir.ToolCall, ID: call.ToolCallID, Name: advisorTool}, n)
		run.emit(ev)
		writeJSON(w, 200, claude.MCPToolResult{Content: []map[string]any{{"type": "text", "text": res.Text}}, IsError: res.IsError})
		return
	}
	if search != nil && call.Name == searchName {
		var a struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(call.Arguments, &a)
		// asked as the client's request, its key's limits holding the
		// searcher's spend; modelSearch sets its own sideDeadline too
		ctx, cancel := sideDeadline(access.WithIdentity(r.Context(), asker), "search", searchTimeout, bridgeSearchTimeout)
		defer cancel()
		defer context.AfterFunc(run.sideCalls(), cancel)()
		found, hits, err := search(ctx, a.Query)
		if err != nil {
			writeJSON(w, 200, claude.MCPToolResult{Content: []map[string]any{{"type": "text", "text": "search failed: " + err.Error()}}, IsError: true})
			return
		}
		run.emit(ir.Event{Kind: ir.KSearch, Text: a.Query, Hits: hits})
		writeJSON(w, 200, claude.MCPToolResult{Content: []map[string]any{{"type": "text", "text": found}}})
		return
	}
	if ownFetch {
		if fetch == nil || !settings.Shared().SearchFetch {
			writeJSON(w, 200, claude.MCPToolResult{Content: []map[string]any{{"type": "text", "text": "web_fetch isn't available for this turn."}}, IsError: true})
			return
		}
		var a fetchArgs
		_ = json.Unmarshal(call.Arguments, &a)
		// readPage uses at most 20s for PageReader + 30s for fetchPage = 50s
		ctx, cancel := context.WithTimeout(access.WithIdentity(r.Context(), asker), 55*time.Second)
		defer cancel()
		defer context.AfterFunc(run.sideCalls(), cancel)()
		got, err := fetch(ctx, asker, fetchFor, a)
		// the client is shown the page read, as Anthropic's web_fetch
		// shows it, or that it couldn't be (search_fetch_card.go)
		run.emit(fetchCardEvent(a, got, err))
		if err != nil {
			msg := err.Error()
			var refused *budget.Refusal
			if errors.As(err, &refused) {
				log.Printf("claude: web_fetch refused: %v", refused)
				msg = "web_fetch isn't available for this turn."
			}
			writeJSON(w, 200, claude.MCPToolResult{Content: []map[string]any{{"type": "text", "text": msg}}, IsError: true})
			return
		}
		writeJSON(w, 200, claude.MCPToolResult{Content: []map[string]any{{"type": "text", "text": got}}})
		return
	}
	run.mu.Lock()
	refused := run.allowed != nil && !run.allowed[call.Name]
	run.mu.Unlock()
	if refused {
		// the client chose no tool for this turn: the call is answered
		// here, and Claude Code goes on to answer in words
		writeJSON(w, 200, claude.MCPToolResult{Content: []map[string]any{{"type": "text", "text": "No tool can be used for this reply. Answer without tools."}}, IsError: true})
		return
	}
	waiter := make(chan claude.MCPToolResult, 1)
	run.mu.Lock()
	if result, ok := run.early[call.ToolCallID]; ok {
		delete(run.early, call.ToolCallID)
		run.mu.Unlock()
		writeJSON(w, 200, result)
		return
	}
	run.pending[call.ToolCallID] = waiter
	onCall := run.onCall
	run.mu.Unlock()
	b.mu.Lock()
	b.calls[call.ToolCallID] = run
	b.mu.Unlock()
	if onCall != nil {
		onCall(call.ToolCallID, call.Name, call.Arguments)
	}
	var expire <-chan time.Time
	if run.patience > 0 {
		t := time.NewTimer(run.patience)
		defer t.Stop()
		expire = t.C
	}
	select {
	case result, ok := <-waiter:
		if !ok {
			http.Error(w, "the agent's run ended", http.StatusGone)
			return
		}
		writeJSON(w, 200, result)
	case <-expire:
		run.mu.Lock()
		run.late[call.ToolCallID] = waiter
		run.mu.Unlock()
		writeJSON(w, 200, claude.StillRunning(call.ToolCallID, call.Name))
	case <-r.Context().Done():
		return
	}
}

// await answers claude.WaitTool: the late result once it is in, or that the call
// is still running.
func (r *subscriptionRun) await(w http.ResponseWriter, req *http.Request, args json.RawMessage) {
	var a struct {
		Call string `json:"call"`
	}
	_ = json.Unmarshal(args, &a)
	r.mu.Lock()
	ch := r.late[a.Call]
	r.mu.Unlock()
	if ch == nil {
		writeJSON(w, 200, claude.MCPToolResult{IsError: true, Content: []map[string]any{{"type": "text", "text": fmt.Sprintf("No tool call %q is running.", a.Call)}}})
		return
	}
	t := time.NewTimer(r.patience)
	defer t.Stop()
	select {
	case result, ok := <-ch:
		r.mu.Lock()
		delete(r.late, a.Call)
		r.mu.Unlock()
		if !ok {
			http.Error(w, "the agent's run ended", http.StatusGone)
			return
		}
		writeJSON(w, 200, result)
	case <-t.C:
		writeJSON(w, 200, claude.StillRunning(a.Call, ""))
	case <-req.Context().Done():
	}
}

// bridgeTools are the caller's tools as the MCP helper offers them, less
// those a named tool_choice rules out. A choice of none keeps them all:
// Anthropic caches a prompt as its tools, then its system prompt, then
// its messages, so a turn told none of them is a prefix the cache has
// never seen, and was written to it whole, its tools and system prompt
// too (bbfatx on X: a title or a summary asked with tool_choice none, of
// a long conversation). The turn may call none of them (allowedTools).
// Each schema is folded to an object root (wire.ObjectSchema), as a Messages
// request magpie builds is: Claude Code leaves out an MCP tool whose
// inputSchema has a oneOf, anyOf or allOf at its root, which Anthropic's
// API refuses, so Codex desktop's browser tool mcp__cua_repl__js, a oneOf
// of objects, never reached the model (Lee931018 on X).
func bridgeTools(req *Request) []backend.Tool {
	tools := make([]backend.Tool, 0, len(req.Tools))
	for _, t := range req.Tools {
		if strings.HasPrefix(req.ToolChoice, "name:") && t.Name != strings.TrimPrefix(req.ToolChoice, "name:") {
			continue
		}
		schema := t.Schema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		schema = wire.ObjectSchema(schema)
		tools = append(tools, backend.Tool{Name: claude.BridgeToolName(t.Name), Description: t.Description, InputSchema: schema})
	}
	return tools
}

// allowedTools is the client's tools a turn of req may call, nil for all
// it offers (subscriptionRun.allowed): none for a text-only compaction or
// when the client chose none.
func allowedTools(req *Request) map[string]bool {
	if req.ToolChoice == "none" || compactsInWords(req) {
		return map[string]bool{}
	}
	return nil
}
