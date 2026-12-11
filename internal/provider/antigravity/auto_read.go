package antigravity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/yetone/magpie/internal/platform/semver"
	"github.com/yetone/magpie/internal/plugin"
)

// UsageCmdMin is the first agy with `agy usage`.
const UsageCmdMin = "1.5.22"

// CLIUsageCmdMin is the first agy-cli that reads with `agy usage` on
// an agy that has it (plugins#1935).
const CLIUsageCmdMin = "0.1.204"

// AutoReadEvery is how often magpie reads the usage of the account agy
// is on by itself: a kept reading this new, or a read tried this recently,
// waits.
const AutoReadEvery = 10 * time.Minute

// AgyVersion is the version of the user's agy on PATH or in UserBinDirs,
// "" when unknown; the agent package sets it (its --version, kept per
// binary). Asked only for an agy-cli that doesn't declare usageCmdOnly
// (PluginJudgesUsage): agy-cli may run another agy, its own copy in
// magpie-agy-cli included, which this never sees (#9577).
var AgyVersion func() string

// AppGatewayOn says the Antigravity app's gateway is on in agy's
// ~/.gemini/config/config.json, as agy-cli judges it (appGatewayOn): a
// file that can't be read as JSON counts as on. agy-cli then reads with
// `agy -p /usage`, which magpie makes only when asked.
var AppGatewayOn = func() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return true // unknown: as on
	}
	b, err := os.ReadFile(filepath.Join(home, ".gemini", "config", "config.json"))
	if os.IsNotExist(err) {
		return false
	}
	if err != nil {
		return true
	}
	var c struct {
		Gateway *struct {
			Enabled any `json:"enabled"`
		} `json:"gateway"`
	}
	if json.Unmarshal(b, &c) != nil {
		return true
	}
	return c.Gateway != nil && c.Gateway.Enabled == true
}

// HasUsageCmd says the installed agy has `agy usage`: one of unknown
// version doesn't.
func HasUsageCmd() bool {
	if AgyVersion == nil {
		return false
	}
	v := AgyVersion()
	// an answer that isn't a version is unknown: Newer is false for it
	return semver.Newer(v, "0.0.0") && !semver.Newer(UsageCmdMin, v)
}

// PluginJudgesUsage says pp, agy-cli, declares usageCmdOnly: it checks
// the agy it runs itself, and answers NotRead with no command run where
// that agy has no `agy usage`. Its declaration, not a version number: an
// agy-cli that doesn't know the option would take the read for a
// printOnly one and run `agy -p /usage` on an agy before 1.5.22.
func PluginJudgesUsage(pp plugin.Provider) bool { return pp.UsageCmdOnly }
