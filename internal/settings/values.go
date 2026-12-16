package settings

import (
	"fmt"
	"net/url"
	"runtime"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/capre"
)

// CodexAutoReviewSession is the CodexAutoReview that runs Codex's
// auto-review on the session's own model.
const CodexAutoReviewSession = "session"

// CodexSubagentLead is CodexSubagentModel's value that puts every Codex
// subagent on the model its lead's own turns go on, whatever the lead
// names for it in spawn_agent.
const CodexSubagentLead = "lead"

// CodexTierStandard is the CodexServiceTier that sends Codex's requests
// with no service tier, the standard one, whatever Codex asked; the
// sentinel codex-rs itself uses for that (SERVICE_TIER_DEFAULT_REQUEST_VALUE).
const CodexTierStandard = "default"

// CodexOpens are the values CodexOpen may take, "" for the default.
var CodexOpens = []string{"", "app", "terminal"}

// CodexClients are the values CodexClient may take, "" for Codex CLI, the
// default. Each is a client OpenAI makes, and only those.
var CodexClients = []string{"", "desktop"}

// CodexServiceTiers are the values CodexServiceTier may take, "" (as
// Codex asks) first.
var CodexServiceTiers = []string{"", CodexTierStandard, "priority", "ultrafast"}

// Contrast's values beside "", which follows the system.
const (
	ContrastMore   = "more"
	ContrastNormal = "normal"
)

// UpdateStable is UpdateChannel's Stable: a version a week, an urgent one
// at once.
const UpdateStable = "stable"

// UpdateDaily is UpdateChannel's Daily: a version a day, the newest that
// passed its tests and has all its files, an urgent one at once.
const UpdateDaily = "daily"

// The values of Settings.UpdateSource; "" is automatic.
const (
	UpdateSourceSite   = "site"
	UpdateSourceGitHub = "github"
)

// What a reply's model name says (ReplyModel): the model asked for is "".
const (
	ReplyAsked  = "asked" // read as ""
	ReplyMember = "member"
	ReplyVendor = "vendor"
)

// ReplyModels are ReplyModel's values besides its default "".
var ReplyModels = []string{ReplyMember, ReplyVendor}

// CurrencyByProvider is Currency's choice of each provider's own currency.
const CurrencyByProvider = "provider"

// CostIn is the currency, usd or cny, a cost of one provider's calls is
// shown in: with Currency "provider", the one it prices in (yuan: whether
// it sells in China's yuan, provider.PricesInYuan), else Currency.
func (s Settings) CostIn(yuan bool) string {
	if s.Currency == CurrencyByProvider {
		if yuan {
			return "cny"
		}
		return "usd"
	}
	return s.TotalCostIn()
}

// TotalCostIn is the currency, usd or cny, a sum of several providers'
// costs is shown in: TotalCurrency with Currency "provider", else
// Currency.
func (s Settings) TotalCostIn() string {
	c := s.Currency
	if c == CurrencyByProvider {
		c = s.TotalCurrency
	}
	if c == "cny" {
		return "cny"
	}
	return "usd"
}

// TrayCostIn is the currency, usd or cny, the menu bar's and the tray
// tooltip's totals are shown in: TrayCurrency, else TotalCostIn.
func (s Settings) TrayCostIn() string {
	if s.TrayCurrency == "usd" || s.TrayCurrency == "cny" {
		return s.TrayCurrency
	}
	return s.TotalCostIn()
}

// Themes and Langs are the accepted values, in the order the UI offers them.
var (
	Themes     = []string{"system", "light", "dark"}
	Langs      = []string{"system", "en", "zh", "zh-TW", "ja", "de"}
	Trays      = []string{"panel", "window"}
	Currencies = []string{"usd", "cny", CurrencyByProvider}
	// TotalCurrencies are TotalCurrency's values, "" being usd.
	TotalCurrencies = []string{"usd", "cny"}
	// Warmups are CodexWarmup's and ClaudeWarmup's values,
	// off as "".
	Warmups = []string{"", "week", "all"}
	// TrayEvery are TrayUsageEvery's values, in minutes.
	TrayEvery = []int{1, 3, 5, 10, 30}
	// QuotaEveries are QuotaEvery's values, in minutes; 0 is off.
	QuotaEveries = []int{0, 5, 10, 15, 20, 30}
	// UpdateChannels are UpdateChannel's values: every version, Daily,
	// Stable.
	UpdateChannels = []string{"", UpdateDaily, UpdateStable}
	// ImageResolutions are ImageResolution's values; "" is the model's own
	ImageResolutions = []string{"", "1K", "2K", "4K"}
	// UpdateEveries are UpdateEvery's values, in minutes.
	UpdateEveries = []int{30, 60, 360, 1440}
	// TextSizes are TextSize's values, in percent. None is under 100: the
	// webviews' zoom on Windows and Linux (Wails' SetZoom) goes no lower.
	// 115 and 120 are the steps between 110 and 125 (WeltAn_X on X: 110
	// small, 125 crowded at 4K and 200%).
	TextSizes = []int{100, 110, 115, 120, 125, 150}
)

// SearchFirst's values: a provider's search first, saved as "", or the
// search APIs first.
const (
	SearchFirstModel = "model"
	SearchFirstAPI   = "api"
)

// DefaultTextSize is the text size of settings that have never had one
// saved. Windows' and Linux's body text is 14px against magpie's 13px at
// 100%, a size smaller than what is around it there, so they start at
// 110% (#914); the Mac's is 13px, as magpie's. A size once saved, 100%
// too, is kept as it is. A var so tests can be any system.
var DefaultTextSize = func() int {
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		return 110
	}
	return 100
}

// validAccent is an Accent other than magpie's own: a colour as #rrggbb.
var validAccent = capre.MustCompile(`^#[0-9A-Fa-f]{6}$`, 7)

// WallpaperShow's range and magpie's own, in percent of the picture
// seen on the page around the cards. At most 32: over a white picture on
// the dark theme (a black one on the light), text keeps 4.5:1 on the page
// and secondary text on a card (wallpaper-see.test.cjs measures it).
const (
	WallpaperShowMin  = 8
	WallpaperShowMax  = 32
	WallpaperShowSelf = 16
)

// WallpaperPath is the picture behind the window's pages, as it was
// chosen, in magpie's folder.
func WallpaperPath() string { return appdir.Join(Dir(), "wallpaper") }

var validTerminalBundleID = capre.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`, 255)

// SpeechFormats are the audio formats text_to_speech reads aloud in, the
// first its default (SpeechFormat).
var SpeechFormats = []string{"mp3", "wav", "opus", "aac", "flac"}

// languageCode is whether v is an ISO-639 language code: two or three
// lowercase letters.
func languageCode(v string) bool {
	if len(v) < 2 || len(v) > 3 {
		return false
	}
	for _, c := range v {
		if c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}

// CheckProxy says whether p is a proxy setting magpie takes: "" (follow),
// "direct", or an http://, https:// or socks5:// address (host:port
// meaning http). The global Proxy and a provider's own are both checked
// with it.
func CheckProxy(p string) error {
	p = strings.TrimSpace(p)
	if p == "" || p == "direct" {
		return nil
	}
	if IsProxyRef(p) {
		// a saved proxy: one that is there now
		return CheckProxyIn(p, Load().Proxies)
	}
	raw := p
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	if IsSSHAddress(raw) {
		// a login goes with it, which an address alone can't hold
		return fmt.Errorf("an SSH server is added as a saved proxy: Settings › Network › Add proxy › SSH")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || !slices.Contains([]string{"http", "https", "socks5", "socks5h"}, u.Scheme) {
		return fmt.Errorf("proxy must look like http://127.0.0.1:7890 or socks5://127.0.0.1:1080")
	}
	return nil
}
