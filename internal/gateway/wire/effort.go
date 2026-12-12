package wire

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

// SentAt is where a translated request leaves the reasoning it was built
// at, for the log (wireEffortOf); Set says it was.
type SentAt struct {
	Effort string
	Set    bool
	// Tier: the service tier the try's request went out at, whichever
	// path sent it (noteWireTier)
	Tier string
	// Model: the model id the plugin the try went to said it sent its
	// vendor (NoteSentModel)
	Model string
	// Gemini: the try asks a Gemini model, whose builder says the level in
	// its own fields, read from the body as it goes out (NoteSentLevel)
	Gemini bool
}

type SentAtKey struct{}

// WithSentAt is ctx carrying w, which forwardTranslated fills.
func WithSentAt(ctx context.Context, w *SentAt) context.Context {
	return context.WithValue(ctx, SentAtKey{}, w)
}

// NoteSentLevel leaves, where the request's context has a place for it,
// the thinking level the body of a try to a Gemini model names as it goes
// out (#7400). Gemini's builders say a level of their own — a Gemini 3
// Pro asked medium thinks at high, none and minimal at low, xhigh on
// Gemini 3's OpenAI-compatible API goes as high — and a Gemini on an
// Anthropic or Chat relay is fitted to its levels (geminiLevelBody); the
// log said the effort asked while another went. Read after the user's own
// fields are in (WithExtraBody), so what the log says is what left. A
// body naming no level (a budget, the model's own) leaves what was noted
// at build. A plugin is told the effort itself (provider.WithEffort), and
// its body is not what its vendor gets.
func NoteSentLevel(ctx context.Context, p provider.Provider, to provider.Protocol, body []byte) {
	w, _ := ctx.Value(SentAtKey{}).(*SentAt)
	if w == nil || !w.Gemini || p.IsPlugin() {
		return
	}
	if e, ok := GeminiSentLevel(to, body); ok {
		w.Effort, w.Set = e, true
	}
}

// GeminiSentLevel is the thinking level a body to a Gemini model names,
// where each API puts it, in the log's words: generateContent's
// generationConfig.thinkingConfig.thinkingLevel (Code Assist's under its
// request), the OpenAI-compatible API's extra_body thinking_config or
// reasoning_effort, an Anthropic relay's output_config.effort unless
// thinking is off. false when it names none of the levels.
func GeminiSentLevel(to provider.Protocol, body []byte) (string, bool) {
	var v gjson.Result
	switch to {
	case provider.Gemini:
		v = fastjson.TopValue(body, "generationConfig").Get("thinkingConfig.thinkingLevel")
	case provider.CodeAssist:
		v = fastjson.TopValue(body, "request").Get("generationConfig.thinkingConfig.thinkingLevel")
	case provider.Chat:
		google := fastjson.TopValue(body, "extra_body").Get("google")
		tc := google.Get("thinking_config")
		if !tc.Exists() {
			tc = google.Get("thinkingConfig")
		}
		if v = tc.Get("thinking_level"); !v.Exists() {
			v = tc.Get("thinkingLevel")
		}
		if !v.Exists() && !tc.Exists() {
			v = fastjson.TopValue(body, "reasoning_effort")
		}
	case provider.Anthropic:
		if fastjson.TopValue(body, "thinking").Get("type").String() == "disabled" {
			return "", false
		}
		v = fastjson.TopValue(body, "output_config").Get("effort")
	}
	if v.Type != gjson.String {
		return "", false
	}
	e := strings.ToLower(strings.TrimSpace(v.String()))
	return e, slices.Contains(provider.Levels, e)
}

// NoteSentModel leaves, where the request's context has a place for it, the
// model id a plugin's answer res says it sent its vendor
// (provider.SentModelHeader). Only a plugin is taken at its word: a vendor
// or a relay naming one is not what magpie sent.
func NoteSentModel(ctx context.Context, p provider.Provider, res *http.Response) {
	if res == nil || !p.IsPlugin() {
		return
	}
	m := strings.TrimSpace(res.Header.Get(provider.SentModelHeader))
	res.Header.Del(provider.SentModelHeader)
	w, _ := ctx.Value(SentAtKey{}).(*SentAt)
	if w == nil || m == "" || len(m) > 200 {
		return
	}
	w.Model = m
}

// SentName is the model id a try went out under, when it is another than
// model, the id magpie asked it for: what the plugin said it sent, else the
// name the user gave the model upstream (sentAs, provider.SentNameOnIn).
func SentName(model, plugin, sentAs string) string {
	if w := cmp.Or(plugin, sentAs); w != model {
		return w
	}
	return ""
}
