package mcpserver

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
)

// MCP's JSON-RPC as magpie's servers speak it: the message, the
// versions, a tool's result, and reading a request's body.

// SearchVersions are the MCP versions the server speaks, newest first:
// a client asking for one of them is answered in it, any other in the first.
var SearchVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	// a client's answer to a request of the server's (askClient)
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

// Version is the MCP version an initialize is answered in: the one it
// asks for when the server speaks it, else the newest.
func Version(m Message) string {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	json.Unmarshal(m.Params, &p)
	if slices.Contains(SearchVersions, p.ProtocolVersion) {
		return p.ProtocolVersion
	}
	return SearchVersions[0]
}

func ToolResult(text string, isError bool) map[string]any {
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": isError}
}

// Rejected is a call's input its tool turns away: an argument missing or
// out of range, a file or URL it can't take, a model it may not use, a
// tool or an upload that isn't there. The agent mends it by changing its
// call; nothing of magpie's, its settings' or an upstream's failed, so
// the request log counts it apart from a failure (Failure). A tool's
// other errors (SearchError) are failures: a model that is off or not
// set up, a key's limit, an upstream that didn't answer.
type Rejected string

func (e Rejected) Error() string { return string(e) }

// RejectedMeta is the key of a tool result's _meta that marks the call's
// input as turned away (Rejected), for the request log and the client.
const RejectedMeta = "usemagpie.ai/rejected"

// ErrorResult is the result of a call that ended in err, marked
// RejectedMeta when err is Rejected.
func ErrorResult(err error) map[string]any {
	res := ToolResult(err.Error(), true)
	if errors.As(err, new(Rejected)) {
		WithMeta(res, RejectedMeta, true)
	}
	return res
}

// Reject is the result of a call whose input is turned away for why.
func Reject(why string) map[string]any { return ErrorResult(Rejected(why)) }

// RejectsInput is whether a JSON-RPC error is of the call's input: params
// that don't parse or name no tool there is (-32602), a method there is
// not (-32601).
func RejectsInput(rpcErr map[string]any) bool {
	var code int
	switch c := rpcErr["code"].(type) {
	case int:
		code = c
	case float64:
		code = int(c)
	case json.Number:
		n, _ := c.Int64()
		code = int(n)
	}
	return code == -32602 || code == -32601
}

// ReadBody reads a request body of at most limit bytes, answering 413
// for a longer one. A LimitReader alone ends at the limit as if the body
// had, so a valid message padded past it was read as its prefix and run
// (#1766); one byte more tells a body that ended from one that was cut.
func ReadBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, bool) {
	if r.Body == nil {
		return nil, true
	}
	tooLarge := func() ([]byte, bool) {
		w.Header().Set("Connection", "close")
		http.Error(w, "the request body is longer than this server takes", http.StatusRequestEntityTooLarge)
		return nil, false
	}
	if r.ContentLength > limit {
		return tooLarge()
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return nil, false
	}
	if int64(len(body)) > limit {
		return tooLarge()
	}
	return body, true
}
