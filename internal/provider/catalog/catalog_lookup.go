package catalog

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/yetone/magpie/internal/platform/lazyre"
)

// mmddSnapshot is the date a vendor ends a snapshot's id with: -0813,
// -1017 (month and day), -20261017 or -2026-10-17.
var mmddSnapshot = lazyre.New(`-(?:(?:0[1-9]|1[0-2])(?:0[1-9]|[12][0-9]|3[01])|20[0-9]{2}(?:-?)(?:0[1-9]|1[0-2])(?:-?)(?:0[1-9]|[12][0-9]|3[01]))$`)

// snapshotOf is an id without the date of its snapshot, as the model it is
// a snapshot of: deepseek-v4.1-flash-1017 is deepseek-v4.1-flash.
func snapshotOf(id string) string { return mmddSnapshot.ReplaceAllString(id, "") }

// dashed is an id with its dots as dashes: the spelling two ids are compared
// in when one vendor writes a model's version 4.6 and another 4-6.
func dashed(id string) string { return strings.ReplaceAll(id, ".", "-") }

// lookup is what table holds for a model of this id: as found finds it,
// else as the relay's rename of a model found finds (renamed), else as
// the spelling models.dev lists it by (normalFor). Every capability is
// looked up the same way, so a model the catalog knows has all of them
// or none.
func lookup[T any](id string, table map[string]T) (T, bool) {
	return lookupAs(id, table, true)
}

// lookupAs is lookup, with another spelling (normalFor), the model the
// user said it is the same as (UserSame) and a tag in brackets taken off
// (untagged) only when spellings is true.
func lookupAs[T any](id string, table map[string]T, spellings bool) (T, bool) {
	return lookupIn(bareID(id), table, spellings, spellings)
}

// lookupIn is lookupAs for a bare id, the user's word heard only with
// user, as contextIn.
func lookupIn[T any](b string, table map[string]T, spellings, user bool) (T, bool) {
	return lookupBy(b, inMap(table), spellings, user)
}

// inMap is a table's lookup of a bare id as it is written, for foundBy.
func inMap[T any](table map[string]T) func(string) (T, bool) {
	return func(b string) (T, bool) {
		v, ok := table[b]
		return v, ok
	}
}

// lookupBy is lookupIn for a table read through get, which may be a rule
// rather than a map (IsOneLike).
func lookupBy[T any](b string, get func(string) (T, bool), spellings, user bool) (T, bool) {
	if v, ok := foundBy(b, get); ok {
		return v, true
	}
	if s, ok := userSame(b, user); ok {
		if v, ok := lookupBy(s, get, true, false); ok {
			return v, true
		}
	}
	if r, _, ok := renamed(b); ok {
		if v, ok := foundBy(r, get); ok {
			return v, true
		}
	}
	if n, ok := normalFor(b); spellings && ok {
		return foundBy(n, get)
	}
	if t, ok := untagged(b); spellings && ok {
		return lookupBy(t, get, true, user)
	}
	var zero T
	return zero, false
}

// UserSame, when set, is the model the user said a model of this bare id
// (lowercase, without a vendor's prefix) is the same as, by the id any
// vendor spells it with (settings' ModelSameAs; the settings package sets
// it). A model models.dev lists by its very id is that model; one it
// doesn't is looked up as the model the user named, before any guess of
// magpie's (renamed, normalFor): a relay's rename no rule can read,
// "ds.4.1(WB)" for deepseek-v4.1-flash (pinmmis on X), has that model's
// window, reply limit, levels and images.
var UserSame func(bare string) (string, bool)

// userSame is UserSame's answer for b, as a bare id, when user is true
// and it names a model other than b.
func userSame(b string, user bool) (string, bool) {
	if !user || UserSame == nil {
		return "", false
	}
	s, ok := UserSame(b)
	if s = bareID(strings.TrimSpace(s)); !ok || s == "" || s == b {
		return "", false
	}
	return s, true
}

// tagPairs are the brackets a relay or a user puts a channel's tag in,
// before or after a model's id: "deepseek-v4.1-flash (WB)", "[WB]
// deepseek-v4.1-flash", and their full-width forms.
var tagPairs = [][2]string{{"(", ")"}, {"[", "]"}, {"（", "）"}, {"【", "】"}, {"「", "」"}}

// untagged is b without a tag in brackets at its start or its end, and
// whether it had one: "deepseek-v4.1-flash (wb)" is deepseek-v4.1-flash.
// A "[...]" written onto the end of the id with no space before it is not
// a tag ("deepseek-v4.1-flash[fast]" may be a variant). A window mark ("[1m]", renamed's) is not a tag, nor is what is left
// with no letter in it.
func untagged(b string) (string, bool) {
	t := strings.TrimSpace(b)
	if r, _ := unmarked(t); r != t {
		return "", false
	}
	for _, p := range tagPairs {
		if strings.HasSuffix(t, p[1]) {
			// "[fast]" written onto the id may be a variant's
			// (TestRenameNeverTakesAModelForAnother): only one set
			// apart by a space is a tag
			if i := strings.LastIndex(t, p[0]); i > 0 && (p[0] != "[" || t[i-1] == ' ') {
				t = strings.TrimSpace(t[:i])
				break
			}
		}
		if strings.HasPrefix(t, p[0]) {
			if i := strings.Index(t, p[1]); i > 0 && i+len(p[1]) < len(t) {
				t = strings.TrimSpace(t[i+len(p[1]):])
				break
			}
		}
	}
	t = strings.Trim(t, " -_·.")
	if t == b || t == "" || !strings.ContainsFunc(t, unicode.IsLetter) {
		return "", false
	}
	return t, true
}

// normalFor is the bare id models.dev knows a model by when it knows it
// under another spelling alone: the same SameModel name, so a version's
// dot or dash ("kimi-k3.1-pro", "kimi-k3-1-pro"), case and gaps, and a
// snapshot date (Ark's six digits, "-261024"; "-20260801") don't keep
// them apart, while a variant does (-pro-max is not -pro, -mini not the
// model, k3.1 not k3). And last OpenAI's dashed date (undated), which
// SameModel keeps: a relay's gpt-6.1-sol-2026-09-29 has gpt-6.1-sol's
// window (#5643), while a snapshot listed as given, or under another
// spelling, keeps its own (gpt-4o-2024-05-13's reply limit is 4096,
// gpt-4o's 16384). False for an id it knows as given, or none.
func normalFor(b string) (string, bool) {
	k := SameModel(b)
	n, ok := normal[k]
	if u, dated := undated(k); !ok && dated {
		n, ok = normal[u]
	}
	if !ok || n == b {
		return "", false
	}
	return n, true
}

// found is what table holds for a bare id: by the id itself, a Bedrock
// profile's without its geography, "gpt-5.4(high)" (CLIProxyAPI's level in
// the id) as gpt-5.4, or "glm-5:free" (":batch", ":thinking") as glm-5.
func found[T any](b string, table map[string]T) (T, bool) {
	return foundBy(b, inMap(table))
}

// foundBy is found for a table read through get.
func foundBy[T any](b string, get func(string) (T, bool)) (T, bool) {
	if v, ok := get(b); ok {
		return v, true
	}
	if r, ok := unprofiled(b); ok {
		return foundBy(r, get)
	}
	if i := strings.IndexByte(b, '('); i > 0 && strings.HasSuffix(b, ")") {
		if v, ok := get(b[:i]); ok {
			return v, true
		}
		b = b[:i]
	}
	if i := strings.IndexByte(b, ':'); i > 0 {
		return get(b[:i])
	}
	var zero T
	return zero, false
}

// relayPrefixes are what relays put before a model's id to rename it, so
// Claude Code, which takes a model for a Claude one by its name, serves it:
// claude-deepseek-v4.1-flash (#1383).
var relayPrefixes = []string{"claude-"}

// channelPrefix is any other word a relay puts before a model's id to name
// the channel it serves it on: nyro-gpt-5.5, nyro-gemini-3.8-flash (#2157).
// It is letters alone, as every such word models.dev's own lists put before
// a model another of them lists is (openai-, databricks-, doubao-, zai-):
// the model after it is the same model, its window, levels and images
// included.
var channelPrefix = lazyre.New(`^[a-z]{2,24}-`)

// renamed is the model a relay renamed to b, when models.dev lists none
// by b (found), and the window the rename names, if any: a window mark
// taken off ("deepseek-v4.1-flash[1m]", "[200k]", and Claude Code's
// claude-opus-5[1m], which is claude-opus-5), then a relay's prefix
// ("claude-deepseek-v4.1-flash", and a channel's word, "nyro-gpt-5.5").
// An id models.dev lists, or knows as an entry's canonical_model_id, is
// always its own model, never renamed (cortecs's claude-sonnet-4 is
// claude-sonnet-4-0, not sonnet-4-0); a prefix comes off only when what is
// left is known — listed, or an entry's canonical_model_id (#1520) — and
// names a version ("claude-auto" is not the router "auto").
func renamed(b string) (string, int, bool) { return renamedBy(b, true) }

// renamedBy is renamed, a channel's word (channelPrefix) taken off only
// with channels: the name a model is shown by keeps a channel's word, so
// a relay's nyro-gpt-5.5 and its gpt-5.5 still read apart.
func renamedBy(b string, channels bool) (string, int, bool) {
	if _, ok := found(b, listed); ok || canonical[b] {
		return "", 0, false
	}
	r, w := unmarked(b)
	if r != b {
		if knownModel(r) {
			return r, w, true
		}
	}
	for _, pre := range relayPrefixes {
		rest, ok := strings.CutPrefix(r, pre)
		if !ok || !strings.ContainsAny(rest, "0123456789") {
			continue
		}
		if knownModel(rest) {
			return rest, w, true
		}
	}
	if pre := channelPrefix.FindString(r); channels && pre != "" {
		if rest := r[len(pre):]; strings.ContainsAny(rest, "0123456789") && knownModel(rest) {
			return rest, w, true
		}
	}
	return "", 0, false
}

// knownModel is whether models.dev knows b as a model: listed by its id,
// or named as an entry's canonical_model_id (#1520) — a model no catalog
// lists by it, which relays serve and Claude Code asks for under a prefix.
func knownModel(b string) bool {
	if _, ok := found(b, listed); ok {
		return true
	}
	return canonical[b]
}

// unmarked is a bare id without a window mark at its end ("[1m]",
// "[200k]", "[1.5m]") and the window it names, or the id and 0 without one.
func unmarked(b string) (string, int) {
	if !strings.HasSuffix(b, "]") {
		return b, 0
	}
	i := strings.LastIndexByte(b, '[')
	if i <= 0 {
		return b, 0
	}
	mark := b[i+1 : len(b)-1]
	unit := 0
	switch {
	case strings.HasSuffix(mark, "k"):
		unit = 1_000
	case strings.HasSuffix(mark, "m"):
		unit = 1_000_000
	default:
		return b, 0
	}
	num := mark[:len(mark)-1]
	if strings.Trim(num, "0123456789.") != "" {
		return b, 0
	}
	n, err := strconv.ParseFloat(num, 64)
	if err != nil || n <= 0 {
		return b, 0
	}
	return b[:i], int(n * float64(unit))
}

// variantSuffix is a word a proxy puts after a model's id to name the
// level or speed it serves the model at: CLIProxyAPI's Antigravity
// channel lists gemini-3.8-flash-high, claude-opus-5-5-high,
// claude-opus-4-6-thinking and gpt-oss-120b-medium, and its xAI channel
// grok-3-mini-fast. Its "(high)" form is found's.
var variantSuffix = lazyre.New(`(?i)-(minimal|low|medium|high|xhigh|max|thinking|fast)$`)

// Unsuffixed is id with a proxy's level or speed word taken off
// (variantSuffix), and whether it had one. It is for borrowing levels a
// model has no word on alone: the vendor's own list, which may name a
// model so, goes first.
func Unsuffixed(id string) (string, bool) {
	if loc := variantSuffix.FindStringIndex(id); loc != nil && loc[0] > 0 {
		return id[:loc[0]], true
	}
	return "", false
}

// cutAt is s before sep: "gpt-5.4(high)" is gpt-5.4, "glm-5:free" glm-5.
func cutAt(s string, sep byte) string {
	if i := strings.IndexByte(s, sep); i > 0 {
		return s[:i]
	}
	return s
}

// routerIDs are ids that name a vendor's router, not a model: OpenRouter's
// openrouter/auto, model-oracle-ai's auto, Kilo's kilo-auto/free and the
// rest are each their own, and a plugin's "auto" (豆包工作 picks Doubao's
// model) is none of them. Without a path they were taken for one model,
// and every provider's "auto" was given that model's levels, images and
// window: pi offered thinking levels and image input for 豆包工作's auto.
// What a provider's own list says of its router (ListedBy) still holds.
// Only ids no vendor gives a model are here: "fast" and "balanced" are
// trustedrouter's and Kilo's routers, but a vendor may name a model so.
var routerIDs = map[string]bool{"auto": true, "default": true, "free": true}

// bareID is a model's id without the vendor's prefix, lowercase.
func bareID(id string) string {
	id = strings.ToLower(id)
	if i := strings.LastIndexByte(id, '/'); i >= 0 {
		id = id[i+1:]
	}
	return id
}

// bedrockGeos are the geographies a Bedrock inference profile's id starts
// with.
var bedrockGeos = []string{"global.", "us.", "us-gov.", "eu.", "apac.", "jp.", "au.", "ca.", "in."}

// unprofiled is a Bedrock inference profile's id without its geography
// (apac.anthropic.claude-opus-5-5 is anthropic.claude-opus-5-5): models.dev
// lists each model in only some of them, the model id in all.
func unprofiled(b string) (string, bool) {
	for _, g := range bedrockGeos {
		if r, ok := strings.CutPrefix(b, g); ok && strings.Contains(r, ".") {
			return r, true
		}
	}
	return "", false
}
