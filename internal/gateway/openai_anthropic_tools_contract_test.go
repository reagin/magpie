package gateway

import (
	"strings"
	"testing"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/provider"
)

func TestExternalToolStrictAcrossProtocols(t *testing.T) {
	const schema = `{"type":"object","properties":{"city":{"type":"string"}},"required":["city"],"additionalProperties":false}`
	const chat = `{"model":"fake/m1","messages":[{"role":"user","content":"Weather?"}],"tools":[{"type":"function","function":{"name":"weather","strict":true,"parameters":` + schema + `}},{"type":"function","function":{"name":"loose","parameters":` + schema + `}}],"tool_choice":{"type":"function","function":{"name":"weather"}},"parallel_tool_calls":false}`
	const messages = `{"model":"fake/m1","max_tokens":100,"messages":[{"role":"user","content":"Weather?"}],"tools":[{"name":"weather","strict":true,"input_schema":` + schema + `},{"name":"loose","input_schema":` + schema + `}],"tool_choice":{"type":"tool","name":"weather","disable_parallel_tool_use":true}}`
	const chatReply = `{"id":"chatcmpl-1","object":"chat.completion","model":"m1","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`
	const messagesReply = `{"id":"msg_1","type":"message","role":"assistant","model":"m1","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`
	const responsesReply = `{"id":"resp_1","object":"response","status":"completed","model":"m1","output":[{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1,"output_tokens":1}}`
	for _, tc := range []struct {
		name, path, request, upstreamPath, reply string
		proto                                    provider.Protocol
		declaration, schemaKey, choice, disable  string
		looseStrict                              string
	}{
		{"chat_to_messages", "/v1/chat/completions", chat, "/v1/messages", messagesReply, provider.Anthropic, "tools.0", "input_schema", "tool_choice.name", "tool_choice.disable_parallel_tool_use", ""},
		{"messages_to_chat", "/v1/messages", messages, "/v1/chat/completions", chatReply, provider.Chat, "tools.0.function", "parameters", "tool_choice.function.name", "parallel_tool_calls", ""},
		{"messages_to_responses", "/v1/messages", messages, "/v1/responses", responsesReply, provider.Responses, "tools.0", "parameters", "tool_choice.name", "parallel_tool_calls", "false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{t: t, ctype: "application/json", reply: tc.reply}
			setup(t, tc.proto, f)
			if code, body := post(t, tc.path, tc.request); code != 200 {
				t.Fatalf("status %d: %s", code, body)
			}
			if f.path != tc.upstreamPath {
				t.Fatalf("upstream path %q, want %q", f.path, tc.upstreamPath)
			}
			q := gjson.ParseBytes(f.got)
			def := q.Get(tc.declaration)
			if def.Get("name").String() != "weather" || def.Get("strict").Type != gjson.True || def.Get(tc.schemaKey+".required.0").String() != "city" || def.Get(tc.schemaKey+".additionalProperties").Type != gjson.False {
				t.Errorf("strict declaration: %s", def.Raw)
			}
			loose := q.Get("tools.1")
			if tc.proto == provider.Chat {
				loose = loose.Get("function")
			}
			if got := loose.Get("strict").Raw; got != tc.looseStrict {
				t.Errorf("loose strict = %q, want %q", got, tc.looseStrict)
			}
			disabled := gjson.False
			if tc.proto == provider.Anthropic {
				disabled = gjson.True
			}
			if q.Get(tc.choice).String() != "weather" || q.Get(tc.disable).Type != disabled {
				t.Errorf("tool choice or parallel policy changed: %s", f.got)
			}
		})
	}
}

func TestExternalResponsesCallCanStartAfterAnotherCallsDelta(t *testing.T) {
	fresh(t)
	responsesCallsUpstream(t, []string{
		`{"type":"response.created","response":{"id":"resp_1","model":"gpt-5.5","status":"in_progress","output":[]}}`,
		responsesCallLine("added", "fc_1", 0, ""),
		responsesCallLine("delta", "fc_1", 0, jsonStr(`{"path":`)),
		responsesCallLine("added", "fc_2", 1, ""),
		responsesCallLine("delta", "fc_2", 1, jsonStr(`{"path":`)),
		responsesCallLine("delta", "fc_1", 0, jsonStr(` "a.py"}`)),
		responsesCallLine("done", "fc_1", 0, jsonStr(`{"path": "a.py"}`)),
		responsesCallLine("itemdone", "fc_1", 0, jsonStr(`{"path": "a.py"}`)),
		responsesCallLine("delta", "fc_2", 1, jsonStr(` "b.py"}`)),
		responsesCallLine("done", "fc_2", 1, jsonStr(`{"path": "b.py"}`)),
		responsesCallLine("itemdone", "fc_2", 1, jsonStr(`{"path": "b.py"}`)),
		responsesCompleted(),
	})
	code, body := post(t, "/v1/chat/completions", `{"model":"up/gpt-5.5","stream":true,"messages":[{"role":"user","content":"Read both files."}],"tools":[{"type":"function","function":{"name":"read_file"}}]}`)
	if code != 200 {
		t.Fatalf("status %d: %s", code, body)
	}
	if got := readChatCalls(t, body); got != wantTwoCalls {
		t.Fatalf("tool calls:\n%swant:\n%s", got, wantTwoCalls)
	}
	code, body = post(t, "/v1/responses", `{"model":"up/gpt-5.5","stream":true,"input":"Read both files.","tools":[{"type":"function","name":"read_file"}]}`)
	if code != 200 {
		t.Fatalf("status %d: %s", code, body)
	}
	items := map[string]string{}
	for _, e := range events(body) {
		if e["type"] == "response.output_item.done" {
			if item, ok := e["item"].(map[string]any); ok && item["type"] == "function_call" {
				id, _ := item["id"].(string)
				callID, _ := item["call_id"].(string)
				items[id] = callID
			}
		}
	}
	if len(items) != 2 || items["fc_1"] != "call_1" || items["fc_2"] != "call_2" {
		t.Fatalf("native Responses output item IDs and call IDs: %s", body)
	}
	code, body = post(t, "/v1/messages", `{"model":"up/gpt-5.5","stream":true,"max_tokens":100,"messages":[{"role":"user","content":"Read both files."}],"tools":[{"name":"read_file","input_schema":{"type":"object"}}]}`)
	if code != 200 {
		t.Fatalf("status %d: %s", code, body)
	}
	type callBlock struct {
		id, name string
		args     strings.Builder
		stopped  bool
	}
	blocks := map[int]*callBlock{}
	stopReason := ""
	for _, line := range strings.Split(body, "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		e := gjson.Parse(data)
		i := int(e.Get("index").Int())
		switch e.Get("type").String() {
		case "content_block_start":
			if block := e.Get("content_block"); block.Get("type").String() == "tool_use" {
				if blocks[i] != nil || block.Get("input").Raw != "{}" {
					t.Fatalf("tool block started twice or started with nonempty input: %s", data)
				}
				blocks[i] = &callBlock{id: block.Get("id").String(), name: block.Get("name").String()}
			}
		case "content_block_delta":
			if d := e.Get("delta"); d.Get("type").String() == "input_json_delta" {
				if blocks[i] == nil || blocks[i].stopped {
					t.Fatalf("argument delta outside tool block: %s", data)
				}
				blocks[i].args.WriteString(d.Get("partial_json").String())
			}
		case "content_block_stop":
			if blocks[i] != nil {
				blocks[i].stopped = true
			}
		case "message_delta":
			stopReason = e.Get("delta.stop_reason").String()
		}
	}
	if stopReason != "tool_use" || len(blocks) != 2 {
		t.Fatalf("expected two calls and tool_use stop: %s", body)
	}
	for i, want := range []struct{ id, args string }{{"call_1", `{"path": "a.py"}`}, {"call_2", `{"path": "b.py"}`}} {
		b := blocks[i]
		if b == nil || !b.stopped || b.id != want.id || b.name != "read_file" || b.args.String() != want.args {
			t.Fatalf("tool block %d: %s", i, body)
		}
	}
}

func TestExternalMessagesParallelResultsRetainIDsAndFailures(t *testing.T) {
	const request = `{"model":"fake/m1","max_tokens":100,"messages":[
		{"role":"user","content":"Read both files."},
		{"role":"assistant","content":[{"type":"tool_use","id":"toolu_first","name":"read_file","input":{"path":"a.py"}},{"type":"tool_use","id":"toolu_second","name":"read_file","input":{"path":"b.py"}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_second","is_error":true},{"type":"tool_result","tool_use_id":"toolu_first","content":"first result"},{"type":"text","text":"Continue."}]}
	],"tools":[{"name":"read_file","input_schema":{"type":"object"}}]}`
	for _, tc := range []struct {
		name, reply, callKey, outputKey string
		proto                           provider.Protocol
	}{
		{"chat", `{"id":"chatcmpl-1","model":"m1","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`, "tool_call_id", "content", provider.Chat},
		{"responses", `{"id":"resp_1","object":"response","status":"completed","model":"m1","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`, "call_id", "output", provider.Responses},
		{"native", `{"id":"msg_1","type":"message","role":"assistant","model":"m1","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`, "tool_use_id", "content", provider.Anthropic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{t: t, ctype: "application/json", reply: tc.reply}
			setup(t, tc.proto, f)
			if code, body := post(t, "/v1/messages", request); code != 200 {
				t.Fatalf("status %d: %s", code, body)
			}
			q := gjson.ParseBytes(f.got)
			if tc.proto == provider.Anthropic {
				got := q.Get("messages.2.content").Array()
				if len(got) != 3 || got[0].Get("tool_use_id").String() != "toolu_second" || got[0].Get("is_error").Type != gjson.True || got[1].Get("tool_use_id").String() != "toolu_first" || got[1].Get("content").String() != "first result" || got[2].Get("text").String() != "Continue." {
					t.Fatalf("native tool results: %s", f.got)
				}
				return
			}
			var first, second string
			var results []gjson.Result
			if tc.proto == provider.Chat {
				first = q.Get("messages.1.tool_calls.0.id").String()
				second = q.Get("messages.1.tool_calls.1.id").String()
				results = q.Get(`messages.#(role=="tool")#`).Array()
			} else {
				calls := q.Get(`input.#(type=="function_call")#`).Array()
				if len(calls) != 2 {
					t.Fatalf("expected two calls: %s", f.got)
				}
				first, second = calls[0].Get("call_id").String(), calls[1].Get("call_id").String()
				results = q.Get(`input.#(type=="function_call_output")#`).Array()
			}
			if first != "toolu_first" || second != "toolu_second" || len(results) != 2 {
				t.Fatalf("expected two calls and two results: %s", f.got)
			}
			got := map[string]string{}
			for _, result := range results {
				got[result.Get(tc.callKey).String()] = result.Get(tc.outputKey).String()
			}
			if got[first] != "first result" || got[second] != "Tool execution failed." {
				t.Fatalf("outputs by call ID: %v", got)
			}
		})
	}
}

func TestExternalChatAllowedToolsWhenForwarded(t *testing.T) {
	const request = `{"model":"fake/m1","messages":[{"role":"user","content":"Get the weather."}],"tools":[
		{"type":"function","function":{"name":"weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}},
		{"type":"function","function":{"name":"time","parameters":{"type":"object"}}}],
		"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[{"type":"function","function":{"name":"weather"}}]}}}`
	for _, tc := range []struct {
		name, reply string
		proto       provider.Protocol
	}{
		{"native", `{"id":"chatcmpl-1","model":"m1","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`, provider.Chat},
		{"translated", `{"id":"msg_1","type":"message","role":"assistant","model":"m1","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`, provider.Anthropic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{t: t, ctype: "application/json", reply: tc.reply}
			setup(t, tc.proto, f)
			if code, body := post(t, "/v1/chat/completions", request); code != 200 {
				t.Fatalf("status %d: %s", code, body)
			}
			q := gjson.ParseBytes(f.got)
			if tc.proto == provider.Chat {
				if q.Get("tools.#").Int() != 2 || q.Get("tool_choice.allowed_tools.mode").String() != "required" || q.Get("tool_choice.allowed_tools.tools.0.function.name").String() != "weather" {
					t.Fatalf("native tool choices: %s", f.got)
				}
			} else if q.Get("tools.#").Int() != 1 || q.Get("tools.0.name").String() != "weather" || q.Get("tools.0.input_schema.properties.city.type").String() != "string" || q.Get("tool_choice.type").String() != "any" {
				t.Fatalf("translated tool choices: %s", f.got)
			}
		})
	}
}
