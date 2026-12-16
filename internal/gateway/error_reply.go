package gateway

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/antigravity"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/sseio"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false) // a vendor's <, > and & as it wrote them (#260)
	enc.Encode(v)
}

// failTo answers the agent with an error: as writeError does, or as its
// stream's error once a held stream sent it the stream's headers to keep
// it alive (keepAlive), where a status can no longer be said.
func failTo(w http.ResponseWriter, a *keptAlive, proto provider.Protocol, status int, msg string) int {
	if a != nil && !a.sent && a.compactsInStream(status, msg) {
		sseio.NewWriter(w).Begin()
		a.sent = true
	}
	if a == nil || !a.sent {
		return writeError(w, proto, status, msg)
	}
	streamError(w, proto, a.model, status, msg)
	return status
}

// streamError writes an error as an event of the client's stream, its
// headers already sent. Wherever the protocol says a model with it (Chat's
// first chunk, Anthropic's message_start, Responses' response.created and
// the events after it), it is model, the one the agent asked for, none
// from cutLoop (#3792): with none, fx took Chat's first chunk for a broken
// one and stopped there (#3728).
func streamError(w http.ResponseWriter, proto provider.Protocol, model string, status int, msg string) {
	sw := sseio.NewWriter(w)
	sw.Begun = true
	text := saysPassing(status, saysBusy(status, msg))
	ev := ir.Event{Kind: ir.KError, Text: text, Status: status}
	overflow := tooLong(status, msg)
	if overflow {
		ev.Code = "context_length_exceeded"
	} else if proto == provider.Responses && saidOverloaded(status, msg) {
		// The ChatGPT backend says its overload in a stream as
		// response.failed with server_is_overloaded (#1418), which Codex
		// reads as the model at capacity and stops on (codex-rs codex-api
		// sse/responses_error.rs). A busy status told once Codex has the
		// stream's headers went as server_error, which Codex retries as a
		// dropped stream: five more turns, each asked again by magpie,
		// "reconnecting 5/5" and the last error alone (wjh66 on Discord)
		ev.Code = "server_is_overloaded"
	}
	// A 413 before the headers go out is typed request_too_large
	// (writeErrorSaid). Once they have, Pi reads only this event's text
	// (#2372) and does not compact on "Request Entity Too Large". Gemini
	// keeps its own status shape.
	byteCap := status == http.StatusRequestEntityTooLarge && !overflow
	ownShape := proto == provider.Gemini
	alreadySaid := strings.Contains(strings.ToLower(text), "request_too_large")
	if byteCap && !ownShape && !alreadySaid {
		ev.Text = text + " (request_too_large)"
	}
	// An overflow is said in the text too: once the stream has begun the
	// openai SDK throws a Chat error event with no status or body, so
	// DeepSeek Harness (pi-ai's overflow.ts, dsh's
	// isContextWindowExceededError) reads the message alone, and CodeArts'
	// "the prompt length … must less than the maximum input length" is in
	// neither's words (鸭神0.0 on Discord). Anthropic's clients read "prompt
	// is too long", as writeErrorSaid says it before the headers go.
	lower := strings.ToLower(ev.Text)
	switch {
	case !overflow || ownShape:
	case proto == provider.Anthropic && !strings.Contains(lower, "prompt is too long"):
		ev.Text = "prompt is too long: " + ev.Text
	case proto != provider.Anthropic && !strings.Contains(lower, "context_length_exceeded"):
		ev.Text += " (context_length_exceeded)"
	}
	if byteCap && proto == provider.Responses {
		// The Responses API has one code that says the input must be
		// smaller. Codex reads only the code: server_error had it send
		// the same body again five times ("reconnecting 5/5"), refused
		// each time, while context_length_exceeded has it stop and
		// compact, its compaction trimming the oldest items for as long
		// as that is refused too (codex-rs codex-api
		// sse/responses_error.rs, core compact.rs; celestial_eagle_99230
		// on Discord)
		ev.Code = "context_length_exceeded"
	}
	makeEncoder(proto, sw, &Request{Request: ir.Request{Model: model}}).event(ev)
}

// failOverloaded is how the Routing page words a failure told in a
// later try's place (Route.Fail) that was the vendor too busy for the
// request (saidOverloaded): a word for the row only. Routing reads such a
// failure as failOther, which rests the account a moment at most
// (vendorOverloaded); it is never a rest's Why.
const failOverloaded = "overloaded"

// upstreamDown says a try failed as its upstream's own fault before any
// of the reply went: a 5xx that says nothing of quota or credit, an
// overflow or a proxy (#7367). It is not the request's fault, so a member
// left out as too small for the request is asked after it (roomy's last
// resort).
func upstreamDown(status int, body []byte) bool {
	return status >= 500 && failure(status, body) == failOther
}

// toldFail says why the failure o, told the agent in a later try's
// place, failed, as the Routing page words it: the vendor overloaded
// (danzi002 on Discord: ChatGPT's 529 server_is_overloaded, on an
// account with its allowance left, read as "quota used up" beside the
// last account's usage limit; AutoClaw's 403 "high demand", 煮酒),
// the agent's prompt turned away, or as
// failure reads its status and words.
func toldFail(o *Try) string {
	switch {
	case o.errType == antigravity.TurnedAwayErrType:
		return failPrompt
	case vendorOverloaded(o.Status, []byte(o.Error)):
		return failOverloaded
	}
	return failure(o.Status, []byte(o.Error))
}

// saidOverloaded says a failure is the vendor too busy for the request:
// a 529, or a 5xx whose words say overloaded.
func saidOverloaded(status int, msg string) bool {
	return status == 529 || (status >= 500 && strings.Contains(strings.ToLower(msg), "overloaded"))
}

// passingSaid matches the words an agent that reads only an error's text
// takes for a failure worth asking again (Pi's isRetryableError, #2372):
// one of the usual statuses, a timeout, a rate limit, a busy or
// unreachable server.
var passingSaid = lazyre.New(`(?i)\b(429|500|502|503|504)\b|timed? ?out|rate.?limit|too many requests|overloaded|service.?unavailable|server.?error|internal.?error|connection.?(error|refused|reset)|retry your request|try your request again`)

// saysPassing is msg, an error sent in a stream whose status the agent
// can no longer be told, with the status said in it when it is one a
// moment may clear (408, 429, 5xx) and msg says so in no words an agent
// knows: "Upstream service temporarily unavailable" and "no first token in
// 30s" reached Pi, which judges by the text alone, as errors not worth
// asking again, while Claude Code and Codex, told the same as a status,
// asked again and were answered (#2372).
func saysPassing(status int, msg string) string {
	if status != http.StatusRequestTimeout && status != http.StatusTooManyRequests && status < 500 || passingSaid.MatchString(msg) {
		return msg
	}
	return fmt.Sprintf("%s (%d: you can retry your request)", msg, status)
}

// busyWords are how a relay says, under a request-error status, that it
// was busy for a moment: "Concurrency limit exceeded for account, please
// retry later" and "Too many pending requests, please retry later" in a
// 400, "The service is temporarily unavailable. Please retry later." with
// no status at all (#2372, the texts zminds' Pi sessions recorded).
var busyWords = lazyre.New(`(?i)concurrency limit|too many (pending|concurrent|in-?flight) requests|temporarily unavailable|(please )?(retry|try again) later|并发|稍后(再)?重?试`)

// spentWords say an account is out of what it pays for, which no retry
// clears: Pi's own deny-list keeps such a text from being asked again, and
// magpie doesn't tell it otherwise. AStudio's spent points (pointsSpent)
// too.
var spentWords = lazyre.New(`(?i)quota|insufficient|balance|credit|billing|budget|` + pointsSpent + `|usage.?limit|余额|额度|欠费|套餐|用量`)

// saysBusy is msg, a request error's text (400, 409, 422), with "you can
// retry your request" said in it when its words say only that the relay
// was busy: Pi, which judges an error by its text alone, ended the turn
// on each, where a moment later the same request was answered (#2372).
// A request's own fault, an account out of credit and a conversation too
// long are left as they were said.
func saysBusy(status int, msg string) string {
	switch status {
	case http.StatusBadRequest, http.StatusConflict, http.StatusUnprocessableEntity:
	default:
		return msg
	}
	if !busyWords.MatchString(msg) || spentWords.MatchString(msg) || tooLong(status, msg) || passingSaid.MatchString(msg) {
		return msg
	}
	return msg + " (busy: you can retry your request)"
}

// writeError answers in the client's own error shape.
func writeError(w http.ResponseWriter, proto provider.Protocol, status int, msg string) int {
	return writeErrorSaid(w, proto, status, msg, nil, nil)
}

// writeVendorError answers a vendor's error status in the client's own
// shape, as writeError does, keeping the code and param the vendor named
// (an OpenAI-shaped error's strings) for a client of OpenAI's shape: the
// ChatGPT backend's invalid_access_program on access_programs.cyber
// (magpie-releases#18) reaches the agent as the backend said it.
func writeVendorError(w http.ResponseWriter, proto provider.Protocol, status int, msg string, body []byte) int {
	var code, param any
	if e := fastjson.TopGet(body, "error"); e.IsObject() {
		if c := e.Get("code"); c.Type == gjson.String && c.String() != "" {
			code = c.String()
		}
		if p := e.Get("param"); p.Type == gjson.String && p.String() != "" {
			param = p.String()
		}
	}
	return writeErrorSaid(w, proto, status, msg, code, param)
}

// requestBytesHint is what a 413 is told: a cap on the request's bytes.
const requestBytesHint = "This is a request-body byte limit, not the model's context: compact the conversation (/compact in Codex or Claude Code), or start a new one with a short summary; fewer images or smaller tool results also help."

// writeErrorSaid is writeError with the code and param an OpenAI-shaped
// answer names, nil for none.
func writeErrorSaid(w http.ResponseWriter, proto provider.Protocol, status int, msg string, code, param any) int {
	typ := errorTypeFor(status)
	// a relay busy for a moment, said so Pi asks again (#2372)
	msg = saysBusy(status, msg)
	if tooLong(status, msg) {
		// said the way the client's own API says it, so the agent
		// compacts the conversation and tries again rather than stopping
		status, typ, code = 400, "invalid_request_error", "context_length_exceeded"
		if proto == provider.Anthropic && !strings.Contains(strings.ToLower(msg), "prompt is too long") {
			msg = "prompt is too long: " + msg
		}
	}
	if h, held := w.(*holdWriter); status == http.StatusRequestEntityTooLarge && (!held || !h.hold) {
		if !strings.Contains(msg, requestBytesHint) {
			msg += " — " + requestBytesHint
		}
	}
	return writeErrorAs(w, proto, status, typ, msg, code, param)
}

// streamErrorType is the type an Anthropic- or Chat-shaped error event
// magpie writes into a stream names for ev: the one errorTypeFor names
// for the status the upstream's error stood for, as a client answered
// with that status would be told. Every error went as api_error, so an
// upstream's overload or rate limit, translated, was an error of no kind
// to the agent, where the same error relayed said overloaded_error or
// rate_limit_error (#9421). A refusal, its Code its own, stays
// api_error; a 413 that is no context overflow is request_too_large, as
// a 413 JSON body is (writeErrorSaid).
func streamErrorType(ev ir.Event) string {
	if ev.Status == http.StatusRequestEntityTooLarge && ev.Code != "context_length_exceeded" {
		return "request_too_large"
	}
	if ev.Code != "" || ev.Status == 0 {
		return "api_error"
	}
	return errorTypeFor(ev.Status)
}

// responsesCodeFor is the code a Responses error event magpie writes
// names for a failure of status with msg, when the upstream named none of
// its own: the ones Codex reads (codex-rs codex-api
// sse/responses_error.rs). server_error, which Codex asks again as a
// dropped stream, went for every failure, so an overload from an
// upstream of another protocol was asked again where the same overload
// relayed was the model at capacity (#9421, #1418).
func responsesCodeFor(status int, msg string) string {
	switch {
	case tooLong(status, msg):
		return "context_length_exceeded"
	case saidOverloaded(status, msg):
		return "server_is_overloaded"
	case status == http.StatusTooManyRequests:
		return "rate_limit_exceeded"
	case status == http.StatusPaymentRequired:
		return "insufficient_quota"
	}
	return "server_error"
}

// errorTypeFor is the error type an OpenAI- or Anthropic-shaped answer
// names for status.
func errorTypeFor(status int) string {
	typ := "api_error"
	switch {
	case status == 400:
		typ = "invalid_request_error"
	case status == 401:
		typ = "authentication_error"
	case status == 403:
		typ = "permission_error"
	case status == 404:
		typ = "not_found_error"
	case status == 413:
		// Anthropic's own type, in every shape: pi (overflow.ts) compacts
		// and tries once more on it, and an OpenAI-shaped api_error left
		// it stopped (@wilsonxuuuu on X)
		typ = "request_too_large"
	case status == 429:
		typ = "rate_limit_error"
	case status == 529:
		typ = "overloaded_error"
	}
	return typ
}

// writeErrorAs writes an error in proto's shape, as said: nothing in it
// is read again or changed.
func writeErrorAs(w http.ResponseWriter, proto provider.Protocol, status int, typ, msg string, code, param any) int {
	var v any
	switch proto {
	case provider.Anthropic:
		v = map[string]any{"type": "error", "error": map[string]any{"type": typ, "message": msg}}
	case provider.Gemini:
		v = map[string]any{"error": map[string]any{"code": status, "message": msg, "status": geminiStatus(status)}}
	default:
		v = map[string]any{"error": map[string]any{"message": msg, "type": typ, "code": code, "param": param}}
	}
	writeJSON(w, status, v)
	return status
}

// geminiStatus is the google.rpc.Code status a Gemini client is told an
// HTTP code's error with, as Google's HTTP mapping gives it: ABORTED for
// 409, which ALREADY_EXISTS shares, INVALID_ARGUMENT for 422, which no
// status has, and "UNKNOWN" for a code it doesn't map.
func geminiStatus(code int) string {
	return cmp.Or(map[int]string{400: "INVALID_ARGUMENT", 401: "UNAUTHENTICATED", 403: "PERMISSION_DENIED", 404: "NOT_FOUND",
		408: "DEADLINE_EXCEEDED", 409: "ABORTED", 413: "INVALID_ARGUMENT", 422: "INVALID_ARGUMENT", 429: "RESOURCE_EXHAUSTED",
		499: "CANCELLED", 500: "INTERNAL", 501: "UNIMPLEMENTED", 502: "UNAVAILABLE", 503: "UNAVAILABLE", 504: "DEADLINE_EXCEEDED",
		529: "UNAVAILABLE"}[code], "UNKNOWN")
}

// tooLongRe matches how vendors say a request is more than the model's
// context holds: OpenAI's context_length_exceeded, Anthropic's "prompt is
// too long", Volcengine's "Input exceeds the context limit", "maximum
// context length", "context window"… and the second line, as pi
// (packages/ai/src/utils/overflow.ts) collected them: Gemini's
// "input token count … exceeds the maximum",
// xAI's "maximum prompt length is", Groq's "reduce the length of the
// messages", OpenRouter's "maximum allowed input length", Together's
// "longer than the model's context length" or, without the 's, "longer
// than the model context length" (#4040, easyrev), llama.cpp's "available
// context size", LM Studio's "greater than the context length", Copilot's
// "prompt token count of", MiniMax's "context window exceeds limit",
// Kimi's "exceeded model token limit", DS4's "configured context size",
// z.ai's "Prompt too long" / "Prompt exceeds max length" and
// model_context_window_exceeded, Ollama's "exceeded max context length",
// DashScope's "Range of input length should be", "token limit exceeded",
// a relay's own cap on one request's input, "Input token exceed the limit"
// (#2445: B.ai, under the model's window, which another member holds).
// "Context window is full" is how Kiro-backed relays (kiro.rs,
// kiro2claude) say Kiro's CONTENT_LENGTH_EXCEEDS_THRESHOLD, a 400
// (ergou0954_54426 on Discord, through a new-api relay).
// Huawei CodeArts (ModelArts' InferHub, InferHub.ModelArts.81001.400) says
// it two ways: "Prompt length exceeds: the prompt length 1614992 must less
// than the maximum input length 1044480" (鸭神0.0 on Discord, DeepSeek
// Harness) and "input token limit is 1048576 (InferHub.ModelArts.81001.400)"
// (#7495, Codex). The first is matched as a prompt's length against the
// maximum input length, so a field's length or the reply's is not taken;
// the second only with InferHub's code after it, as a day's allowance is
// said "input token limit" too.
// The third line is Chinese that names the input rather than the context
// (#4420, MYCF711): a group member's 400 "内容太长了，请精简输入或开启新对话",
// z.ai's code 1261 "Prompt 超长", iFlytek Spark's 10907 "token数量超过上限。
// 对话历史+问题的字数太多，需要精简输入", and "输入长度超过限制" /
// "输入内容超过模型最大token数". Each names what was sent (内容, 输入,
// 提示词, prompt…) beside its length, so "名称超出最大长度" (a field) or
// "输出过长" (the reply) isn't taken; bare "token数量超过上限" isn't either,
// as a day's allowance is said so too.
var tooLongRe = lazyre.New(`(?i)context_length_exceeded|prompt is too long|input is too long|(exceeds?|exceeded|over|beyond)( the)?( model'?s?)?( maximum)? context|context (length|limit|window) (exceeded|is exceeded)|context (window )?(is )?full\b|maximum context length|too many (input |prompt )?tokens|上下文(长度)?(超|过长)|超(过|出)(了)?(模型)?(的)?(最大)?上下文` +
	`|input token count.*exceeds the maximum|maximum prompt length is \d|reduce the length of the messages|maximum allowed input length|longer than the model'?s? context length|available context size|greater than the context length|prompt token count of [\d,]+ exceeds the limit|context window exceeds limit|exceeded model token limit|configured context size|prompt too long|prompt exceeds max length|context_window_exceeded|exceeded (max |maximum )?context length|range of input length should be|token limit exceeded|input tokens? (count )?(exceeds?|exceeded) (the )?(max(imum)? )?limit|prompt length (of )?\d+ (must (be )?less than|exceeds?|is (greater|more|larger) than) (the )?max(imum)? input length|\binput token limit is \d+ \(InferHub\.` +
	`|(内容|输入|文本|提示词?|prompt|问题|对话|消息)(内容|文本)?(长度)?\s*(太长|过长|超长)|字数(太多|过多)` +
	`|(内容|输入|文本|提示词?|prompt|问题|对话|消息)[^，。,.;；!！]{0,12}超(过|出)[^，。,.;；!！]{0,12}(长度|token|令牌|字数)` +
	`|(输入|提示词?|prompt)\s*的?\s*(长度|token|令牌|字数)[^，。,.;；!！]{0,8}超(过|出)`)

// overflowed says a refused request was too long for the model — a
// request error (400, 413, 422) whose words say so.
func overflowed(status int, body []byte) bool {
	// the words are matched decoded, too (#1669): 上下文 escaped as \uXXXX
	return (status == 400 || status == 413 || status == 422) && tooLong(status, string(wordsOf(body)))
}

// tooLong is whether a vendor's error says the conversation no longer
// fits. One about max_tokens is left alone: the reply's allowance, not
// the conversation, is what is too big there, and compacting won't help.
// Nor is a rate limit, however it counts ("Too many tokens, please wait",
// Bedrock's; "tokens per minute"): told the prompt is too long, Claude Code
// compacts, and again after the next one, until it gives up as thrashing.
func tooLong(status int, msg string) bool {
	if status < 400 || status >= 500 || status == http.StatusTooManyRequests {
		return false
	}
	m := strings.ToLower(msg)
	if strings.Contains(m, "max_tokens") || strings.Contains(m, "max_output_tokens") || strings.Contains(m, "max_completion_tokens") {
		return false
	}
	if paceWords.MatchString(msg) {
		return false
	}
	return tooLongRe.MatchString(msg)
}

// paceWords say a limit on how fast or how much, not on one prompt's size,
// in Chinese too (#4420): "内容太长，已达到速率限制" is the momentary cap.
var paceWords = lazyre.New(`(?i)rate.?limit|per (minute|hour|day)|\bTP[MD]\b|please wait|try again later|throttl|速率|频繁|频率|限流|并发|每(秒|分钟|小时|天|日)|稍后(再试|重试)`)

// splitSent tells what of sent, the ms from the request (start) to its
// answering try's body written, was magpie's own work, the tries that
// failed first with their pauses (from the first try's start to this
// one's), and this try's wait for a slot (queued). asked is when the
// request that went out began to (GetConn, UnixNano; 0 when unknown):
// after it is connecting and sending the body, which is neither. #1532:
// OpenCode Go held a try ~100 s before its 503, and the detail called the
// whole of it magpie's.
func splitSent(sent int64, start, firstBegan, began time.Time, asked, queued int64) (own, retried, waited int64) {
	retried = min(max(began.Sub(firstBegan).Milliseconds(), 0), sent)
	waited = min(max(queued, 0), sent-retried)
	own = sent - retried - waited
	if asked > 0 {
		// before the first try, and in this one up to its going out
		before := firstBegan.Sub(start) + time.Unix(0, asked).Sub(began)
		own = min(max(before.Milliseconds()-waited, 0), own)
	}
	if own < 1 {
		// under a ms, still known: a record with none has no split
		own = 1
	}
	return own, retried, waited
}
