package codex

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/platform/proc/tool"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// ClientVersion is the oldest Codex CLI version the models list is
// asked for and requests say they are: npm's latest @openai/codex on
// 2026-11-18. The list leaves out models newer than the client asking
// (each entry's minimal_client_version): GPT-6.2 Sol and Astra need
// 0.166.0, and at the 0.159.0 this was before, a user with no newer Codex
// CLI never saw them (zzstar101 and m0eaki on X). A fixed version goes
// stale as Codex releases, so npm's latest counts too (Published).
const ClientVersion = "0.169.1"

var VersionCache struct {
	sync.Mutex
	V  string
	At time.Time
}

// npmLatest is the @openai/codex the npm registry in use names as
// latest, the release its installs and `npm i -g @openai/codex` get: the
// registry set in magpie or in the user's setup, npm's own only when none
// is (plugin.NPMLatest, #8233); a var so tests can serve one.
var npmLatest = func(ctx context.Context) (string, error) {
	return plugin.NPMLatest(ctx, "@openai/codex")
}

// AskInTests is whether a test binary asks it: never, unless a test
// serves one.
var AskInTests = false

// publishedEvery is how often npm is asked again.
const publishedEvery = 6 * time.Hour

var PublishedCache struct {
	sync.Mutex
	V      string    // the latest read, "" before one is
	At     time.Time // when it was last asked
	Asking bool
}

// Published is npm's latest Codex CLI as last read, "" before it is:
// asked in the background at most every publishedEvery, of the
// registry in use (its mirror first with the 「国内镜像」 switch, when it is
// npm's own), and never from a test binary unless a test serves one
// (AskInTests).
func Published() string {
	PublishedCache.Lock()
	defer PublishedCache.Unlock()
	v := PublishedCache.V
	if PublishedCache.Asking || time.Since(PublishedCache.At) < publishedEvery || testing.Testing() && !AskInTests {
		return v
	}
	PublishedCache.Asking = true
	go func() {
		found := askPublished()
		PublishedCache.Lock()
		if found != "" {
			PublishedCache.V = found
		}
		PublishedCache.At, PublishedCache.Asking = time.Now(), false
		PublishedCache.Unlock()
	}()
	return v
}

var releaseRe = lazyre.New(`^\d{1,4}\.\d{1,4}\.\d{1,6}$`)

// askPublished is the version the registry says is latest, or ""
// when it can't be read or isn't a release version (an alpha is never
// named: the backend's lists and requests are a release's). A registry
// of the user's that doesn't answer leaves it unread; npm's own is not
// asked in its place.
func askPublished() string {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	v, err := npmLatest(ctx)
	if err != nil || !releaseRe.MatchString(v) {
		return ""
	}
	return v
}

// CLIVersion is what the codex CLI at exe says its version is; a var
// so tests can fake it.
var CLIVersion = tool.Version

// Executable finds the codex CLI; a var so tests can fake it. Beyond
// PATH it looks where npm, nvm, bun, volta, pnpm, mise and the standalone
// installer put it, which a desktop app's PATH lacks.
var Executable = func() string {
	if p, err := tool.LookPath("codex"); err == nil {
		return p
	}
	// on Windows npm's codex.cmd, never the sh shim npm leaves alone when
	// an install fails partway, which Windows can't run (CLJY on Discord)
	return tool.In("codex", tool.UserBinDirs())
}

// ParseModels reads the backend's list, the listed ones in its order.
func ParseModels(b []byte) []catalog.Model {
	var list struct {
		Models []struct {
			Slug        string   `json:"slug"`
			DisplayName string   `json:"display_name"`
			Visibility  string   `json:"visibility"`
			Priority    int      `json:"priority"`
			Input       []string `json:"input_modalities"`
			Levels      []struct {
				Effort string `json:"effort"`
			} `json:"supported_reasoning_levels"`
			Context int `json:"context_window"`
			Max     int `json:"max_context_window"`
			Tiers   []struct {
				ID string `json:"id"`
			} `json:"service_tiers"`
		} `json:"models"`
	}
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	sort.SliceStable(list.Models, func(i, j int) bool { return list.Models[i].Priority < list.Models[j].Priority })
	var out []catalog.Model
	for _, m := range list.Models {
		if m.Slug == "" || m.Visibility == "hide" {
			continue
		}
		mm := catalog.Model{ID: m.Slug, Name: m.DisplayName, Provider: "openai", Context: m.Context}
		if m.Max > m.Context {
			mm.MaxContext = m.Max
		}
		if m.Input != nil {
			yes := slices.Contains(m.Input, "image")
			mm.ImageInput, mm.Images = &yes, yes
			// every kind it lists, audio too, not image alone: a model
			// Codex sends a sound to is listed as one that takes it, and
			// the gateway sends it one
			mm.InputModalities = catalog.Kinds(m.Input)
		}
		for _, l := range m.Levels {
			mm.Efforts = append(mm.Efforts, l.Effort)
		}
		for _, t := range m.Tiers {
			mm.Tiers = append(mm.Tiers, t.ID)
		}
		out = append(out, mm)
	}
	return out
}

// ListRound is how far apart two accounts' lists may be fetched and still
// count as one look: lists fetched in one refresh are moments apart, and a
// model one has and the other lacks there is the plans' difference, not
// a list older than the model (TestCodexProviderListsEveryAccountsModels,
// TestAntigravityPoolRoutesDiscoveredModels).
const ListRound = 10 * time.Minute

// SavedListAge is how old a saved account's list is before it is
// asked for again, and SavedAtOnce how many of those one fetch of the
// active account's list asks. The active account's list is asked every
// accountListAge (KeepAccountsListed) as Codex asks its own; asking every
// switched-on saved account's beside it each hour was a burst of N
// /codex/models calls from one address for accounts no Codex was using
// (the audit after owl's deactivated accounts, 10-30). A plan's models
// change seldom: once a day, one account a look, so they drift apart.
// BehindRetry is how long a saved account's list asked for an older
// Codex (codexListBehind) waits after a try before it is asked again:
// each such list is asked at once, as one with none, but one that keeps
// failing waits.
const (
	SavedListAge = 24 * time.Hour
	SavedAtOnce  = 1
	BehindRetry  = time.Hour
)

// SavedAsked is when each saved account's list was last asked for,
// fetched or not, so one that keeps failing (a deactivated account) waits
// its day like the others instead of being first every look.
var SavedAsked = struct {
	sync.Mutex
	M map[string]time.Time
}{M: map[string]time.Time{}}

// SavedNow is codexFetchSaved's clock; a var so tests can move it.
var SavedNow = time.Now

// UnknownLevels are the levels Codex is offered on a model magpie
// has no word on (CodexEfforts): the three every API that takes a
// reasoning effort reads, OpenAI's Chat and Responses and the relays
// copying them.
var UnknownLevels = []string{"low", "medium", "high"}

// FastTier is Fast's service tier as Codex sends it.
const FastTier = "priority"

// UltraTier is Codex's Ultra Fast, the tier faster than priority.
const UltraTier = "ultrafast"
