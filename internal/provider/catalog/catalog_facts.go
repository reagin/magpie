package catalog

import (
	"cmp"
	"slices"
	"strings"
)

// Thinks reports whether models.dev says a model of this id reasons, as
// most of the providers it lists serving it do, whether or not they give
// it levels; for a vendor it doesn't list, serving a model it knows from
// others.
func Thinks(id string) bool {
	load()
	v, _ := lookup(id, thinks)
	return v
}

// NameOf is the name models.dev gives a model of this id, as most of the
// providers it lists serving it do, matched as SeesImages matches it:
// without a vendor's prefix, in any case. "" when no provider names it
// other than by its id.
func NameOf(id string) string {
	load()
	b := bareID(id)
	if n, ok := found(b, names); ok {
		return n
	}
	if s, ok := normalFor(b); ok && !snapshotted(b) && SameModel(s) == SameModel(b) {
		// another spelling of a model it names: Claude Code's
		// claude-mythos-5-2 is the claude-mythos-5.2 a router lists.
		// A snapshot's dated id (Ark's kimi-k3-1-pro-261024, or
		// OpenAI's gpt-6.1-sol-2026-09-29, which normalFor reads
		// without its date) is not the model's name: it keeps its id
		if n, ok := found(s, names); ok {
			return n
		}
	}
	r, w, ok := renamedBy(b, false)
	if !ok {
		return ""
	}
	n, _ := found(r, names)
	if n != "" && w > 0 {
		// two of a relay's models apart by their window alone read apart:
		// "DeepSeek V4.1 Flash [1M]", the mark as the id writes it
		n += " " + id[strings.LastIndexByte(id, '['):]
	}
	return n
}

// Spelling is the spelling models.dev gives a model most, of every bare
// id it knows that is the same model (SameModel): glm-5.3-flash for
// glm-5-3-flash, GLM-5.3-Flash or Ark's glm-5-3-flash-260828, as most of
// its providers spell it (the normal index normalFor reads). Lowercase,
// without a vendor's prefix; "" when it knows the model by no spelling.
func Spelling(id string) string {
	load()
	return normal[SameModel(id)]
}

// Named gives a model the list names by its id alone the name models.dev
// knows it by (NameOf), so one model reads the same under every provider:
// a GLM Coding Plan's glm-5-turbo, which Zhipu's catalog doesn't list, is
// GLM-5-Turbo as ZCode's is; one models.dev doesn't name has the name its
// maker's way of naming gives it (NameFor). A name the list gives that is
// the maker's written another way (respelled) is the maker's: Codex's
// "GPT-6.2-Sol" is GPT-6.2 Sol. Its id, and where requests go, stay as
// they are. A supplemented name shared by different ids falls back to the
// list's own, or the id.
// Already named models in reserved count toward collisions but stay as given.
func Named(ms []Model, reserved ...Model) []Model {
	return NamedOwned(slices.Clone(ms), reserved...)
}

// NamedOwned is Named for a list the caller owns, named where it lies: a
// provider's list fresh from Decorate was copied again whole for its
// names, 1.2 GB of what a live magpie allocated in two hours.
func NamedOwned(ms []Model, reserved ...Model) []Model {
	out := ms
	fallback := make([]string, len(ms))
	for i, m := range ms {
		if m.Name == "" || m.Name == m.ID {
			fallback[i] = NameFor(m.ID)
		} else if n := NameOf(m.ID); n != "" && respelled(m.Name, n) {
			// the maker's name, as a list writes it its own way:
			// Codex's "GPT-6.2-Sol" is GPT-6.2 Sol, Kimi's "K3" Kimi K3
			fallback[i] = n
		}
	}
	fillNames(out, fallback, reserved...)
	return out
}

// fillNames applies catalog names without giving different ids the same
// name. The ids are reserved too, so falling back to one cannot collide
// with another model's supplemented name. The caller owns ms.
func fillNames(ms []Model, fallback []string, reserved ...Model) {
	// each model claims its id and its name: sized for them at once, not
	// grown by doubling on every list
	owners := make(map[string]string, 2*(len(ms)+len(reserved)))
	var collisions map[string]bool
	claim := func(name, id string) {
		if name == "" {
			return
		}
		if owner, ok := owners[name]; ok && owner != id {
			if collisions == nil {
				collisions = map[string]bool{}
			}
			collisions[name] = true
		}
		owners[name] = id
	}
	for _, m := range reserved {
		claim(m.ID, m.ID)
		claim(m.Name, m.ID)
	}
	for i, m := range ms {
		claim(m.ID, m.ID)
		name := m.Name
		if fallback[i] != "" {
			name = fallback[i]
		}
		claim(name, m.ID)
	}
	for i, name := range fallback {
		if name == "" {
			continue
		}
		if collisions[name] {
			// the list's own name, or the id for one it didn't name
			name = cmp.Or(ms[i].Name, ms[i].ID)
		}
		ms[i].Name = name
	}
}

// Knows reports whether models.dev lists a model of this id at all, under
// any provider, as ContextOf and EffortsOf match it.
//
// A model it lists under another spelling alone (normalFor) counts.
func Knows(id string) bool {
	return ContextOf(id) > 0 || len(EffortsOf(id)) > 0 || Thinks(id)
}

// IsOneOf reports whether the model of this id is one of ids (bare,
// lowercase), matched as ContextOf and EffortsOf match it: by the id, a
// relay's rename (codex-gpt-6.1-sol, a tag in brackets), another spelling,
// or the model the user said it is the same as (UserSame). It is how a
// rule kept for some models by name reaches them on a relay that renames
// them.
func IsOneOf(id string, ids map[string]bool) bool {
	load()
	_, ok := lookup(id, ids)
	return ok
}

// IsOneLike is IsOneOf for models a rule names by their id rather than a
// list: whether like takes the model of this id, by the id or any spelling
// IsOneOf hears (a relay's rename, a tag in brackets, ":official", the
// model the user said it is). like gets bare ids, lowercase. A rule kept
// so reaches a model newer than any list: provider.OffersUltra's every GPT
// Sol, Astra and Terra.
func IsOneLike(id string, like func(bare string) bool) bool {
	load()
	_, ok := lookupBy(bareID(id), func(b string) (bool, bool) { return true, like(b) }, true, true)
	return ok
}

// KnowsAsWritten is Knows without another spelling (normalFor): the
// usage report sends a model's id only when models.dev knows it as
// written, so an id a user typed that only folds into a known one
// ("Kimi K3.1 Pro 261024") is not sent.
func KnowsAsWritten(id string) bool {
	if contextAs(id, false) > 0 {
		return true
	}
	load()
	if e, _ := lookupAs(id, efforts, false); len(e) > 0 {
		return true
	}
	v, _ := lookupAs(id, thinks, false)
	return v
}

// Lists reports whether models.dev lists a model by this very id (its
// last part, any case), not one found by another spelling: claude-opus-5.5
// only when that is how one of its providers spells it.
func Lists(id string) bool {
	load()
	return listed[bareID(id)]
}

// SeesImages reports whether models.dev says a model of this id takes
// images, as most of the providers it lists serving it do; for a vendor it
// doesn't list, serving a model it knows from others ("z-ai/glm-5.3" is
// glm-5.3).
func SeesImages(id string) bool {
	load()
	v, _ := lookup(id, images)
	return v
}

// ReleasedOf is the day models.dev says a model of this id came out
// (YYYY-MM-DD), as most of the providers it lists serving it give it,
// found as SeesImages finds it: a relay's or a plugin's model that its
// own list gives no date is dated as models.dev dates it. "" when it
// doesn't know the model or gives no date.
func ReleasedOf(id string) string {
	load()
	v, _ := lookup(id, dates)
	return v
}

// InputsOf is what models.dev says a model of this id takes (text, image,
// audio, video, pdf), as most of the providers it lists serving it do,
// found as SeesImages finds it; nil when it doesn't know the model. The
// list is shared: the caller only reads it.
func InputsOf(id string) []string {
	load()
	v, _ := lookup(id, inputs)
	return v
}
