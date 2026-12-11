package media

import (
	"cmp"
	"encoding/json"
	"strings"

	"github.com/yetone/magpie/internal/provider"
)

// xaiHost is whether p is a provider set up with a key for xAI's own API.
func XAIHost(p provider.Provider) bool {
	return p.Account == nil && !p.IsRemoteMagpie() && p.VendorHost() == "api.x.ai"
}

// filmsXAI is whether p makes model's videos at xAI's own API, as a Grok
// subscription's backend does: xAI starts a grok-imagine-video* at
// /v1/videos/generations, answers with its request_id and says how it goes
// at /v1/videos/<request_id> (docs.x.ai, Video Generation). It has no
// OpenAI-shaped POST /v1/videos: that answers 404 "No handler found on
// route". Its video models were listed as image models until their ids
// were read as video ones (iceloon on X).
func filmsXAI(p provider.Provider, model string) bool {
	return XAIHost(p) && strings.HasPrefix(model, GrokVideoFamily)
}

// dashScope reports whether p is Alibaba Cloud's Model Studio (DashScope,
// Bailian, Qwen Cloud): Qwen's presets, or one of its hosts given as a
// custom provider.
func DashScope(p provider.Provider) bool {
	switch p.VendorPreset() {
	case "qwen", "qwen-cn", "qwen-token-plan", "bailian-token-plan", "alibaba-token-plan", "qwencloud", "qwencloud-token-plan":
		return true
	}
	h := p.VendorHost()
	return strings.HasPrefix(h, "dashscope") && strings.HasSuffix(h, ".aliyuncs.com") ||
		strings.HasSuffix(h, ".maas.aliyuncs.com") || h == "maas.qianwenaiapi.com" || strings.HasSuffix(h, ".maas.qianwenaiapi.com") ||
		h == "maas.qwencloudapi.com" || strings.HasSuffix(h, ".maas.qwencloudapi.com")
}

// drawsWorkBuddy is whether p is a WorkBuddy plan, the China build's or
// WorkBuddy AI's: the built-in's, or the WorkBuddy plugin's.
func DrawsWorkBuddy(p provider.Provider) bool {
	return IsWorkBuddy(p) && p.Base(provider.Chat) != ""
}

// arkMedia is whether p's images and videos are asked in Volcengine Ark's
// format: the user picked it (provider.MediaArk), or left the format on
// auto and p is at Ark's own host (isArk). A relay's host never makes it
// Ark, and one set to OpenAI's format is never asked in Ark's.
func ArkMedia(p provider.Provider) bool {
	switch p.MediaAPI {
	case provider.MediaArk:
		return !p.IsRemoteMagpie()
	case provider.MediaOpenAI:
		return false
	}
	return IsArk(p)
}

// dashScopeRoot is the host's root the native API is under: the base given
// with its compatible-mode, Anthropic or native path cut off.
func DashScopeRoot(p provider.Provider) string {
	base := strings.TrimRight(p.Base(provider.Chat), "/")
	if base == "" {
		base = strings.TrimRight(p.Base(provider.Anthropic), "/")
	}
	for _, cut := range []string{"/compatible-mode/", "/apps/", "/api/v1"} {
		if i := strings.Index(base, cut); i >= 0 {
			return base[:i]
		}
	}
	return base
}

// dashScopeSaid is a DashScope error's words, {"code", "message"}, or "".
func DashScopeSaid(b []byte) string {
	var e struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &e) != nil || e.Code == "" && e.Message == "" {
		return ""
	}
	if e.Code == "" {
		return e.Message
	}
	return e.Message + " (" + e.Code + ")"
}

// drawsGrok is whether p is a Grok subscription, which draws at the Imagine
// API of the backend Grok Build talks to: the built-in's, or the Grok
// plugin's, which signs what it is sent there as the built-in does.
func DrawsGrok(p provider.Provider) bool {
	return p.Account != nil && (p.Account.Agent == "grok" || p.PluginProvider() == "grok") && p.Base(provider.Responses) != ""
}

// filmsWorkBuddy is whether p is a WorkBuddy plan, whose video models are
// those its config lists.
func FilmsWorkBuddy(p provider.Provider) bool { return DrawsWorkBuddy(p) }

// isWorkBuddy is whether p is a WorkBuddy account, either build's: the
// built-in's, or the WorkBuddy plugin's.
func IsWorkBuddy(p provider.Provider) bool {
	if p.Account == nil {
		return false
	}
	id := p.PluginProvider()
	if id == "" {
		id = p.Account.Agent
	}
	return id == "workbuddy" || id == provider.WorkBuddyAIID
}

// isArk is a provider at Volcengine Ark (ark.<region>.volces.com): the
// preset's plans or a provider added by hand on pay-as-you-go.
var IsArk = func(p provider.Provider) bool {
	for _, base := range []string{p.Base(provider.Chat), p.Base(provider.Responses)} {
		if h := provider.HostOf(base); strings.HasPrefix(h, "ark.") && strings.HasSuffix(h, ".volces.com") {
			return true
		}
	}
	return false
}

// arkRoot is the root Ark's images and video tasks are under at p: the
// images and videos URL the user gave (provider.MediaBase), else its
// Responses or chat base, as Ark serves them beside its chat.
func ArkRoot(p provider.Provider) string {
	return cmp.Or(p.MediaBase(), strings.TrimRight(p.Base(provider.Responses), "/"), strings.TrimRight(p.Base(provider.Chat), "/"))
}
