package zcode

import (
	"encoding/json"
	"net"
	"net/url"
	"sync"

	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage/sessions/opencode"
)

var Gateway struct {
	sync.Mutex
	Stamp string
	Ids   map[string]bool
}

// GatewayIn is zcodeGateway with ids, one reading of zcodeGatewayIDs.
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
