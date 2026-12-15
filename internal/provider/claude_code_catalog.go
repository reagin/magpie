package provider

// Claude Code 2.1.323 and later keep an account's models in a catalog of
// their own beside .claude.json: <config dir>/cache/model-catalog/
// <organizationUuid>-<first 12 hex of sha256(accountUuid)>-cc.json, a
// version-2 file whose catalog.config.models are what its /model picker
// offers that account (#6418, pwn2ooown). The name says whose it is, so
// ~/.claude's folder keeps the catalogs of every account that was signed in
// there, and only the one of the account a .claude.json names is read with
// it. The file's shape and name are read from Claude Code's own on a Mac
// (11-14): models with id, name and runtime (max_input_tokens,
// max_output_tokens, effort_levels, capabilities).

import (
	"path/filepath"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/provider/claude"
)

// claudeCatalogDirs are the model-catalog folders an account's catalog may
// be in, for the .claude.json at profile: its own config directory's, and
// that of Claude Code as it runs here, which keeps every account's that
// was signed in to it.
func claudeCatalogDirs(profile string) []string {
	own := appdir.ClaudeDir()
	if profile != claudeProfilePath() {
		own = filepath.Dir(profile)
	}
	dirs := []string{filepath.Join(own, "cache", "model-catalog")}
	if here := filepath.Join(appdir.ClaudeDir(), "cache", "model-catalog"); here != dirs[0] {
		dirs = append(dirs, here)
	}
	return dirs
}

// claudeCatalogOf is the catalog Claude Code keeps for the account of the
// .claude.json at profile: of its copies, the one fetched last.
func claudeCatalogOf(profile, org, account string) (claude.Catalog, bool) {
	name := claude.CatalogName(org, account)
	if name == "" {
		return claudeTokenCatalog(profile)
	}
	var best claude.Catalog
	found := false
	for _, d := range claudeCatalogDirs(profile) {
		if c, ok := claude.ReadKeepingGood("claude catalog", filepath.Join(d, name), claude.ParseCatalog); ok && (!found || c.At > best.At) {
			best, found = c, true
		}
	}
	return best, found
}

// Claude Code names a setup-token catalog tok-<hex>-cc.json. Only look in
// the saved account's config directory, where that account's token runs.
func claudeTokenCatalog(profile string) (claude.Catalog, bool) {
	dir := filepath.Dir(profile)
	if filepath.Clean(profile) == filepath.Clean(claudeProfilePath()) || filepath.Dir(dir) != claudeDirsRoot() {
		return claude.Catalog{}, false
	}
	names, _ := filepath.Glob(filepath.Join(dir, "cache", "model-catalog", "tok-*-cc.json"))
	var best claude.Catalog
	found := false
	for _, file := range names {
		if c, ok := claude.ReadKeepingGood("claude catalog", file, claude.ParseCatalog); ok && (!found || c.At > best.At) {
			best, found = c, true
		}
	}
	return best, found
}
