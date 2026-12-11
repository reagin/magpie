package antigravity

import (
	"context"
	"errors"
	"fmt"

	"github.com/yetone/magpie/internal/platform/semver"
	"github.com/yetone/magpie/internal/plugin"
)

// PrintOnlyMin is the first agy-cli that reads with `agy -p /usage`
// alone when asked so (printOnly); an older one could start agy acp or
// agy's TUI for it, so it isn't asked.
const PrintOnlyMin = "0.1.186"

// ErrAgyNotAsked is what agy-cli's card and account rows say between the
// readings the user asks for: keepLast shows the one kept under it.
var ErrAgyNotAsked = errors.New("not read yet: magpie reads allowances only when you ask (for agy-cli, refresh the account)")

// ErrUsageNotAsked is ErrAgyNotAsked, for the menu bar's tests.
var ErrUsageNotAsked = ErrAgyNotAsked

// TUIID is the agy-tui plugin's provider: agy run in its own TUI, each
// account in a home of its own, so any of them can be read, not only one
// agy is on.
const TUIID = "agy-tui"

// ErrAgyTUINotAsked is what an agy-tui account's card and row say between
// the readings the user asks for: keepLast shows the one kept under it.
var ErrAgyTUINotAsked = errors.New("not read yet: magpie reads allowances only when you ask (for agy, refresh this account)")

// ReadWhenAsked are the plugin providers (by the plugin's id) whose usage
// a refresh the user asks for reads (AskedKey).
func ReadWhenAsked(id string) bool { return id == AgyCLIID || id == TUIID }

// ErrUsageNotOn is ErrAgyNotOn, for the CLI.
const ErrUsageNotOn = ErrAgyNotOn

// ErrAgyNotOn is a refresh of an account agy isn't signed in to that has
// no home of its own, with Only switch agy's sign-in on (agyCanRefresh):
// only the keyring's account is read of those.
const ErrAgyNotOn = "agy isn't signed in to this account: magpie reads the usage of the account agy is on only"

// ErrAgyPluginOld is a refresh with an agy-cli too old to read with
// `agy -p /usage` alone.
var ErrAgyPluginOld = fmt.Sprintf("agy-cli's plugin is older than %s, which reads agy's usage with agy -p /usage alone: update it under Plugins", PrintOnlyMin)

// PluginOld says pp, agy-cli, is older than PrintOnlyMin or of no
// known version: it isn't asked for agy's usage.
func PluginOld(pp plugin.Provider) bool {
	v := PluginVersion(pp)
	return v == "" || semver.Newer(PrintOnlyMin, v)
}

// PluginVersion is the agy-cli installed (tests set it).
var PluginVersion = func(pp plugin.Provider) string { return plugin.Version(pp.Spec) }

// OneCardKey marks a read as a refresh of one card the user asked for
// (RefreshUsage, RefreshReport), not of all of them (RefreshEach).
type OneCardKey struct{}

func OneCardAsked(ctx context.Context) context.Context {
	return context.WithValue(ctx, OneCardKey{}, true)
}

// AskedKey marks the ctx of the one reading of agy's usage a refresh
// makes (agyAskedCard): pluginLoginQuota lets it by, as printOnly.
type AskedKey struct{}

func IsAgyAsked(ctx context.Context) bool {
	on, _ := ctx.Value(AskedKey{}).(bool)
	return on
}

// CLIPlugin is agy-cli's plugin provider, when it is here.
func CLIPlugin() (plugin.Provider, bool) { return CachedPluginProvider(AgyCLIID) }

// CachedPluginProvider is the plugin provider id, when it is here.
func CachedPluginProvider(id string) (plugin.Provider, bool) {
	for _, pp := range plugin.Cached() {
		if pp.ID == id {
			return pp, true
		}
	}
	return plugin.Provider{}, false
}
