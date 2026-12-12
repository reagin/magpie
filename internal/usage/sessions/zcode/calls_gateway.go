package zcode

import (
	"encoding/json"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sync"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// GatewayMemo is GatewayIDs' last reading, by the stamp of ZCode's
// provider files it was read from.
var GatewayMemo struct {
	sync.Mutex
	Stamp string
	Ids   map[string]bool
}

// GatewayIn is Gateway with ids, one reading of GatewayIDs.
func GatewayIn(ids map[string]bool, id string) bool {
	return opencode.GatewayProvider(id) || id != "" && ids[id]
}

// Providers is what one of ZCode's provider files names: each provider's
// id and base URL, and the digest of the bytes they were read from.
type Providers struct {
	Sum   string
	Bases []Base
}

type Base struct{ ID, URL string }

// ConfigBases are an older ZCode's config.json providers.
func ConfigBases(b []byte) []Base {
	var c struct {
		Provider map[string]struct {
			Options struct {
				BaseURL string `json:"baseURL"`
			} `json:"options"`
		} `json:"provider"`
	}
	if json.Unmarshal(b, &c) != nil {
		return nil
	}
	var out []Base
	for id, p := range c.Provider {
		out = append(out, Base{id, p.Options.BaseURL})
	}
	return out
}

// RuleBases are provider_config.json's rules (ZCode 3.14 and later).
func RuleBases(b []byte) []Base {
	var r struct {
		Config struct {
			ProviderConfigRules struct {
				ProviderRules []struct {
					ProviderID string `json:"providerId"`
					Config     struct {
						API struct {
							BaseURL string `json:"baseUrl"`
						} `json:"api"`
					} `json:"config"`
				} `json:"providerRules"`
			} `json:"providerConfigRules"`
		} `json:"config"`
	}
	if json.Unmarshal(b, &r) != nil {
		return nil
	}
	var out []Base
	for _, p := range r.Config.ProviderConfigRules.ProviderRules {
		if p.ProviderID != "" {
			out = append(out, Base{p.ProviderID, p.Config.API.BaseURL})
		}
	}
	return out
}

// GatewayBase is whether an agent's base URL is this magpie's gateway: http
// or https to this machine (loopback, localhost, or one of its own
// addresses, as a LAN-shared gateway is reached) on the gateway's port, the
// one it listens on (MAGPIE_ADDR) or the one its settings save.
func GatewayBase(base string) bool {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return false
	}
	port := u.Port()
	if port == "" {
		return false // magpie's gateway is never on 80 or 443
	}
	ours := false
	for _, a := range []string{settings.GatewayAddr(), settings.SavedAddr()} {
		if _, p, err := net.SplitHostPort(a); err == nil && p == port {
			ours = true
		}
	}
	if !ours {
		return false
	}
	h := u.Hostname()
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsUnspecified() {
		return true
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
			return true
		}
	}
	return false
}

// Gateway is whether ZCode's provider id is magpie's gateway: the id
// magpie writes, or one whose base URL is this gateway's.
//
// A provider the user added in ZCode by hand, pointed at this magpie's
// gateway, has an id of ZCode's own ("new-provider", whatever its settings
// gave it), not the "magpie" magpie writes. ZCode records that id beside each
// reply, so opencode.GatewayProvider did not know the call for the gateway's, and a
// call the gateway also logged was listed a second time as a local session's
// whenever the two records did not pair by tokens and time
// (jiangshangmuyun on X: one Trae CN DeepSeek call under "new-provider ·
// 本地会话" among the gateway's own rows for the same window).
//
// So the provider's address decides, read from both of ZCode's provider
// files (internal/agent's zcode.go says which ZCode reads which): a
// provider whose base URL is this machine's, on the gateway's port, is the
// gateway. Like workbuddy.Gateway, this reads the user's configuration as it
// is now, not a record of the call: a session read again after its provider
// was pointed elsewhere has its earlier calls read as its own.
func Gateway(id string) bool { return GatewayIn(GatewayIDs(), id) }

// GatewayIDs are the ids of ZCode's providers whose base URL is this
// gateway's, in either of its provider files; an empty set when neither
// names one (or can be read).
func GatewayIDs() map[string]bool {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(appdir.ZCodeDataIn(home), ".zcode", "v2")
	config := providerFile(filepath.Join(dir, "config.json"), ConfigBases)
	rules := providerFile(filepath.Join(dir, "provider_config.json"), RuleBases)
	stamp := config.Sum + "|" + rules.Sum + "|" + settings.GatewayAddr() + "|" + settings.SavedAddr()
	GatewayMemo.Lock()
	defer GatewayMemo.Unlock()
	if GatewayMemo.Ids != nil && stamp == GatewayMemo.Stamp {
		return GatewayMemo.Ids
	}
	ids := map[string]bool{}
	for _, f := range []Providers{config, rules} {
		for _, p := range f.Bases {
			if GatewayBase(p.URL) {
				ids[p.ID] = true
			}
		}
	}
	GatewayMemo.Stamp, GatewayMemo.Ids = stamp, ids
	return ids
}

// providerFile reads one of ZCode's provider files through filememo,
// which reads a file written just now again and compares its bytes: one
// rewritten at the same size within a tick of the file system's clock keeps
// its size and mtime (Linux's coarse kernel clock), and a stamp of those
// alone read the new providers as the old (#8273). Nothing when it is not
// there or can't be read.
func providerFile(path string, bases func([]byte) []Base) Providers {
	p, err := filememo.Read("sessions zcode providers", path, func(b []byte) (Providers, error) {
		return Providers{Sum: store.BytesSum(b), Bases: bases(b)}, nil
	})
	if err != nil {
		return Providers{}
	}
	return p
}
