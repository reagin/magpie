package droid

import (
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/store"

	"github.com/tidwall/gjson"
	"github.com/tidwall/jsonc"
	"github.com/yetone/magpie/internal/settings"
)

// droidGateway is how the id of a model magpie wrote into droid's
// settings begins.
const droidGateway = "custom:magpie/"

// CallSettings are a session's settings as its calls are read.
type CallSettings struct {
	Model string      `json:"model"`
	Usage *droidUsage `json:"tokenUsage"`
}

// CustomBases are the baseUrl of each custom model in droid's
// settings, by its id ("custom:<id>").
func CustomBases() map[string]string {
	out := map[string]string{}
	raw, err := os.ReadFile(filepath.Join(FactoryDir(), "settings.json"))
	if err != nil {
		return out
	}
	gjson.GetBytes(jsonc.ToJSONInPlace(raw), "customModels").ForEach(func(_, v gjson.Result) bool {
		if id := v.Get("id").String(); id != "" {
			out[id] = v.Get("baseUrl").String()
		}
		return true
	})
	return out
}

// ViaGateway is whether droid sent a model's calls through magpie's
// gateway: one of magpie's own entries, or a custom model whose baseUrl
// is the gateway's port on this computer.
func ViaGateway(model string, customs map[string]string) bool {
	if strings.HasPrefix(model, droidGateway) {
		return true
	}
	base, ok := customs[model]
	if !ok || !store.LoopbackURL(base) {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return false
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	for _, a := range []string{settings.GatewayAddr(), settings.SavedAddr()} {
		if _, p, err := net.SplitHostPort(a); err == nil && p == port {
			return true
		}
	}
	return false
}
