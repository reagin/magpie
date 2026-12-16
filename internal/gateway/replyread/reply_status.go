package replyread

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/platform/lazyre"
)

// Whole reads a whole reply, not streamed, once: whether it is a
// refusal with nothing said (refusedReply), and whether it is a turn
// ended with nothing in it at all — no text, no reasoning, no call — as
// a stream's EventEmptyEnd is (#6712).
func Whole(b []byte) (msg string, refused, empty bool) {
	var v struct {
		// Anthropic's
		StopReason  string          `json:"stop_reason"`
		StopDetails json.RawMessage `json:"stop_details"`
		Content     []Part          `json:"content"`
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
		Output []Part `json:"output"`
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
	none := func(ps []Part) bool {
		return !slices.ContainsFunc(ps, Part.Said)
	}
	if r, ok := FilterReasons[v.StopReason]; ok && r == "refusal" && none(v.Content) {
		return RefusedDetail(r, v.StopDetails), true, false
	}
	for _, c := range v.Choices {
		if r, ok := FilterReasons[c.FinishReason]; ok && (c.Message.Content == nil || c.Message.Content == "") && len(c.Message.ToolCalls) == 0 {
			return RefusedNote(r), true, false
		}
	}
	if d := v.IncompleteDetails; v.Status == "incomplete" && d != nil && none(v.Output) {
		if r, ok := FilterReasons[d.Reason]; ok {
			return RefusedNote(r), true, false
		}
	}
	if r, ok := FilterReasons[v.PromptFeedback.BlockReason]; ok {
		return RefusedNote(r), true, false
	}
	for _, c := range v.Candidates {
		if r, ok := FilterReasons[c.FinishReason]; ok && len(c.Content.Parts) == 0 {
			return RefusedNote(r), true, false
		}
	}
	switch {
	case EndsEmptyAnthropic(v.StopReason):
		empty = none(v.Content)
	case len(v.Choices) > 0:
		empty = true
		for _, c := range v.Choices {
			m := c.Message
			if !EndsEmptyChat(c.FinishReason) || m.Content != nil && m.Content != "" || len(m.ToolCalls) > 0 || m.ReasoningContent != "" || m.Reasoning != "" || m.ReasoningText != "" {
				empty = false
			}
		}
	case v.Status == "completed" && v.Output != nil:
		empty = none(v.Output)
	case len(v.Candidates) > 0:
		empty = true
		for _, c := range v.Candidates {
			if !EndsEmptyGemini(c.FinishReason) || slices.ContainsFunc(c.Content.Parts, geminiPartSays) {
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

// HTTPSaid is a status an error's words name as one, "(HTTP 503)" or
// "（HTTP 503）": a plugin that can't fail its 200 any more puts its
// upstream's status in its message (mycf_711's wps-lingxi rows,
// "灵犀上游返回 AIError：AI服务异常（上游暂时不可用，可重试）（HTTP 503）").
var HTTPSaid = lazyre.New(`[(（]\s*HTTP\s*(429|5\d\d)\s*[)）]`)

// StreamStatus is the status an error in a stream stands for, as a vendor
// would have answered it before streaming.
func StreamStatus(msg string) int {
	l := strings.ToLower(msg)
	switch {
	case strings.Contains(msg, claude.TUIErrLead):
		// magpie's own TUI refusal/startup error relayed in a stream is
		// never an upstream quota, credit, or rate-limit refusal even
		// when the quoted screen mentions a usage limit
		return http.StatusBadGateway
	case failwords.TooLong(http.StatusBadRequest, msg):
		// before the quota words: the ChatGPT backend's response.failed
		// for a Codex conversation past the model's window says
		// "context_length_exceeded", whose "exceeded" read as a rate
		// limit, and the same request was sent again and again (#1944)
		return 400
	case strings.Contains(l, "overloaded"):
		return 529
	case failwords.Demanded(failwords.Of([]byte(msg))):
		// the vendor too busy for anyone just now ("We're experiencing
		// high demand right now … or upgrade to a monthly subscription"),
		// as overloaded, never a 402 (煮酒 on Discord, 12-07)
		return 529
	case failwords.Credit.Match(failwords.Of([]byte(msg))) && !strings.Contains(l, "rate"):
		// the words without a plugin's own (pluginGloss): AutoClaw's
		// "credits route" is how the plugin checked the sign-in
		return 402
	case strings.Contains(l, "rate_limit"), strings.Contains(l, "rate limit"), strings.Contains(l, "too many"), failwords.QuotaSaid(msg):
		return 429
	case failwords.Unserved.MatchString(msg):
		return 400
	case strings.Contains(l, "invalid"), strings.Contains(l, "context_length"), strings.Contains(l, "too long"):
		return 400
	}
	return 502
}
