package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/tidwall/gjson"
)

func TestInteractionsParallelToolResultsRoundTrip(t *testing.T) {
	fresh(t)
	const model = "gemini-3.8-flash"
	const thoughtSig = "dGhvdWdodA=="
	const callSig = "ZnVuY3Rpb24="
	const precise = "9007199254740993"
	const firstReply = `{"candidates":[{"content":{"role":"model","parts":[
		{"text":"","thoughtSignature":"` + thoughtSig + `"},
		{"functionCall":{"id":"call_a","name":"read","args":{"file":"a","offset":` + precise + `}},"thoughtSignature":"` + callSig + `"},
		{"functionCall":{"id":"call_b","name":"read","args":{"file":"b","offset":` + precise + `}}}]},"finishReason":"STOP"}]}`
	const lastReply = `{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}]}`
	asks := make(chan []byte, 3)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case asks <- body:
		default:
			t.Error("unexpected upstream retry")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		reply := firstReply
		if strings.Contains(string(body), `"functionResponse"`) {
			reply = lastReply
		}
		if strings.HasSuffix(r.URL.Path, ":streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: %s\n\n", strings.ReplaceAll(reply, "\n", ""))
		} else {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, reply)
		}
	}))
	t.Cleanup(up.Close)
	saveGem(t, up.URL, model)
	h := serverOf(t).Handler()

	const firstRequest = `{"model":"` + model + `","store":false,"input":"read a and b","stream":true}`
	first := ixPost(t, h, "", firstRequest)
	if first.Code != 200 || len(asks) != 1 {
		t.Fatalf("first turn: status %d, %d upstream requests: %s", first.Code, len(asks), first.Body.String())
	}
	<-asks
	steps, order := map[int]map[string]any{}, []string{}
	for _, event := range ixEvents(t, first.Body.String()) {
		index, _ := event.data["index"].(float64)
		i := int(index)
		switch event.name {
		case "step.start":
			step := event.data["step"].(map[string]any)
			if step["type"] == "function_call" {
				step["arguments"] = json.RawMessage(gjson.Get(event.raw, "step.arguments").Raw)
			}
			steps[i] = step
			order = append(order, fmt.Sprintf("start %d %s", i, step["type"]))
		case "step.delta":
			delta := event.data["delta"].(map[string]any)
			order = append(order, fmt.Sprintf("delta %d %s", i, delta["type"]))
			if delta["type"] == "thought_signature" {
				steps[i]["signature"] = delta["signature"]
			}
		case "step.stop":
			order = append(order, fmt.Sprintf("stop %d", i))
		case "interaction.completed":
			order = append(order, event.data["interaction"].(map[string]any)["status"].(string))
		}
	}
	wantOrder := []string{
		"start 0 thought", "delta 0 thought_signature", "stop 0",
		"start 1 function_call", "stop 1",
		"start 2 function_call", "stop 2",
		"requires_action",
	}
	if !slices.Equal(order, wantOrder) || steps[0]["signature"] != thoughtSig || steps[1]["signature"] != callSig || steps[2]["signature"] != nil {
		t.Fatalf("first turn: order %v, steps %v", order, steps)
	}

	const success = `{"records":[{"offset":` + precise + `,"valid":true}]}`
	// Replay one argument object as JSON text, which the gateway also accepts.
	steps[2]["arguments"] = string(steps[2]["arguments"].(json.RawMessage))
	secondRequest := map[string]any{"model": model, "store": false, "stream": true, "input": []any{
		map[string]any{"type": "user_input", "content": "read a and b"}, steps[0], steps[1], steps[2],
		map[string]any{"type": "function_result", "call_id": steps[2]["id"], "result": map[string]any{"code": "NOT_FOUND"}, "is_error": true},
		map[string]any{"type": "function_result", "call_id": steps[1]["id"], "result": json.RawMessage(success)},
	}}
	second := ixPost(t, h, "", string(mustJSON(secondRequest)))
	if second.Code != 200 || len(asks) != 1 {
		t.Fatalf("second turn: status %d, %d upstream requests: %s", second.Code, len(asks), second.Body.String())
	}
	sent := <-asks
	parts := gjson.GetBytes(sent, "contents.1.parts")
	if parts.Get("0.thoughtSignature").String() != thoughtSig || parts.Get("1.thoughtSignature").String() != callSig || parts.Get("2.thoughtSignature").Exists() {
		t.Errorf("replayed signatures: %s", parts.Raw)
	}
	for i, id := range []string{"call_a", "call_b"} {
		call := parts.Get(fmt.Sprintf("%d.functionCall", i+1))
		if call.Get("id").String() != id || call.Get("args.offset").Raw != precise {
			t.Errorf("replayed call: %s", call.Raw)
		}
	}
	responses := map[string]gjson.Result{}
	for _, part := range gjson.GetBytes(sent, "contents.2.parts").Array() {
		fr := part.Get("functionResponse")
		responses[fr.Get("id").String()] = fr
	}
	if len(responses) != 2 || responses["call_a"].Get("name").String() != "read" || responses["call_b"].Get("name").String() != "read" {
		t.Fatalf("replayed results: %s", sent)
	}
	if got := responses["call_a"].Get("response").Raw; got != success {
		t.Errorf("call_a result = %s, want %s", got, success)
	}
	if got := responses["call_b"].Get("response.error.code").String(); got != "NOT_FOUND" {
		t.Errorf("call_b result = %s", responses["call_b"].Raw)
	}

	whole := ixPost(t, h, "", strings.Replace(firstRequest, `"stream":true`, `"stream":false`, 1))
	if whole.Code != 200 || len(asks) != 1 {
		t.Fatalf("non-streaming turn: status %d, %d upstream requests: %s", whole.Code, len(asks), whole.Body.String())
	}
	if got := gjson.Get(whole.Body.String(), "steps.1.arguments.offset").Raw; got != precise {
		t.Errorf("non-streaming argument = %s, want %s", got, precise)
	}
}
