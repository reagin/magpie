package gateway

import (
	"bytes"
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

// readWhole reads a whole reply, not streamed, once: whether it is a
// refusal with nothing said (refusedReply), and whether it is a turn
// ended with nothing in it at all — no text, no reasoning, no call — as
// a stream's eventEmptyEnd is (#6712).
func readWhole(b []byte) (msg string, refused, empty bool) {
	var v struct {
		// Anthropic's
		StopReason  string          `json:"stop_reason"`
		StopDetails json.RawMessage `json:"stop_details"`
		Content     []streamPart    `json:"content"`
		// Chat's
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content          any    `json:"content"`
				ToolCalls        []any  `json:"tool_calls"`
				ReasoningContent string `json:"reasoning_content"`
				Reasoning        string `json:"reasoning"`
				ReasoningText    string `json:"reasoning_text"`
			} `json:"message"`
		} `json:"choices"`
		// Responses'
		Status            string `json:"status"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Output []streamPart `json:"output"`
		// Gemini's
		Candidates []struct {
			Content struct {
				Parts []json.RawMessage `json:"parts"`
			} `json:"content"`
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
	}
	if json.Unmarshal(b, &v) != nil {
		return "", false, false
	}
	none := func(ps []streamPart) bool {
		return !slices.ContainsFunc(ps, streamPart.said)
	}
	if r, ok := filterReasons[v.StopReason]; ok && r == "refusal" && none(v.Content) {
		return refusedDetail(r, v.StopDetails), true, false
	}
	for _, c := range v.Choices {
		if r, ok := filterReasons[c.FinishReason]; ok && (c.Message.Content == nil || c.Message.Content == "") && len(c.Message.ToolCalls) == 0 {
			return refusedNote(r), true, false
		}
	}
	if d := v.IncompleteDetails; v.Status == "incomplete" && d != nil && none(v.Output) {
		if r, ok := filterReasons[d.Reason]; ok {
			return refusedNote(r), true, false
		}
	}
	if r, ok := filterReasons[v.PromptFeedback.BlockReason]; ok {
		return refusedNote(r), true, false
	}
	for _, c := range v.Candidates {
		if r, ok := filterReasons[c.FinishReason]; ok && len(c.Content.Parts) == 0 {
			return refusedNote(r), true, false
		}
	}
	switch {
	case endsEmptyAnthropic(v.StopReason):
		empty = none(v.Content)
	case len(v.Choices) > 0:
		empty = true
		for _, c := range v.Choices {
			m := c.Message
			if !endsEmptyChat(c.FinishReason) || m.Content != nil && m.Content != "" || len(m.ToolCalls) > 0 || m.ReasoningContent != "" || m.Reasoning != "" || m.ReasoningText != "" {
				empty = false
			}
		}
	case v.Status == "completed" && v.Output != nil:
		empty = none(v.Output)
	case len(v.Candidates) > 0:
		empty = true
		for _, c := range v.Candidates {
			if !endsEmptyGemini(c.FinishReason) || slices.ContainsFunc(c.Content.Parts, geminiPartSays) {
				empty = false
			}
		}
	}
	return "", false, empty
}

// geminiPartSays tells whether a Gemini part has anything in it: text,
// reasoning, or anything that isn't text (a call, an image).
func geminiPartSays(p json.RawMessage) bool {
	var part struct {
		Text string `json:"text"`
	}
	return json.Unmarshal(p, &part) != nil || part.Text != "" || !fastjson.BodyHas(p, `"text"`)
}

// errorReply says whether a reply that came whole under a success status
// is only an error: OpenAI's or Gemini's {"error":{…}}, Anthropic's
// {"type":"error","error":{…}}, a Responses object whose error is set —
// with no reply beside it. msg is what it says (provider.APIError), and
// status what it stands for (streamStatus), as the same error said in a
// stream is read: a relay that answers OpenAI's TPM limit as a 200 fails
// as its 429 would, asked again in a moment, not as a reply that went
// through (monater on Discord).
func errorReply(body []byte) (status int, msg string, ok bool) {
	b := bytes.TrimSpace(body)
	if len(b) == 0 || b[0] != '{' {
		return 0, "", false
	}
	var v struct {
		Error      json.RawMessage `json:"error"`
		Choices    []any           `json:"choices"`
		Content    []any           `json:"content"`
		Candidates []any           `json:"candidates"`
		Output     []any           `json:"output"`
		Status     string          `json:"status"`
	}
	if json.Unmarshal(b, &v) != nil || !fastjson.Carries(v.Error) || len(v.Choices)+len(v.Content)+len(v.Candidates) > 0 ||
		len(v.Output) > 0 && v.Status != "failed" {
		return 0, "", false
	}
	var e struct {
		Message any `json:"message"`
		Type    any `json:"type"`
		Code    any `json:"code"`
		Status  any `json:"status"`
	}
	var said string
	if json.Unmarshal(v.Error, &said) == nil {
		if strings.TrimSpace(said) == "" {
			return 0, "", false
		}
	} else if json.Unmarshal(v.Error, &e) != nil || e.Message == nil && e.Type == nil && e.Code == nil && e.Status == nil {
		return 0, "", false
	}
	if said := namedStatusOf(v.Error); said != 0 {
		// the error names its own status (#4855)
		return said, provider.APIError(b, "the upstream reported an error"), true
	}
	return streamStatus(string(wordsOf(b))), provider.APIError(b, "the upstream reported an error"), true
}

// namedStatus is the status an error carried under a 200 names for
// itself (#4855): its error object's own (namedStatusOf), or, as words
// alone (a reply's error text), the status they name (textStatus). 0
// when it names none.
func namedStatus(body []byte) int {
	var v struct {
		Error json.RawMessage `json:"error"`
	}
	if b := bytes.TrimSpace(body); len(b) > 0 && b[0] == '{' {
		if json.Unmarshal(b, &v) == nil && fastjson.Carries(v.Error) {
			return namedStatusOf(v.Error)
		}
		return 0
	}
	return textStatus(string(body))
}

// namedEventStatus is the status a well-formed stream error event names
// for itself (namedStatusOf), its response's error's first, else its own
// error's; 0 when it names none. Only carriedError read it, for an error
// in a shape its protocol's decoder can't read: an Anthropic event's
// {"type":"error","error":{"type":"permission_error","status":403,…}},
// as the agy-cli plugin ends a stream for an account Google suspended,
// was read by its words as a 502, so the account was not set aside as
// suspended and the request was sent to it again and again (plugins#1563:
// tries=10 in a minute, each a new agy session at Google).
func namedEventStatus(data string) int {
	var v struct {
		Error    json.RawMessage `json:"error"`
		Response struct {
			Error json.RawMessage `json:"error"`
		} `json:"response"`
	}
	if json.Unmarshal([]byte(data), &v) != nil {
		return 0
	}
	return cmp.Or(namedStatusOf(v.Response.Error), namedStatusOf(v.Error))
}

// namedStatusOf is the status an error object names for itself (#4855):
// a plugin that ends an OpenAI-compatible stream after its 200 can only
// say what went wrong in the frame, and the status it names there is the
// routing signal. A number 400–599 on a member of its own, status first,
// then code as Gemini's relays carry it (a string code is not a status);
// else the status its message names in words (textStatus). 0 when it
// names none, when its words say the request is too long (its overflow is
// read from the words, wherever it is said), and for magpie's own words,
// which a magpie relayed to says too (magpieSaid).
func namedStatusOf(errRaw []byte) int {
	if !fastjson.Carries(errRaw) {
		return 0
	}
	var e struct {
		Code    json.RawMessage `json:"code"`
		Status  json.RawMessage `json:"status"`
		Message json.RawMessage `json:"message"`
	}
	var msg string
	if json.Unmarshal(errRaw, &msg) != nil {
		if json.Unmarshal(errRaw, &e) != nil {
			return 0
		}
		json.Unmarshal(e.Message, &msg)
	}
	if magpieSaid(msg) || tooLong(http.StatusBadRequest, msg) {
		return 0
	}
	num := func(raw json.RawMessage) int {
		// a string code ("429", Zhipu's "1113") is the vendor's own
		// code, not a status: json.Number would take a quoted number
		var n json.Number
		if len(raw) == 0 || raw[0] < '0' || raw[0] > '9' || json.Unmarshal(raw, &n) != nil {
			return 0
		}
		if i, err := n.Int64(); err == nil && i >= 400 && i < 600 {
			return int(i)
		}
		return 0
	}
	for _, raw := range []json.RawMessage{e.Status, e.Code} {
		if n := num(raw); n != 0 {
			return n
		}
	}
	return textStatus(msg)
}

// httpSaid is a status an error's words name as one, "(HTTP 503)" or
// "（HTTP 503）": a plugin that can't fail its 200 any more puts its
// upstream's status in its message (mycf_711's wps-lingxi rows,
// "灵犀上游返回 AIError：AI服务异常（上游暂时不可用，可重试）（HTTP 503）").
var httpSaid = lazyre.New(`[(（]\s*HTTP\s*(429|5\d\d)\s*[)）]`)

// textStatus is the status an error's words name (httpSaid), 0 when they
// name none, or say the request is too long, or are magpie's own. Only a
// rate limit or a server's failure is read so: a 4xx a message quotes may
// be about anything it fetched, not the request.
func textStatus(msg string) int {
	if magpieSaid(msg) || tooLong(http.StatusBadRequest, msg) {
		return 0
	}
	m := httpSaid.FindStringSubmatch(msg)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// magpieSaid says an error is in magpie's own words, not an upstream's:
// its loop guard ending a reply, an empty reply, a reasoning loop asked
// again. Said by a magpie this one relays to (a LAN peer) too, they are
// no failure of the account that answered (#4855).
func magpieSaid(msg string) bool {
	return loopGuardMessage(msg) || strings.Contains(msg, emptyReply) || strings.Contains(msg, reloopedError)
}

// streamStatus is the status an error in a stream stands for, as a vendor
// would have answered it before streaming.
func streamStatus(msg string) int {
	l := strings.ToLower(msg)
	switch {
	case strings.Contains(msg, claude.TUIErrLead):
		// magpie's own TUI refusal/startup error relayed in a stream is
		// never an upstream quota, credit, or rate-limit refusal even
		// when the quoted screen mentions a usage limit
		return http.StatusBadGateway
	case tooLong(http.StatusBadRequest, msg):
		// before the quota words: the ChatGPT backend's response.failed
		// for a Codex conversation past the model's window says
		// "context_length_exceeded", whose "exceeded" read as a rate
		// limit, and the same request was sent again and again (#1944)
		return 400
	case strings.Contains(l, "overloaded"):
		return 529
	case demanded(wordsOf([]byte(msg))):
		// the vendor too busy for anyone just now ("We're experiencing
		// high demand right now … or upgrade to a monthly subscription"),
		// as overloaded, never a 402 (煮酒 on Discord, 12-07)
		return 529
	case creditWords.Match(wordsOf([]byte(msg))) && !strings.Contains(l, "rate"):
		// the words without a plugin's own (pluginGloss): AutoClaw's
		// "credits route" is how the plugin checked the sign-in
		return 402
	case strings.Contains(l, "rate_limit"), strings.Contains(l, "rate limit"), strings.Contains(l, "too many"), quotaSaid(msg):
		return 429
	case unservedWords.MatchString(msg):
		return 400
	case strings.Contains(l, "invalid"), strings.Contains(l, "context_length"), strings.Contains(l, "too long"):
		return 400
	}
	return 502
}
