package wire

// ResponsesEnum is the OpenAI Responses stream event enum: the names a typed
// Responses client knows. Everything the ChatGPT backend says of its own
// that is not here — codex.rate_limits and codex.response.metadata (the
// account's windows, the model list's tag), response.metadata (the turn's
// headers on a socket, its moderation word on the HTTP route), keepalive (a
// quiet upstream's heartbeat) — is read as an unknown variant by such a
// client, which gives up on the whole turn. The list is the one the client
// names in "expected one of ...", with the audio events OpenAI's own SDK
// also names.
var ResponsesEnum = map[string]struct{}{
	"response.created":                             {},
	"response.in_progress":                         {},
	"response.completed":                           {},
	"response.failed":                              {},
	"response.incomplete":                          {},
	"response.output_item.added":                   {},
	"response.output_item.done":                    {},
	"response.content_part.added":                  {},
	"response.content_part.done":                   {},
	"response.output_text.delta":                   {},
	"response.output_text.done":                    {},
	"response.audio.delta":                         {},
	"response.audio.done":                          {},
	"response.audio.transcript.delta":              {},
	"response.audio.transcript.done":               {},
	"response.refusal.delta":                       {},
	"response.refusal.done":                        {},
	"response.function_call_arguments.delta":       {},
	"response.function_call_arguments.done":        {},
	"response.file_search_call.in_progress":        {},
	"response.file_search_call.searching":          {},
	"response.file_search_call.completed":          {},
	"response.web_search_call.in_progress":         {},
	"response.web_search_call.searching":           {},
	"response.web_search_call.completed":           {},
	"response.reasoning_summary_part.added":        {},
	"response.reasoning_summary_part.done":         {},
	"response.reasoning_summary_text.delta":        {},
	"response.reasoning_summary_text.done":         {},
	"response.reasoning_text.delta":                {},
	"response.reasoning_text.done":                 {},
	"response.image_generation_call.completed":     {},
	"response.image_generation_call.generating":    {},
	"response.image_generation_call.in_progress":   {},
	"response.image_generation_call.partial_image": {},
	"response.mcp_call_arguments.delta":            {},
	"response.mcp_call_arguments.done":             {},
	"response.mcp_call.completed":                  {},
	"response.mcp_call.failed":                     {},
	"response.mcp_call.in_progress":                {},
	"response.mcp_list_tools.completed":            {},
	"response.mcp_list_tools.failed":               {},
	"response.mcp_list_tools.in_progress":          {},
	"response.code_interpreter_call.in_progress":   {},
	"response.code_interpreter_call.interpreting":  {},
	"response.code_interpreter_call.completed":     {},
	"response.code_interpreter_call_code.delta":    {},
	"response.code_interpreter_call_code.done":     {},
	"response.output_text.annotation.added":        {},
	"response.queued":                              {},
	"response.custom_tool_call_input.delta":        {},
	"response.custom_tool_call_input.done":         {},
	"error":                                        {},
}
