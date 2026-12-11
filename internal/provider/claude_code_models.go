package provider

// A Claude account's models are the ones models.dev lists under anthropic
// and the ones Anthropic told Claude Code the account has beyond them.
// models.dev's list is what every account may call; a gated model, as
// Claude Mythos 5.1 is since models.dev took it out of that list
// (models.dev #11327), or one kept for some accounts (Opus 3), is only in
// what Claude Code was told. Claude Code asks Anthropic itself, at its
// start (/api/claude_cli/bootstrap), and keeps the answer in its global
// state file (.claude.json): additionalModelOptionsCache, the models its
// /model picker offers beyond its own; modelAccessCache, the models the
// account is or isn't entitled to; additionalModelCostsCache, their
// prices. magpie reads them back, as it reads the account's identity from
// the same file: nothing is asked of Anthropic in Claude Code's name
// (iebb on Discord: "最好以 claude code 返回为准"). Claude Code 2.1.323
// and later keep the models in a catalog file too (claude_code_catalog.go),
// read with the .claude.json of the account it names.

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/claude"
	"github.com/yetone/magpie/internal/settings"
)

// readClaudeCodeModels is what the .claude.json at path and its
// account's model catalog say: a file that doesn't parse now is what it
// said last.
func readClaudeCodeModels(path string) (claude.CodeModels, bool) {
	m, ok := claude.ReadKeepingGood("claude models", path, claude.ParseClaudeCodeModels)
	if !ok {
		return m, false
	}
	if c, ok := claudeCatalogOf(path, m.Org, m.Account); ok {
		m = m.WithCatalog(c)
	}
	return m, true
}

// claudeCodeFiles are the state files of every Claude Code magpie knows of
// an account in: the one Claude Code itself is signed in to, then each
// saved account's own config directory (claude_dirs.go). Listed once
// while a request holds the catalog: each Claude model's price asked for
// them, so a build of an agent's models read the folder once per model.
func claudeCodeFiles() []string {
	return slices.Clip(heldOf("claude code files", listClaudeCodeFiles))
}

func listClaudeCodeFiles() []string {
	if settings.AccountDiscoveryOff() {
		return nil
	}
	own := claudeProfilePath()
	out := []string{own}
	saved, _ := filepath.Glob(filepath.Join(claudeDirsRoot(), "*", ".claude.json"))
	sort.Strings(saved)
	for _, f := range saved {
		// the account in use's folder is beside the saved ones on the
		// gateway (account_homes.go): read once
		if filepath.Clean(f) != filepath.Clean(own) {
			out = append(out, f)
		}
	}
	return out
}

// claudeModelsOf is what Claude Code keeps of the account user's models:
// from its saved directory or Claude Code's own sign-in, whichever
// Anthropic answered last, as that file's account is the user's.
func claudeModelsOf(user string) (claude.CodeModels, bool) {
	var best claude.CodeModels
	found := false
	take := func(m claude.CodeModels) {
		if !found || m.At > best.At {
			best, found = m, true
		}
	}
	if user == "" {
		return best, false
	}
	if m, ok := readClaudeCodeModels(filepath.Join(claudeAccountDir(user), ".claude.json")); ok {
		take(m)
	}
	if acct, ok := claudeProfileAccount(); ok {
		email, _ := acct["emailAddress"].(string)
		email = strings.ToLower(strings.TrimSpace(email))
		u := strings.ToLower(strings.TrimSpace(user))
		if email != "" && (u == email || strings.HasPrefix(u, email+" · ")) {
			if m, ok := readClaudeCodeModels(claudeProfilePath()); ok {
				take(m)
			}
		}
	}
	return best, found
}

// claudeModels is the Claude provider's list: models.dev's anthropic list,
// and each model an account's Claude Code offers beyond it, described as
// models.dev knows it anywhere (its lab file for a gated one).
func claudeModels() []catalog.Model {
	out := catalog.Provider("anthropic")
	have := map[string]bool{}
	for _, m := range out {
		have[m.ID] = true
	}
	for _, f := range claudeCodeFiles() {
		cm, ok := readClaudeCodeModels(f)
		if !ok {
			continue
		}
		for _, x := range cm.Extra {
			if have[x.ID] {
				continue
			}
			have[x.ID] = true
			// Claude Code's label is its menu's short one ("Fable",
			// "Mythos 5.2"); the model's name is Anthropic's, Claude
			// Mythos 5.2 (shangyuan0818 on X)
			name := x.Name
			if n := catalog.NameFor(x.ID); n != "" {
				name = n
			}
			m := catalog.Describe(x.ID, name)
			m.Provider = "anthropic"
			if m.Context == 0 {
				m.Context = x.Context
			}
			if m.Output == 0 {
				m.Output = x.Output
			}
			if len(m.Efforts) == 0 && len(x.Efforts) > 0 {
				m.Efforts, m.Reasoning = slices.Clone(x.Efforts), true
			}
			m.Images = m.Images || x.Images
			if p, ok := cm.Prices[x.ID]; ok {
				m.Price = &p
			}
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Released != out[j].Released {
			return out[i].Released > out[j].Released
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// claudeLists says whether the Claude account user has model, as its
// Claude Code was told: a model it isn't entitled to is left out, and one
// it offers or models.dev lists for every account is in. A model its
// catalog marks "Requires usage credits" is outside its plan, so it isn't
// listed: an account whose plan has it is tried first (AccountsFor), and
// this one after (#8512). A gated model
// models.dev doesn't list for every account (Claude Mythos 5.2), which
// another account's Claude Code offers, is the accounts' whose Claude Code
// offers it: Claude Code names only the gated models an account has,
// never the ones it lacks, so an account saying nothing of it is one
// without it, asked only after the ones that have it (AccountsFor), not
// first, to answer 404 "may not have access to it" (ZacharyZhang on X).
// A model no account's Claude Code offers, nor models.dev lists (its list
// not read yet), is unknown, and taken to be listed. ok is false when no
// Claude Code of the account has said.
func claudeLists(user, model string) (has, ok bool) {
	cm, found := claudeModelsOf(user)
	if !found {
		return false, false
	}
	id := claude.APIID(model)
	if id == "" {
		return true, true
	}
	if slices.ContainsFunc(cm.Extra, func(x claude.Extra) bool { return x.ID == id && x.Credits }) {
		return false, true
	}
	if e, said := cm.Entitled[id]; said {
		return e, true
	}
	offers := func(cm claude.CodeModels) bool {
		return slices.ContainsFunc(cm.Extra, func(x claude.Extra) bool { return x.ID == id })
	}
	if offers(cm) || slices.ContainsFunc(catalog.ProviderShared("anthropic"), func(m catalog.Model) bool {
		return strings.EqualFold(m.ID, id)
	}) {
		return true, true
	}
	for _, f := range claudeCodeFiles() {
		if other, ok := readClaudeCodeModels(f); ok && offers(other) {
			return false, true
		}
	}
	return true, true
}

// ClaudeCodeModels is the list Claude Code, as it is signed in on this
// computer, offers: models.dev's anthropic list without what the account
// isn't entitled to, and the models Anthropic told it the account has
// beyond them (Claude Mythos 5.1).
func ClaudeCodeModels() []catalog.Model {
	if settings.AccountDiscoveryOff() {
		return catalog.Provider("anthropic")
	}
	cm, ok := readClaudeCodeModels(claudeProfilePath())
	return claudeModelsWith(cm, ok)
}

// claudeModelsWith is the provider's list as one account's Claude Code
// was told it: none it isn't entitled to, and of the models models.dev
// doesn't list for every account only its own.
func claudeModelsWith(cm claude.CodeModels, ok bool) []catalog.Model {
	if !ok {
		return catalog.Provider("anthropic")
	}
	base := map[string]bool{}
	for _, m := range catalog.Provider("anthropic") {
		base[m.ID] = true
	}
	own := map[string]bool{}
	for _, x := range cm.Extra {
		own[x.ID] = true
	}
	return slices.DeleteFunc(claudeModels(), func(m catalog.Model) bool {
		if e, said := cm.Entitled[m.ID]; said && !e {
			return true
		}
		return !base[m.ID] && !own[m.ID]
	})
}

// claudeCodePrice is Anthropic's price for a model Claude Code was told
// of, from any account's: a gated model models.dev prices nowhere.
func claudeCodePrice(model string) (catalog.Price, bool) {
	id := claude.APIID(model)
	if id == "" {
		return catalog.Price{}, false
	}
	for _, f := range claudeCodeFiles() {
		if cm, ok := readClaudeCodeModels(f); ok {
			if p, ok := cm.Prices[id]; ok {
				return p, true
			}
		}
	}
	return catalog.Price{}, false
}
