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
