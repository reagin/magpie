package mcpserver

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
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

// Rejected is a call turned away for what the caller asked: an argument
// missing, malformed or out of range, a file or URL the tool can't take, a
// model it may not use, a tool or an upload that isn't there, a tool the
// calling gateway key may not use. The agent mends it by changing its
// call; nothing of magpie's, its settings' or an upstream's failed, so the
// request log counts it apart from a failure (Failure). A tool's other
// errors (SearchError) are failures: a model that is off or not set up,
// an upstream that failed or didn't answer.
//
// As MCP has it (SEP-1303, 2025-11-25), a call's arguments that its tool
// can't take are a tool execution error, a result with isError, which the
// model reads and mends; a request that names no tool there is, or isn't
// a tools/call at all, is a JSON-RPC error.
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

// CallParams are a tools/call's params: the tool it names and its
// arguments, {} when it gives none. Params that don't read as a tools/call's
// are a JSON-RPC error (-32602); the arguments are the tool's to read, and
// ones it can't take are its result (BadArgs).
func CallParams(params json.RawMessage) (name string, args json.RawMessage, rpcErr map[string]any) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return "", nil, map[string]any{"code": -32602, "message": "invalid params: " + err.Error()}
	}
	if len(p.Arguments) == 0 || string(p.Arguments) == "null" {
		p.Arguments = json.RawMessage("{}")
	}
	return p.Name, p.Arguments, nil
}

// BadArgs is the result of a call whose arguments don't read as its tool
// takes them (err, from decoding them).
func BadArgs(err error) map[string]any { return Reject("invalid arguments: " + err.Error()) }

// RPCError is a JSON-RPC error an upstream MCP server answered a request
// with.
type RPCError struct {
	Code    int
	Message string
}

func (e RPCError) Error() string { return e.Message + " (" + strconv.Itoa(e.Code) + ")" }

// Rejects is whether the server refused the call for what it was asked:
// params it can't take, a tool it hasn't (-32602), a method it hasn't
// (-32601). Servers before SEP-1303 answer a tool's arguments that way.
func (e RPCError) Rejects() bool { return e.Code == -32602 || e.Code == -32601 }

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
