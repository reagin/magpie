package gateway

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/platform/lazyre"
)

// refusedStatus is what a refusal with nothing said is answered as: a
// request the agent is told not to send again as it is, rather than a
// reply that looks whole but empty, which Codex asks for again and again,
// each time paying for the prompt (#248).
const refusedStatus = http.StatusBadRequest

// filterReasons are how a vendor says its safety filter stopped the reply:
// Anthropic's stop_reason, OpenAI's finish_reason and incomplete reason,
// an OpenAI or Azure error's code, Factory's error code, and Gemini's
// finishReason and blockReason.
var filterReasons = map[string]string{
	"refusal":                  "refusal",
	"content_filter":           "content_filter",
	"content-filter":           "content_filter",
	"content_policy_violation": "content_filter",
	// Factory's usage policy check, a 403 whose code droid 0.245.0 tells
	// apart from an account's 403 the same way (the Factory plugin keeps
	// the code on the error it hands magpie): handed on as its 403, the
	// agent took it for a failed sign-in (sweanng on Discord, ZCode:
	// "Provider authentication failed", reason=auth_failed status=403)
	"content_policy_rejected": "content_policy_rejected",
	// InternLM's content safety filter code and error type:
	// {"type":"content_check_error","code":"content_check_rejected"}
	"content_check_rejected": "content_filter",
	"content_check_error":    "content_filter",
	// StepFun's error type, its filter refusing with an HTTP 451 (#5089):
	// read from the error object, the refusal is the request's, and the
	// group's next member is asked rather than the 451 handed on
	"censorship_blocked": "censorship_blocked",
	// Zhipu's finish_reason when its filter stops GLM's reply, and
	// DashScope's error code when Alibaba's stops Qwen's: both after the
	// reasoning went to the agent, which had it end there (yhwangl on X)
	"sensitive":              "sensitive",
	"data_inspection_failed": "data_inspection_failed",
	"DataInspectionFailed":   "data_inspection_failed",
	"SAFETY":                 "safety",
	"PROHIBITED_CONTENT":     "safety",
	"BLOCKLIST":              "safety",
	"SPII":                   "safety",
	"IMAGE_SAFETY":           "safety",
}

// finishFailed is what a 200 stream the vendor ends with finish_reason
// "error" (#2471) says of itself, in the failure the hold keeps: the turn
// failed, as the word says, and the group's next member answers it, while
// taken for content it reached the agent and the try stood as a success.
const finishFailed = `the reply ended with finish_reason "error"`

// emptyCompleted is what a 200 Responses stream the vendor ends with a
// response.completed that named its output empty and its usage zero
// (#2471, MurmuredVelpro) says of itself, in the failure the hold keeps:
// the turn was answered with nothing, as a translated reply that said
// nothing and counted nothing is (repliesCounted, #2086), and the
// group's next member answers it, while taken for a reply's end it
// reached the agent as a completed turn and the try stood as a success.
// One that counted a token stays a reply, as Claude's own empty end_turn
// does; one that names neither field is taken as it came, a relay's
// completed carrying neither — the fields said are what is read.
const emptyCompleted = `the reply completed with nothing in it and counted no tokens`

// outputEmpty tells whether a Responses reply named its output as carrying
// nothing: an empty list, or null — the field said, not left out.
func outputEmpty(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return string(raw) == "null" || string(raw) == "[]"
}

// refusedNote is what a refusal is noted as: the vendor's own reason.
func refusedNote(reason string) string {
	return "safety filter: " + reason
}

// refusedDetail is a refusal's note with what Anthropic's classifier said
// of it in stop_details, when it said anything (#1768: which of cyber,
// bio, frontier_llm… it was, for a user to tell one refusal from
// another): its category as given, unknown ones too, and its
// explanation, the vendor's own words, kept to a line. None is made up
// when it gave none.
func refusedDetail(reason string, details json.RawMessage) string {
	var d struct {
		Category    *string `json:"category"`
		Explanation *string `json:"explanation"`
	}
	note := refusedNote(reason)
	if len(details) == 0 || json.Unmarshal(details, &d) != nil {
		return note
	}
	var said []string
	if d.Category != nil && strings.TrimSpace(*d.Category) != "" {
		said = append(said, "category "+strings.TrimSpace(*d.Category))
	}
	if d.Explanation != nil && strings.TrimSpace(*d.Explanation) != "" {
		e := strings.Join(strings.Fields(*d.Explanation), " ")
		if r := []rune(e); len(r) > 200 {
			e = string(r[:200]) + "…"
		}
		said = append(said, e)
	}
	if len(said) == 0 {
		return note
	}
	return note + " (" + strings.Join(said, ": ") + ")"
}

// errorCode is an error's code, or its type when it has none.
func errorCode(raw json.RawMessage) string {
	var e struct {
		Code any    `json:"code"`
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return ""
	}
	if c, ok := e.Code.(string); ok && c != "" {
		return c
	}
	if c := errorCodeText(e.Code); len(c) > 3 {
		// a vendor's own number, no HTTP status: SenseTime's 100041,
		// which its type alone (invalid_request_error) doesn't tell from
		// any other 400 (codedRefusals)
		return c
	}
	return e.Type
}

// errorCodeText is an error's code as text: a string as it is, a whole
// number in decimal (SenseTime's "code":100041), "" for anything else.
func errorCodeText(code any) string {
	switch c := code.(type) {
	case string:
		return c
	case float64:
		if c == math.Trunc(c) && math.Abs(c) < 1e15 {
			return strconv.FormatInt(int64(c), 10)
		}
	}
	return ""
}

// policyCode is an error code that names the vendor's usage policy:
// OpenAI's bio_policy ("This content was flagged for possible biological
// risk"), cyber_policy and the like (#248).
var policyCode = lazyre.New(`^[a-z]+_policy$`)

// sensitiveCode is how Volcengine Ark's errors say its filter refused the
// input or the reply: InputTextSensitiveContentDetected,
// OutputTextSensitiveContentDetected, SensitiveContentDetected and the
// image and video kinds of them.
var sensitiveCode = lazyre.New(`SensitiveContentDetected$`)

// codedRefusals are the refusals a vendor names by an error code that is
// no refusal alone: each counts only with the vendor's own words in the
// error's own message, so another vendor's same code, or a 400 that
// quotes the words, is not one. The code is read as errorCodeText reads
// it, or the error's type when it has none.
var codedRefusals = []struct {
	code   string
	words  *lazyre.RE
	reason string // what the refusal's note names
}{
	// Zhipu's: "系统检测到输入或生成内容可能包含不安全或敏感内容"
	{"1301", lazyre.New(`敏感`), "sensitive"},
	// OpenAI's prompt held to its usage policy, rather than malformed
	{"invalid_prompt", lazyre.New(`(?i)flagged|usage polic`), "invalid_prompt"},
	// SenseTime's content safety check, at Raccoon (商汤小浣熊) and
	// SenseNova, in an HTTP 400: {"error":{"code":100041,"message":
	// "Inappropriate input/output rejected for security reasons",
	// "type":"invalid_request_error"}}, the provider's name before the
	// words as magpie keeps them. The same request sent again was
	// answered: it is the request's content, not the account
	{"100041", lazyre.New(`(?i)\binappropriate input/output\b`), "100041"},
}

// codedRefusal is the reason of the refusal in codedRefusals that an
// error with code (its type when it has none) and its own message msg is.
func codedRefusal(code, msg string) (string, bool) {
	for _, r := range codedRefusals {
		if r.code == code && r.words.MatchString(msg) {
			return r.reason, true
		}
	}
	return "", false
}

// magpieRefusedLine is the line another magpie ends its error with when
// its member's safety filter refused the request and nobody there
// answered it (refusalTold, refusedError): "magpie: <model> refused this
// request (safety filter: <code>) via <provider>", in a 400 with no code
// of its own. Its code is the submatch.
var magpieRefusedLine = lazyre.New(`(?:^|\n)magpie: [^\n]* refused this request \(safety filter: ([^)\s]+)\) via `)

// policyRefusal tells whether an error — an error object, a body holding
// one, or a stream's error event — is the vendor's safety filter refusing
// the request: Azure's content_filter, OpenAI's content_policy_violation,
// bio_policy and invalid_prompt flagged as against its usage policy. It is
// not the request at fault, as another 400 is: another account or model
// may answer it (#248).
func policyRefusal(raw []byte) (string, bool) {
	if said, ok := nimScreened(raw); ok {
		return refusedNote("content_safety") + " — " + said, true
	}
	var e struct {
		Code    any    `json:"code"`
		Type    string `json:"type"`
		Message string `json:"message"`
		Error   *struct {
			Code    any    `json:"code"`
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return "", false
	}
	code, typ, msg := e.Code, e.Type, e.Message
	if e.Error != nil {
		code, typ, msg = e.Error.Code, e.Error.Type, e.Error.Message
	}
	c, _ := code.(string)
	if c == "" {
		c = typ
	}
	coded := errorCodeText(code)
	if coded == "" {
		coded = typ
	}
	note := func(reason string) (string, bool) {
		if msg = strings.TrimSpace(msg); msg != "" {
			// long enough for the vendor's own advice after its words:
			// Factory's "start a new session…" and OpenAI's Daybreak
			// link were cut off at 300
			if len(msg) > 1000 {
				msg = msg[:1000] + "…"
			}
			return refusedNote(reason) + " — " + msg, true
		}
		return refusedNote(reason), true
	}
	switch r, ok := filterReasons[c]; {
	case ok:
		return note(r)
	case policyCode.MatchString(c), sensitiveCode.MatchString(c):
		return note(c)
	case strings.TrimSpace(msg) == highRiskRefusal:
		return note("high risk")
	}
	if reason, ok := codedRefusal(coded, msg); ok {
		return note(reason)
	}
	if m := magpieRefusedLine.FindStringSubmatch(msg); m != nil {
		// another magpie's refusal (a remote magpie a provider points
		// at): its member's filter refused, which is about the content,
		// not this account, as every refusal is (Winnie7572 on X: the
		// group ended at it). Its member's words go on, without its line.
		msg, _, _ = strings.Cut(msg, magpieSays)
		return note(m[1])
	}
	return "", false
}

// nimScreenedWords are NVIDIA NIM's whole message when its content safety
// screening turns the request's input away, with HTTP 422: "input
// rejected by content safety screening" (till on Discord, a speed group's
// thinkingmachines/finkling-2-small member). The input is refused, not the
// key: another member's model may answer it.
var nimScreenedWords = lazyre.New(`(?i)^input rejected by content safety screening\.?$`)

// nimScreened is NVIDIA NIM's screening refusal (nimScreenedWords) and its
// words, read from the error's own message only: NVIDIA's problem+json
// detail ({"type":"about:blank","title":…,"status":422,"detail":…}, as its
// gateway answers), FastAPI's detail, an OpenAI error object's message or
// a bare error string. Only that message, whole: a 422 with other words,
// or a body that quotes them elsewhere (an input echo, an answer), is not
// one.
func nimScreened(raw []byte) (string, bool) {
	if !gjson.ValidBytes(raw) {
		return "", false
	}
	v := gjson.ParseBytes(raw)
	if !v.IsObject() {
		return "", false
	}
	for _, k := range []string{"detail", "message", "error.message", "error"} {
		m := v.Get(k)
		if m.Type != gjson.String {
			continue
		}
		if said := strings.TrimSpace(m.String()); nimScreenedWords.MatchString(said) {
			return said, true
		}
	}
	return "", false
}

// highRiskRefusal is an error's whole message that is a refusal with no
// code beside it (#2400, Jichao: what the agent showed, the vendor not
// known). It says the request was turned away, not the account, so it goes
// to the next candidate as other refusals do and rests nobody. Only an
// error's own message is matched, and only whole: an answer quoting it is
// an answer.
const highRiskRefusal = "The request was rejected because it was considered high risk"

// filterRefused is a stream's error event (its data) as an Event carries
// it when it is the vendor's safety filter refusing the request: its code
// (refusedCode), status refusedStatus, and an error of the request's own
// (Said) with that code. A client answered whole is then told it as a 400
// refusal, which the hold reads as one (policyRefusal) and asks the next
// account, resting nobody; without the status it was answered 502
// api_error, asked again on every account, and each one rested (#3274: a
// Codex account's response.failed cyber_policy, its error with no type).
// A code policyRefusal doesn't know as a refusal goes as content_filter,
// for the hold to know it still. Not a refusal, it is "", 0 and nil.
func filterRefused(data string) (string, int, json.RawMessage) {
	code := refusedCode(data)
	if code == "" {
		return "", 0, nil
	}
	said := code
	c, _ := json.Marshal(map[string]string{"code": code})
	if _, ok := policyRefusal(c); !ok {
		said = "content_filter"
	}
	b, _ := json.Marshal(map[string]any{"error": map[string]string{"type": "invalid_request_error", "code": said}})
	return code, refusedStatus, b
}

// refusedCode is the code of a stream's error event (its data) when it is
// the vendor's safety filter refusing, for a translation of it to keep:
// said in another protocol as only its message, ChatGPT's bio_policy read
// to Claude Code as any failure, and the account was set aside for it
// rather than the next asked as after a refusal (#248).
func refusedCode(data string) string {
	var v struct {
		Error    json.RawMessage `json:"error"`
		Response struct {
			Error json.RawMessage `json:"error"`
		} `json:"response"`
	}
	if json.Unmarshal([]byte(data), &v) != nil {
		return ""
	}
	for _, raw := range []json.RawMessage{v.Response.Error, v.Error, json.RawMessage(data)} {
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		if _, ok := policyRefusal(raw); ok {
			if c := errorCode(raw); c != "" && c != "error" {
				return c
			}
			return "content_filter"
		}
	}
	return ""
}

// refusedReply tells whether a whole reply, not streamed, is the vendor's
// safety filter refusing with nothing said: Anthropic's stop_reason
// "refusal", Chat's finish_reason "content_filter", Responses' incomplete
// for content_filter, Gemini's SAFETY — with no text or call in it.
func refusedReply(b []byte) (string, bool) {
	msg, refused, _ := readWhole(b)
	return msg, refused
}
