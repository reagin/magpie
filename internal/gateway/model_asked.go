package gateway

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

// The reasons serve gives a model move of its own (ModelMove.Why);
// Claude Desktop's are desktopMove's.
const (
	movedCodexTurn = "codex-turn" // Codex's memory or auto-review call: its last turn's model
	movedPrivacy   = "privacy"    // a request masking would change: Settings › Privacy's model for it
)

// claudeFamily is a full id of one of the model families Claude Code has a
// tier for, as Claude Code or a wrapper of it names one: claude-sonnet-4-6,
// claude-fable-5-1, claude-haiku-4-5-20251001, claude-3-5-sonnet-20241022,
// whatever the version, matched by family so a release magpie has never
// heard of is one too. A provider's "a/claude-…" is not one.
var claudeFamily = lazyre.New(`^claude-(?:[0-9][0-9.-]*-)?(?:opus|sonnet|haiku|fable)(?:[-.@:]|$)`)

// unserved: magpie shows no entry for the model — not a catalog id or
// model, nor the "provider/model" of a provider that is on (a routing
// group's id is taken as served). A switched-off provider's is unserved: a
// session that started before it was switched off still asks for the model
// its agent was then on, and the agent has been moved since (#200).
func unserved(asked string) bool {
	if asked == "" || provider.IsGroupRef(asked) {
		return false
	}
	if _, ok := provider.GroupFor(asked); ok {
		return false
	}
	id := strings.TrimSuffix(asked, "[1m]")
	if catalogNames.get(struct{}{}, namesInCatalog)[id] {
		return false
	}
	if pid, _, ok := strings.Cut(id, "/"); ok {
		if p, err := provider.Find(pid); err == nil && p.On() {
			return false
		}
	}
	return true
}

// catalogNames is every catalog entry's id and model id, kept by
// provider.StampNow. unserved asks it on every request an agent sends
// (standIn), and each one built the whole catalog to look: 2.26 GB of the
// 9.8 GB a sandbox gateway allocated in 10 minutes of ~1,000 requests
// (procmem heap profile), with nothing changed between them.
var catalogNames stamped[struct{}, map[string]bool]

func namesInCatalog() map[string]bool {
	cat := provider.Catalog()
	out := make(map[string]bool, 2*len(cat))
	for i := range cat {
		out[cat[i].ID], out[cat[i].Model] = true, true
	}
	return out
}

// switchedOff says a request for model went nowhere because p, which
// serves it, is switched off in magpie (provider.Provider.Off), or kept to
// its agent's own sign-in (provider.Provider.KeptToAgent), or a Remote
// magpie that is this one (provider.Provider.SelfLeftOut).
func switchedOff(p provider.Provider, model string) string {
	if p.SelfLeftOut() && !p.Off {
		return fmt.Sprintf("%s is a Remote magpie that is this magpie itself, so %q is not served through it; ask for the model without %q in front, or tick \"Use it anyway\" on it in Magpie's Providers", p.Name, model, p.ID+"/")
	}
	if p.KeptToAgent() {
		a := p.KeptAgentName()
		return fmt.Sprintf("%s's accounts are kept to %s's own sign-in in Magpie, so %q is not served; untick \"Only switch %s's sign-in\" under its accounts in Magpie's Providers to use it", p.Name, a, model, a)
	}
	return fmt.Sprintf("%s is switched off in Magpie, so %q is not served; switch it on again in Magpie's Providers to use it", p.Name, model)
}

// unprefixed is the model magpie serves by an id Claude Desktop was given
// for it (claudeLooking): anthropic/magpie-<number>, mythos-magpie-<number>,
// magpie-<number>.anthropic.<Claude model>, or, as it listed them
// before, "anthropic/" put in front of magpie's id — or by its flat
// spelling (unflat) or its Claude version dashed (provider.ClaudeUndashed).
// An id that is magpie's as it stands (a provider named
// anthropic) is left alone.
func unprefixed(id string) string {
	if real, ok := aliased(id); ok {
		return real
	}
	if real := unflat(id); real != id {
		return real
	}
	if real, ok := provider.ClaudeUndashed(id); ok {
		return real
	}
	rest, ok := strings.CutPrefix(id, "anthropic/")
	if !ok || rest == "" {
		return id
	}
	if _, _, ok := provider.Resolve(id); ok {
		return id
	}
	if _, ok := provider.GroupFor(id); ok {
		return id
	}
	// one of magpie's own aliases whose number names no model now stays
	// the alias, so its refusal names what the menu asked for
	// (menuStale), not "magpie-<number>"
	if magpieAliasAsked(id) {
		return id
	}
	return rest
}

// askedAt splits a model asked for at an effort of its own,
// "<model>:<level>" (before a [1m] mark) — a Claude Code tier magpie set one
// on (#536) — into the model and the level, "" for none. As a routing
// group's member is read (#189), only a level's name after the last colon is
// one, and a model a provider has by the whole id ("x:high") is taken whole.
//
// A level spelled "off" (":off") is none, as a body's effort "off" is
// (offAsNone).
func askedAt(id string) (string, string) {
	bare, marked := strings.CutSuffix(id, "[1m]")
	m, e := provider.MemberEffort(bare)
	if strings.Contains(e, "+") {
		return id, "" // a group's member at several levels, not one asked
	}
	if i := strings.LastIndex(bare, ":"); e == "" && i > 0 && strings.EqualFold(bare[i+1:], "off") {
		m, e = provider.MemberEffort(bare[:i] + ":none")
	}
	if e == "" {
		return id, ""
	}
	if marked {
		m += "[1m]"
	}
	return m, e
}

// namedFor is the catalog id of the model an agent that is given its
// models' names as their ids asked for by name: WorkBuddy and WorkBuddy AI
// (buddyIDs in internal/agent), by their keys.
func namedFor(r *http.Request, model string) (string, bool) {
	if model == "" {
		return "", false
	}
	switch agent := agentOf(r); agent {
	case "workbuddy", "workbuddy-ai":
		return provider.AgentNamed(agent, model)
	}
	return "", false
}
