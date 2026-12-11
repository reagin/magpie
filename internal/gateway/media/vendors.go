package media

import (
	"cmp"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/workbuddy"
)

// XAIHost is whether p is a provider set up with a key for xAI's own API.
func XAIHost(p provider.Provider) bool {
	return p.Account == nil && !p.IsRemoteMagpie() && p.VendorHost() == "api.x.ai"
}

// DashScope reports whether p is Alibaba Cloud's Model Studio (DashScope,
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

// DrawsWorkBuddy is whether p is a WorkBuddy plan, the China build's or
// WorkBuddy AI's: the built-in's, or the WorkBuddy plugin's.
func DrawsWorkBuddy(p provider.Provider) bool {
	return IsWorkBuddy(p) && p.Base(provider.Chat) != ""
}

// ArkMedia is whether p's images and videos are asked in Volcengine Ark's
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

// DashScopeRoot is the host's root the native API is under: the base given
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

// DashScopeSaid is a DashScope error's words, {"code", "message"}, or "".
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

// DrawsGrok is whether p is a Grok subscription, which draws at the Imagine
// API of the backend Grok Build talks to: the built-in's, or the Grok
// plugin's, which signs what it is sent there as the built-in does.
func DrawsGrok(p provider.Provider) bool {
	return p.Account != nil && (p.Account.Agent == "grok" || p.PluginProvider() == "grok") && p.Base(provider.Responses) != ""
}

// FilmsWorkBuddy is whether p is a WorkBuddy plan, whose video models are
// those its config lists.
func FilmsWorkBuddy(p provider.Provider) bool { return DrawsWorkBuddy(p) }

// IsWorkBuddy is whether p is a WorkBuddy account, either build's: the
// built-in's, or the WorkBuddy plugin's.
func IsWorkBuddy(p provider.Provider) bool {
	if p.Account == nil {
		return false
	}
	id := p.PluginProvider()
	if id == "" {
		id = p.Account.Agent
	}
	return id == "workbuddy" || id == workbuddy.AIID
}

// IsArk is a provider at Volcengine Ark (ark.<region>.volces.com): the
// preset's plans or a provider added by hand on pay-as-you-go.
var IsArk = func(p provider.Provider) bool {
	for _, base := range []string{p.Base(provider.Chat), p.Base(provider.Responses)} {
		if h := provider.HostOf(base); strings.HasPrefix(h, "ark.") && strings.HasSuffix(h, ".volces.com") {
			return true
		}
	}
	return false
}

// ArkRoot is the root Ark's images and video tasks are under at p: the
// images and videos URL the user gave (provider.MediaBase), else its
// Responses or chat base, as Ark serves them beside its chat.
func ArkRoot(p provider.Provider) string {
	return cmp.Or(p.MediaBase(), strings.TrimRight(p.Base(provider.Responses), "/"), strings.TrimRight(p.Base(provider.Chat), "/"))
}

// minimaxCode is the code MiniMax put at the end of its message: "insufficient
// balance (1008)" is 1008.
var minimaxCode = lazyre.New(`\((\d{3,5})\)\s*$`)

// MinimaxSaid is what MiniMax's answer b says went wrong, and its code: its
// OpenAI-shaped error, or the base_resp its older APIs answer with.
func MinimaxSaid(b []byte) (msg, code string) {
	var e struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
		BaseResp struct {
			StatusCode int    `json:"status_code"`
			StatusMsg  string `json:"status_msg"`
		} `json:"base_resp"`
	}
	if json.Unmarshal(b, &e) != nil {
		return "", ""
	}
	if msg = e.Error.Message; msg == "" && e.BaseResp.StatusCode != 0 {
		return e.BaseResp.StatusMsg, strconv.Itoa(e.BaseResp.StatusCode)
	}
	if m := minimaxCode.FindStringSubmatch(msg); m != nil {
		code = m[1]
	}
	return msg, code
}

// CodeUnlessSaid is " (code)" when msg doesn't end with it already.
func CodeUnlessSaid(msg, code string) string {
	if code == "" || strings.HasSuffix(strings.TrimSpace(msg), "("+code+")") {
		return ""
	}
	return " (" + code + ")"
}

// VendorKey is whether p is an API key of a vendor's own: not a
// subscription's account, another magpie or a plugin
func VendorKey(p provider.Provider) bool {
	return p.Account == nil && !p.IsRemoteMagpie() && !p.IsPlugin()
}

// hostRoot is scheme://host of the first of p's base URLs whose host is
// is's: "" when none is. A vendor's videos API is at its host, whatever
// path the provider chats at.
func hostRoot(p provider.Provider, is func(host string) bool) string {
	for _, base := range []string{p.MediaBase(), p.Base(provider.Chat), p.Base(provider.Anthropic), p.Base(provider.Responses)} {
		u, err := url.Parse(strings.TrimSpace(base))
		if err == nil && u.Host != "" && is(strings.ToLower(u.Host)) {
			return u.Scheme + "://" + u.Host
		}
	}
	return ""
}

// AIStudio is whether p is Google AI Studio's Gemini API, at its
// OpenAI-compatible chat.
func AIStudio(p provider.Provider) bool {
	return provider.HostOf(p.Base(provider.Chat)) == "generativelanguage.googleapis.com"
}

// Vendor is an API vendor whose own key a provider holds when one of its
// base URLs is at the vendor's host. Their videos and images are asked at
// the vendor's own APIs, whatever path the provider chats at.
type Vendor struct {
	// Is is whether host, in lower case, is the vendor's API. Tests point
	// it at a fake server.
	Is func(host string) bool
	// Path is the API's root under the host.
	Path string
}

// Root is the vendor's API p's key is for: "" when none of p's base URLs
// is at the vendor's host.
func (v *Vendor) Root(p provider.Provider) string {
	if root := hostRoot(p, v.Is); root != "" {
		return root + v.Path
	}
	return ""
}

// Key is whether p is an API key of the vendor's own.
func (v *Vendor) Key(p provider.Provider) bool { return VendorKey(p) && v.Root(p) != "" }

// hostsAre is whether a host is one of hosts.
func hostsAre(hosts ...string) func(string) bool {
	return func(h string) bool { return slices.Contains(hosts, h) }
}

// The vendors recognized by their hosts.
var (
	SiliconFlow = &Vendor{Is: hostsAre("api.siliconflow.cn", "api.siliconflow.com"), Path: "/v1"}
	Together    = &Vendor{Is: hostsAre("api.together.xyz", "api.together.ai")}
	Zhipu       = &Vendor{Is: hostsAre("open.bigmodel.cn", "api.z.ai"), Path: "/api/paas/v4"}
	MiniMax     = &Vendor{Is: hostsAre("api.minimax.io", "api.minimaxi.com", "api.minimax.cn")}
	GeminiAPI   = &Vendor{Is: hostsAre("generativelanguage.googleapis.com"), Path: "/v1beta"}
)
