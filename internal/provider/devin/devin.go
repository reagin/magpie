package devin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/platform/proc/tool"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/cursor"
)

// Executable finds the devin CLI; a var so tests can fake it.
var Executable = func() string {
	if p, err := tool.LookPath("devin"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	for _, p := range append([]string{filepath.Join(home, ".local", "bin", "devin")}, tool.SystemDirs("/usr/local/bin/devin", "/opt/homebrew/bin/devin")...) {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// CredentialsPath is where the CLI keeps its sign-in.
func CredentialsPath() string {
	if runtime.GOOS == "windows" {
		if app := appdir.Getenv("APPDATA"); app != "" {
			return filepath.Join(app, "devin", "credentials.toml")
		}
	}
	base := appdir.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "devin", "credentials.toml")
}

// IdentityTimeout is how long `devin auth status` is given: it asks
// Devin's servers, and on a real one took 3 to 11 seconds — the 10 seconds
// it had dropped the account now and then.
const IdentityTimeout = 30 * time.Second

// SignedOut says the CLI's own report is one of nobody signed in: it
// says so itself, or Devin's servers refused the account's token (a revoked
// or expired one) and the CLI prints that inside a report that still begins
// `Logged in`, with no account in it. A CLI that couldn't reach them says
// `Connection failed` instead, and one that ran out of time says nothing:
// neither is this, and both keep the account served (#154).
func SignedOut(out string) bool {
	for _, said := range []string{
		"Not logged in",
		"Authentication required",
		"Invalid token",
		"try logging out and logging in again",
	} {
		if strings.Contains(out, said) {
			return true
		}
	}
	return false
}

// ParseStatus reads `devin auth status`'s report:
//
//	Logged in (via Devin).
//	  ...
//	User:
//	  Name:              <handle>
//	  Email:             <email>
//	Account:
//	  Tier:              Devin Pro
//	  Plan:              Pro
func ParseStatus(out string) (user, plan string, ok bool) {
	if !strings.Contains(out, "Logged in") {
		return "", "", false
	}
	field := func(key string) string {
		for _, l := range strings.Split(out, "\n") {
			l = strings.TrimSpace(l)
			if v, found := strings.CutPrefix(l, key+":"); found {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	user = field("Email")
	if user == "" {
		user = field("Name")
	}
	plan = field("Tier")
	if plan == "" {
		plan = field("Plan")
	}
	return user, plan, true
}

// Family is one entry of `devin models list`: a name that follows the
// family's newest model, and the pinned variants under it.
type Family struct {
	UID     string
	Label   string
	Aliases []string
	Models  []catalog.Model
}

// Router says id is Adaptive or Fusion (the family or its model, in
// any case): they route between models inside Devin's own agent, and
// Devin's chat API answers either with 502 "no API providers are
// available". The plugin leaves them out of its list (parseFamilies).
func Router(id string) bool {
	id = strings.ToLower(strings.TrimSpace(id))
	return id == "adaptive" || id == "fusion"
}

// WithoutRouters is ids less Adaptive and Fusion.
func WithoutRouters(ids []string) []string {
	if !slices.ContainsFunc(ids, Router) {
		return ids
	}
	return slices.DeleteFunc(slices.Clone(ids), Router)
}

// ModelsFlatten is the family list as a flat catalog: the family's
// follow-newest id, then each of its variants. Adaptive and Fusion, which
// route between models inside Devin's own agent, aren't served by the API.
func ModelsFlatten(families []Family) []catalog.Model {
	var out []catalog.Model
	for _, f := range families {
		if Router(f.UID) {
			continue
		}
		// Devin's own numbers, which its list gives each variant and the family
		// takes from the one its id follows; models.dev's only for a family
		// Devin gave none for. A pinned variant (claude-opus-5-5-high) has its
		// family's window: without it Claude Code takes a 1M model for 200K
		// (no [1m] mark)
		window, most := f.Window(), f.Reply()
		if window == 0 {
			window = catalog.ContextOf(f.UID)
		}
		if most == 0 {
			most = catalog.OutputOf(f.UID)
		}
		// Devin's word on images, as its variants all say it (#417)
		images := f.Images()
		out = append(out, catalog.Model{ID: f.UID, Name: f.Label, Provider: "devin", Context: window, Output: most, ImageInput: images})
		// the family's fast run, one model for its fast variants as the
		// family's id is for the rest; not an id of Devin's, the gateway
		// asks for the variant at the effort (DevinVariant). One a family
		// of that name already is (swe-1.6-fast) isn't made up.
		for _, t := range f.Tiers() {
			if id := f.UID + "-" + t; !slices.ContainsFunc(families, func(g Family) bool { return g.named(id) }) {
				out = append(out, catalog.Model{ID: id, Name: f.Label + " " + tierLabel(t), Provider: "devin", Context: window, Output: most, ImageInput: images})
			}
		}
		for _, m := range f.Models {
			if m.Context == 0 {
				m.Context = window
			}
			if m.Output == 0 {
				m.Output = most
			}
			out = append(out, m)
		}
	}
	return out
}

// Window is how long a prompt a family takes, as its own models give it: the
// family id follows the family's newest, and its variants carry the numbers
// (swe-2's 262K, which models.dev doesn't have). 0 when Devin didn't say.
func (f Family) Window() int {
	for _, m := range f.Models {
		if m.Context > 0 {
			return m.Context
		}
	}
	return 0
}

// Reply is the most tokens a reply from the family may hold, likewise.
func (f Family) Reply() int {
	for _, m := range f.Models {
		if m.Output > 0 {
			return m.Output
		}
	}
	return 0
}

var devinEffort = lazyre.New(`-(none|min|minimal|low|medium|high|xhigh|max|fast|priority)$`)

// Known is models.dev's window and reply cap for a model id, with the
// effort suffix taken off: claude-opus-5-5-high-fast has claude-opus-5-5's.
func Known(id string) (window, most int) {
	for base := id; ; {
		if n := catalog.ContextOf(base); n > 0 {
			return n, catalog.OutputOf(base)
		}
		b := devinEffort.ReplaceAllString(base, "")
		if b == base {
			return 0, 0
		}
		base = b
	}
}

const (
	FamiliesFresh = 5 * time.Minute
	FamiliesRetry = time.Minute
)

type NoWaitKey struct{}

// NoWait marks a context whose caller must not wait on the devin CLI:
// the window's state, drawn after every click. DevinFamilies then answers
// with what it knows (or an error while nothing is known) and asks the
// CLI in the background, so the next state has it.
func NoWait(ctx context.Context) context.Context {
	return context.WithValue(ctx, NoWaitKey{}, true)
}

var ErrAsking = errors.New("devin models list: still being read")

// ParseModels reads `devin models list --format json`:
//
//	{"families": [{"family_label": "…", "family_uid": "…", "slug": "…",
//	  "aliases": ["…"], "variants": [{"model_uid": "…", "label": "…", …}]}]}
func ParseModels(b []byte) []Family {
	var list struct {
		Families []struct {
			FamilyUID   string   `json:"family_uid"`
			FamilyLabel string   `json:"family_label"`
			Aliases     []string `json:"aliases"`
			Variants    []struct {
				ModelUID string `json:"model_uid"`
				Label    string `json:"label"`
				// Devin's own numbers for the variant: how long a prompt it
				// takes and the most tokens its reply may hold
				Context int `json:"max_context_tokens"`
				Output  int `json:"max_output_tokens"`
			} `json:"variants"`
		} `json:"families"`
	}
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	var out []Family
	for _, f := range list.Families {
		if f.FamilyUID == "" {
			continue
		}
		fam := Family{UID: f.FamilyUID, Label: f.FamilyLabel, Aliases: f.Aliases}
		if fam.Label == "" {
			fam.Label = f.FamilyUID
		}
		for _, v := range f.Variants {
			if v.ModelUID == "" {
				continue
			}
			name := v.Label
			if name == "" {
				name = v.ModelUID
			}
			fam.Models = append(fam.Models, catalog.Model{ID: v.ModelUID, Name: name, Provider: "devin",
				Context: v.Context, Output: v.Output})
		}
		out = append(out, fam)
	}
	return out
}

// APIServer is where the CLI's Connect RPCs live; devinExchangeURL is
// where the callback's code trades for the credentials `devin auth login`
// would write — a var so tests can point it elsewhere.
const APIServer = "https://server.codeium.com"

// Credentials formats credentials.toml the way `devin auth login`
// writes it, with the hosts the exchange left out defaulted.
func Credentials(key, server, webapp, api string) []byte {
	if server == "" {
		server = "https://server.codeium.com"
	}
	if webapp == "" {
		webapp = "app.devin.ai"
	}
	if api == "" {
		api = "https://api.devin.ai"
	}
	var b strings.Builder
	for _, kv := range [][2]string{
		{"windsurf_api_key", key},
		{"api_server_url", server},
		{"devin_webapp_host", webapp},
		{"devin_api_url", api},
	} {
		fmt.Fprintf(&b, "%s = %s\n", kv[0], tomlString(kv[1]))
	}
	return []byte(b.String())
}

// tomlString quotes a TOML basic string; the values are plain ASCII tokens
// and URLs, so only the string's own delimiters need escaping.
func tomlString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func VariantIn(families []Family, model, effort string) string {
	for _, f := range families {
		if !f.named(model) || len(f.Models) == 0 {
			continue
		}
		if effort != "" {
			if id := f.byLevel("")[devinNearest(effort, f.efforts(""))]; id != "" {
				return id
			}
		}
		return f.Models[0].ID
	}
	// a family's fast run, which isn't an id of Devin's own: its variant
	// at the effort asked, or at the family's default effort
	for _, f := range families {
		for _, tier := range f.Tiers() {
			base, ok := strings.CutSuffix(model, "-"+tier)
			if !ok || !f.named(base) {
				continue
			}
			if effort == "" {
				effort = f.defaultLevel()
			}
			by, levels := f.byLevel(tier), f.efforts(tier)
			if id := by[devinNearest(effort, levels)]; id != "" {
				return id
			}
			return by[levels[0]]
		}
	}
	return model
}

// Split is an id Devin's config holds taken apart as magpie offers it:
// the model (a family, or a family's fast run) and the effort the id is at.
// A family's own id is at none — it follows the family's default — and an id
// no family has at an effort (glm-5-2-1m, one Devin no longer lists) is
// itself, at none.
func Split(families []Family, id string) (model, effort string) {
	for _, f := range families {
		for _, m := range f.Models {
			if m.ID != id || m.ID == f.UID {
				continue
			}
			tier, level := tierOf(id)
			if level == "" {
				return id, ""
			}
			if tier != "" {
				return f.UID + "-" + tier, level
			}
			return f.UID, level
		}
	}
	return id, ""
}

// Pick is the id to give Devin's config for a model and effort picked as
// magpie offers them (Split the other way round): a family's variant at
// the effort, or the nearest it has; the family's own id with no effort, so
// that it keeps following the family's default; a fast run's variant at the
// effort, or at the family's default one. Any other id goes as it is.
func Pick(families []Family, model, effort string) string {
	for _, f := range families {
		if f.named(model) && effort == "" {
			return model
		}
	}
	return VariantIn(families, model, effort)
}

// Offered is Devin's list as an agent's picker offers it: each family
// one model with the efforts its variants are at, as the provider lists it
// (Models), and Adaptive and Fusion — which Devin's own agent runs,
// though the API doesn't serve them — as the one model each.
func Offered(families []Family) []catalog.Model {
	var out []catalog.Model
	for _, f := range families {
		ms := Models([]Family{f})
		if len(ms) == 0 {
			ms = []catalog.Model{{ID: f.UID, Name: f.Label, Provider: "devin"}}
		}
		out = append(out, ms...)
	}
	return out
}

// named reports whether id is the family's own id or one of its aliases.
func (f Family) named(id string) bool {
	return f.UID == id || slices.Contains(f.Aliases, id)
}

// defaultLevel is the effort of the variant the family's id asks for when
// none is asked (its first), medium when that variant names none.
func (f Family) defaultLevel() string {
	if len(f.Models) > 0 {
		if tier, l := tierOf(f.Models[0].ID); tier == "" && l != "" {
			return l
		}
	}
	return "medium"
}

// devinLevels are the effort words Devin's variant ids end in (swe-2-high,
// …_HIGH, gpt-6-sol-none), and the level each is.
var devinLevels = []struct{ word, level string }{
	{"none", "none"}, {"xhigh", "xhigh"}, {"minimal", "minimal"}, {"min", "minimal"},
	{"low", "low"}, {"medium", "medium"}, {"high", "high"}, {"max", "max"},
}

// devinTiers are the words a variant id may end in after its effort, for a
// quicker run of the same model at that effort: claude-opus-5-5-high-fast,
// gpt-6-sol-high-priority. A family's variants in a tier are offered as one
// model of their own, the family's id and the word (claude-opus-5-5-fast),
// with the efforts they are at.
var devinTiers = []struct{ word, label string }{{"fast", "Fast"}, {"priority", "Priority"}}

// devinLevel is the effort a Devin id says it runs at, "" when it says
// none (glm-5-2-1m) or is in a tier (claude-opus-5-5-high-fast, whose
// effort tierOf finds).
func devinLevel(id string) string {
	id = strings.ToLower(id)
	for _, l := range devinLevels {
		if strings.HasSuffix(id, "-"+l.word) || strings.HasSuffix(id, "_"+l.word) {
			return l.level
		}
	}
	return ""
}

// tierOf is the tier a Devin id is in and the effort it runs at:
// claude-opus-5-5-high-fast is ("fast", "high"), swe-2-high ("", "high").
// A tier word with no effort before it (swe-1-6-fast) is no tier: that id
// is a model of its own, at none.
func tierOf(id string) (tier, level string) {
	low := strings.ToLower(id)
	for _, t := range devinTiers {
		for _, sep := range []string{"-", "_"} {
			if rest, ok := strings.CutSuffix(low, sep+t.word); ok {
				if l := devinLevel(rest); l != "" {
					return t.word, l
				}
			}
		}
	}
	return "", devinLevel(id)
}

// ModelEffort splits a Devin variant id into the model it runs and the
// effort it runs at, the way its own logs name a call (generation_model):
// swe-2-high is ("swe-2", "high"), claude-opus-5-5-high-fast
// ("claude-opus-5-5-fast", "high"), and an id that names no effort
// (glm-5-2-1m, swe-1-6-fast) is itself with none. No family list is needed:
// the effort and tier words are Devin's own (devinLevels, devinTiers).
func ModelEffort(id string) (model, effort string) {
	tier, level := tierOf(id)
	if level == "" {
		return id, ""
	}
	rest, sep := id, ""
	if tier != "" {
		rest, sep = id[:len(id)-len(tier)-1], id[len(id)-len(tier)-1:len(id)-len(tier)]
	}
	low := strings.ToLower(rest)
	for _, l := range devinLevels {
		if l.level != level {
			continue
		}
		for _, s := range []string{"-", "_"} {
			if strings.HasSuffix(low, s+l.word) {
				return rest[:len(rest)-len(l.word)-1] + sep + id[len(id)-len(tier):], level
			}
		}
	}
	return id, level
}

// EffortOf is the effort a Devin id runs at, in a tier or not.
func EffortOf(id string) string {
	_, l := tierOf(id)
	return l
}

// byLevel is the family's variant at each effort its ids say, in the tier
// ("" for none), the first at each.
func (f Family) byLevel(tier string) map[string]string {
	out := map[string]string{}
	for _, m := range f.Models {
		if t, l := tierOf(m.ID); t == tier && l != "" && m.ID != f.UID && out[l] == "" {
			out[l] = m.ID
		}
	}
	return out
}

// efforts are the levels the family's variants in the tier are at, lowest
// first.
func (f Family) efforts(tier string) []string {
	by := f.byLevel(tier)
	var out []string
	for _, l := range cursor.LevelRank {
		if by[l] != "" {
			out = append(out, l)
		}
	}
	return out
}

// Tiers are the tiers the family has variants at an effort in.
func (f Family) Tiers() []string {
	var out []string
	for _, t := range devinTiers {
		if len(f.byLevel(t.word)) > 0 {
			out = append(out, t.word)
		}
	}
	return out
}

// tierLabel is how a tier's model is named after its family's.
func tierLabel(tier string) string {
	for _, t := range devinTiers {
		if t.word == tier {
			return t.label
		}
	}
	return tier
}

// devinNearest is the one of levels nearest the level asked for, a tie
// going up, as the gateway fits an effort to a model's levels.
func devinNearest(want string, levels []string) string {
	at := slices.Index(cursor.LevelRank, want)
	if at < 0 || len(levels) == 0 || slices.Contains(levels, want) {
		return want
	}
	best, dist := want, len(cursor.LevelRank)
	for _, l := range levels {
		i := slices.Index(cursor.LevelRank, l)
		if d := max(i-at, at-i); d < dist || d == dist && i > at {
			best, dist = l, d
		}
	}
	return best
}

// Models is Devin's list as magpie offers it: each family one model,
// whose effort is picked as any model's is and turned into the variant at
// it by the gateway (DevinVariant), rather than 600-odd ids that are
// mostly one family at an effort each. See Collapse.
func Models(families []Family) []catalog.Model {
	return Collapse(ModelsFlatten(families), families, nil)
}

// Collapse is a list of Devin's ids with each family one model: the
// family's id, with the efforts its variants are at, and its fast run
// (claude-opus-5-5-fast) with the efforts its fast variants are at. A
// variant at an effort, fast or not, is left out, as is a family's only
// variant, which the family's id already asks for — unless the user picked
// it (keep) before the families were one model: it stays, at the one effort
// its id is at, and goes to Devin as it is. A variant at none (glm-5-2-1m)
// stays. families is the CLI list last read; without it the list is as
// saved, which a fetch already collapsed.
func Collapse(ms []catalog.Model, families []Family, keep []string) []catalog.Model {
	efforts := map[string][]string{}
	variants := map[string]catalog.Model{}
	drop := map[string]bool{}
	for _, f := range families {
		if e := f.efforts(""); len(e) > 0 {
			efforts[f.UID] = e
		}
		for _, t := range f.Tiers() {
			efforts[f.UID+"-"+t] = f.efforts(t)
		}
		for _, m := range f.Models {
			if m.ID == f.UID {
				continue
			}
			variants[m.ID] = m
			if EffortOf(m.ID) != "" || len(f.Models) == 1 {
				drop[m.ID] = true
			}
		}
	}
	var out []catalog.Model
	seen := map[string]bool{}
	for _, m := range ms {
		if seen[m.ID] || drop[m.ID] && !slices.Contains(keep, m.ID) {
			continue
		}
		if len(m.Efforts) == 0 {
			if e, ok := efforts[m.ID]; ok {
				m.Efforts = e
			} else if l := EffortOf(m.ID); l != "" {
				m.Efforts = []string{l}
			}
		}
		seen[m.ID] = true
		out = append(out, m)
	}
	// a picked variant a saved list no longer has
	for _, id := range keep {
		m, known := variants[id]
		if seen[id] || !known && EffortOf(id) == "" {
			continue
		}
		m.ID, m.Provider = id, "devin"
		if m.Name == "" {
			m.Name = id
		}
		if l := EffortOf(id); l != "" {
			m.Efforts = []string{l}
		}
		seen[id] = true
		out = append(out, m)
	}
	return out
}
