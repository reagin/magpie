package sessions

import (
	"os"
	"path/filepath"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/zcode"
)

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

// zcodeGateway is whether ZCode's provider id is magpie's gateway: the id
// magpie writes, or one whose base URL is this gateway's.
func zcodeGateway(id string) bool { return zcode.GatewayIn(zcodeGatewayIDs(), id) }

// zcodeGatewayIDs are the ids of ZCode's providers whose base URL is this
// gateway's, in either of its provider files; an empty set when neither
// names one (or can be read).
func zcodeGatewayIDs() map[string]bool {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(appdir.ZCodeDataIn(home), ".zcode", "v2")
	config := zcodeProviderFile(filepath.Join(dir, "config.json"), zcode.ConfigBases)
	rules := zcodeProviderFile(filepath.Join(dir, "provider_config.json"), zcode.RuleBases)
	stamp := config.Sum + "|" + rules.Sum + "|" + settings.GatewayAddr() + "|" + settings.SavedAddr()
	zcode.Gateway.Lock()
	defer zcode.Gateway.Unlock()
	if zcode.Gateway.Ids != nil && stamp == zcode.Gateway.Stamp {
		return zcode.Gateway.Ids
	}
	ids := map[string]bool{}
	for _, f := range []zcode.Providers{config, rules} {
		for _, p := range f.Bases {
			if zcode.GatewayBase(p.URL) {
				ids[p.ID] = true
			}
		}
	}
	zcode.Gateway.Stamp, zcode.Gateway.Ids = stamp, ids
	return ids
}

// zcodeProviderFile reads one of ZCode's provider files through filememo,
// which reads a file written just now again and compares its bytes: one
// rewritten at the same size within a tick of the file system's clock keeps
// its size and mtime (Linux's coarse kernel clock), and a stamp of those
// alone read the new providers as the old (#8273). Nothing when it is not
// there or can't be read.
func zcodeProviderFile(path string, bases func([]byte) []zcode.Base) zcode.Providers {
	p, err := filememo.Read("sessions zcode providers", path, func(b []byte) (zcode.Providers, error) {
		return zcode.Providers{Sum: store.BytesSum(b), Bases: bases(b)}, nil
	})
	if err != nil {
		return zcode.Providers{}
	}
	return p
}
