package provider

import (
	"slices"
	"sort"
	"strings"

	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// EntryOf is the model as the agents see it, by the id they ask for. It is
// the catalog's own entry, so the window and reply limit it carries are the
// ones a request is routed and metered against, with whatever the user set
// already applied.
func EntryOf(id string) (Entry, bool) {
	return entryIn(Catalog(), id)
}

// ServedEntryOf is the model a limit may be set on, by the id the user
// typed: any model its provider serves, not only the catalog's own entry.
// The setters ask serves — the provider's own models deciding, switched off
// or not — so a provider kept unlisted, still served through a routing
// group, takes a window and a reply limit all the same, and a provider
// switched off is served again as soon as it is on, keeping what it was
// given. Both keep it in the entry they answer with, so a query that said
// "is not a model this provider serves" about such an id would contradict
// the command run right after it, which stores one.
func ServedEntryOf(id string) (Entry, bool) {
	pid, model, ok := strings.Cut(id, "/")
	if !ok {
		return Entry{}, false
	}
	p, err := Find(pid)
	if err != nil {
		return Entry{}, false
	}
	// the vendor's list, else what is exposed of it: what p.serves asks,
	// read once. serves read both and this read both again, so a request
	// built the exposed list twice.
	avail := p.Available()
	m, ok := modelOf(avail, model)
	if !ok {
		m, ok = modelOf(p.ExposedOf(avail), model)
	}
	if !ok {
		return Entry{}, false
	}
	return entryFor(*p, m, settings.Load()), true
}

// modelOf is the first model of ms with id.
func modelOf(ms []catalog.Model, id string) (catalog.Model, bool) {
	for _, m := range ms {
		if m.ID == id {
			return m, true
		}
	}
	return catalog.Model{}, false
}

func entryIn(entries []Entry, id string) (Entry, bool) {
	for _, e := range entries {
		if e.ID == id {
			return e, true
		}
	}
	if gid, ok := GroupIDOf(id); ok { // a found group by either of its ids
		for _, e := range entries {
			if e.Group == gid {
				return e, true
			}
		}
	}
	return Entry{}, false
}

// Resolve maps an id an agent sent to a provider and the vendor's model id.
// It accepts catalog ids, "provider/model" for any model (exposed or not),
// and a bare model id: the first provider in the Providers order (All)
// that exposes it, else the one provider that lists it unexposed. The
// gateway asks GroupFor first, so with found groups on a bare id several
// providers serve is that group, its members in the same order (MOMO on
// Discord: glm-5.3 under opencode-go and a6api). magpie writes only
// provider/model ids into agents' configs, so a bare one is the user's,
// and one whose first part names a provider of the user's is that
// provider's, served by none while it takes no request (resolveIn).
// A group's id resolves to its first member.
func Resolve(id string) (Provider, string, bool) {
	// Claude Code's mark for a model with a 1M window; it drops it before
	// asking, but a value in its settings still has it
	id = ThroughSelf(strings.TrimSuffix(strings.TrimSpace(id), "[1m]"))
	if IsGroupRef(id) {
		// the groups' entries first: Catalog copies every entry, and was
		// built for each group an agent's settings name (the window's drift
		// poll, every 15s)
		entries := providerEntries()
		if e, ok := entryIn(groupEntries(entries), id); ok {
			return *e.Provider, e.Model, true
		}
		if e, ok := entryIn(Catalog(), id); ok {
			return *e.Provider, e.Model, true
		}
		// a group renamed from it (Former) answers for it, as routing does
		if gid, ok := GroupIDOf(id); ok {
			if g, ok := routedGroupOf(sharedGroupsIn(entries), gid); ok && g.ID != gid {
				if e, ok := entryIn(groupEntries(entries), "group/"+g.ID); ok {
					return *e.Provider, e.Model, true
				}
			}
		}
		return Provider{}, "", false
	}
	return resolveIn(providerEntries(), id)
}

// ClaudeUnlisted resolves a bare Claude model that no catalog listed. The
// gateway uses it after normal resolution and any relist, so a newly entitled
// model can be requested through the active Claude subscription.
func ClaudeUnlisted(id string) (Provider, string, bool) {
	id = strings.TrimSuffix(strings.TrimSpace(id), "[1m]")
	if len(id) <= len("claude-") || !strings.HasPrefix(id, "claude-") || strings.ContainsAny(id, "/ \t\r\n") {
		return Provider{}, "", false
	}
	if p := lookIn(sharedAll(), "claude"); p != nil && p.Account != nil && p.On() && !p.ServesNone() {
		return p.clone(), id, true
	}
	return Provider{}, "", false
}

func resolveIn(entries []Entry, id string) (Provider, string, bool) {
	// by index: an Entry, its Provider in it, is large, and a copy of each
	// one looked past was most of a group's members resolved (membersIn)
	for i := range entries {
		if e := &entries[i]; e.ID == id {
			return *e.Provider, e.Model, true
		}
	}
	if pid, model, ok := strings.Cut(id, "/"); ok {
		// the providers a request holds (All): an agent's value of a
		// model not listed lands here
		if p := lookIn(sharedAll(), pid); p != nil {
			if p.On() && !p.ServesNone() {
				return p.clone(), model, true
			}
			// it names one of the user's providers, which takes no
			// request now: that provider's model, served by none. Read
			// again as a bare id, "openai/gpt-6.2-sol" with OpenAI off
			// was OpenRouter's model of that id, and a group's member
			// went to OpenRouter, switched off in the group (GokoShiki
			// on Discord). With the provider on it is the provider's,
			// so off it is no other vendor's either; an id whose first
			// part names no provider of the user's is still looked up
			// whole below.
			return Provider{}, "", false
		}
	}
	for i := range entries {
		if e := &entries[i]; e.Model == id {
			return *e.Provider, e.Model, true // the first that serves it
		}
	}
	// not exposed, but some provider lists it
	var found []Provider
	// kept across requests, as the catalog is: built again for each model
	// value no entry has (an agent's bare "gpt-5.5"), every provider's whole
	// list was 835 MB of a live magpie's 33 GB in 53 minutes
	for _, p := range heldOf("listed", func() map[string][]*Provider { return keptOf("listed", listedBy) })[id] {
		if !p.OnlyDecides(id) {
			found = append(found, *p)
		}
	}
	if len(found) == 1 {
		return found[0], id, true
	}
	return Provider{}, "", false
}

// listedBy is the providers on that list each model, in order, each once.
// Every model of a provider points at one copy of it: a copy a model was
// 1.3KB each, 32 MB allocated at start-up on a real account's lists.
func listedBy() map[string][]*Provider {
	out := map[string][]*Provider{}
	for _, p := range All() {
		if !p.On() || p.ServesNone() {
			continue
		}
		pp := &p
		avail := p.keptAvailable()
		for _, m := range avail {
			if l := out[m.ID]; len(l) == 0 || l[len(l)-1] != pp { // each once
				out[m.ID] = append(l, pp)
			}
		}
		// an id a plugin's model was listed by before, as that model's
		// (plugin_former.go): an agent's bare value of it is still served
		if !p.IsPlugin() {
			continue
		}
		plug, ok := PluginOf(p.ID)
		if !ok {
			continue
		}
		for id, now := range pluginFormer(plug) {
			if slices.ContainsFunc(avail, func(m catalog.Model) bool { return m.ID == now }) {
				if l := out[id]; len(l) == 0 || l[len(l)-1] != pp {
					out[id] = append(l, pp)
				}
			}
		}
	}
	return out
}

// IDs lists the catalog ids, for error messages.
func IDs() []string {
	var out []string
	for _, e := range Catalog() {
		out = append(out, e.ID)
	}
	sort.Strings(out)
	return out
}
