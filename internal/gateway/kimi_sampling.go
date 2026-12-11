package gateway

import (
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/toolschema"
	"github.com/yetone/magpie/internal/provider"
)

// Kimi's servers that lock their sampling: temperature and top_p left out.

// kimiLockedSampling is body without temperature and top_p when the model's
// server locks them to one value: since kimi-k2.5 every kimi-kX.Y on both
// Kimi platforms (Moonshot's API and a Kimi Code membership's), Kimi
// Code's own kimi-for-coding and k3*, and the same models on Volcengine
// Ark, whose coding plan serves kimi-kX.Y behind hosts the preset's plans
// and a provider added by hand both reach (#4495: 400 "Volcengine Ark:
// `temperature` only 1 is allowed for this model"). A client that sends
// its own defaults — VS Code Copilot's chat sends temperature 0.1 and
// top_p 1 — is refused 400 "invalid temperature: only 1 is allowed for
// this model" before any token is read (a K2.5/K2.6 with thinking off
// takes only 0.6), and the whole request fails. Left out, the server
// fills in the value the model and mode want, so no number is written
// here. Models that take a range — moonshot-v1-*, kimi-k2-0905-preview,
// kimi-k2-thinking, kimi-latest — keep what the user set, as does anyone
// not served by Moonshot or Ark.
//
// Kimi Work's plugin (kimi-work) serves Work's models at Kimi's own
// agent-gw, which locks them the same way: Work's menu names them k3-agent,
// k3d1-agent (K3.1 Pro) and k2d8-preview (K2.8), and an agent's own
// temperature failed every request ("kimi work 插件要求temperature 必须为1",
// ousfifty on X). The plugin's address is plugin://kimi-work, so the host
// checks above can't see it: the plugin's id says it.
func kimiLockedSampling(p provider.Provider, to provider.Protocol, body []byte) []byte {
	if !toolschema.IsKimi(p, to) && !media.IsArk(p) && p.PluginProvider() != "kimi-work" {
		return body
	}
	if !kimiLockedSamplingModel(fastjson.TopGet(body, "model").String()) {
		return body
	}
	return withoutFields(body, "temperature", "top_p")
}

// kimiLockedSamplingModel is whether the model's server locks temperature
// and top_p: kimi-for-coding* and k3* on Kimi Code, and kimi-k2.5 and
// later (kimi-k2.6, kimi-k3, …) on either platform. Kimi Work writes the
// version's dot as a d (k2d8-preview is K2.8, k3d1-agent K3.1). A leading
// "vendor/" is ignored.
func kimiLockedSamplingModel(model string) bool {
	m := strings.ToLower(model)
	if i := strings.LastIndexByte(m, '/'); i >= 0 {
		m = m[i+1:]
	}
	if strings.HasPrefix(m, "kimi-for-coding") {
		return true
	}
	v, ok := strings.CutPrefix(m, "kimi-k")
	if !ok {
		if v, ok = strings.CutPrefix(m, "k"); !ok {
			return false
		}
	}
	major, rest := toolschema.LeadingInt(v)
	if major < 0 {
		return false
	}
	if major != 2 {
		return major >= 3
	}
	if !strings.HasPrefix(rest, ".") && !strings.HasPrefix(rest, "d") {
		return false // kimi-k2-thinking, kimi-k2-0905-preview
	}
	minor, _ := toolschema.LeadingInt(rest[1:])
	return minor >= 5
}
