package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
)

// Claude Code's interactive mode takes --json-schema and does nothing with
// it (2.1.316: its StructuredOutput tool is -p's alone), so a request with
// a JSON schema is given an answer tool of magpie's, through the bridge's
// MCP server like the client's tools: its input schema is the request's,
// magpie checks each call against it, and the answer is the input of the
// call that fits, told when the turn's result comes. A call that doesn't
// fit is told why and made again, as -p's is; a turn that ends with no
// call is asked for one once.

// answer takes a call of the answer tool: the answer when it fits the
// schema, kept for the turn's result; why not, for the model to call it
// again, when it doesn't.
func (r *subscriptionRun) answer(w http.ResponseWriter, args json.RawMessage) {
	r.mu.Lock()
	schema := r.answerSchema
	r.mu.Unlock()
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(args))
	if err == nil {
		err = schema.Validate(v)
	}
	if err != nil {
		var ve *jsonschema.ValidationError
		why := err.Error()
		if errors.As(err, &ve) {
			why = ve.Error()
		}
		writeJSON(w, 200, claude.MCPToolResult{Content: []map[string]any{{"type": "text", "text": "The input doesn't fit the schema: " + why + "\nCall the tool again with input that fits."}}, IsError: true})
		return
	}
	r.mu.Lock()
	r.answerArgs = slices.Clone(args)
	r.mu.Unlock()
	writeJSON(w, 200, claude.MCPToolResult{Content: []map[string]any{{"type": "text", "text": "Answer received."}}})
}

// takeAnswer is the turn's answer, if a call gave one, and forgets it.
func (r *subscriptionRun) takeAnswer() json.RawMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.answerArgs
	r.answerArgs = nil
	return a
}
