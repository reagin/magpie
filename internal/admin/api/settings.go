package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/privacy/masking"
	"github.com/yetone/magpie/internal/privacy/maskrec"
	"github.com/yetone/magpie/internal/privacy/redact"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/settings"
)

// settingKeys are the settings POST /api/settings saves, by their JSON
// names. Every other field is kept as saved, or set by a route of its own
// (secrets among them, which the page never reads back).
var settingKeys = []string{
	// the page's look: the theme and the accent (#rrggbb, "" for magpie's own)
	"theme", "accent",
	// usage
	"currency", "totalCurrency", "inUncached", "dayStart", "timeZone",
	// network
	"proxy", "pluginProxy",
	// privacy
	"redact", "redactPersonal", "redactKinds", "redactWords", "redactWordsAnyCase", "redactWordsWhole", "redactShape",
	"showRequestText", "noStats", "noUsageStats", "otel", "gatewayKeepDays", "gatewayKeepMB",
	// warm-ups and check-ins
	"codexWarmup", "claudeWarmup", "codexWarmAt", "claudeWarmAt", "codexWarmAts", "claudeWarmAts",
	"workbuddyCheckin", "traeCheckin", "minimaxCheckin", "qoderCheckin", "checkinAt",
	// models: replies, vision, images, speech, search
	"replyModel", "conciseOutput", "noLoopGuard", "claudeLeanPrompt", "claudeNoExtraUsage", "claudeRegionHold", "claudeWaysOut", "claudePrintMode", "refusalRetries", "retryAfterCap", "keepHeldAfter",
	"vision", "visionEffort", "imageGen", "videoGen", "speechToText", "textToSpeech", "imageTimeout", "videoTimeout", "imageResolution", "classifyTimeout",
	"videoVision", "videoVisionEffort", "speechLanguage", "speechVoice", "speechFormat", "builtinOn",
	// what every routing group does that says nothing of its own, and
	// where every provider's requests go on to after its own fallbacks
	"groupSink", "groupFirstToken", "groupPatience", "fallback",
	"searcher", "searcherThen", "searcherEffort", "searchFirst", "searchCount", "searchAll", "searchFetch",
}

// applySettings saves the settings body sends over those saved now: each
// key sent replaces its value whole, and a key not sent is kept. A key
// outside settingKeys is refused. clockZone, not a setting, is the zone
// the page's times of day were typed in.
func applySettings(body []byte) (settings.Settings, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return settings.Settings{}, err
	}
	var zone string
	if z, ok := fields["clockZone"]; ok {
		if err := json.Unmarshal(z, &zone); err != nil {
			return settings.Settings{}, fmt.Errorf("clockZone: %w", err)
		}
		delete(fields, "clockZone")
	}
	cur, err := settings.LoadChecked()
	if err != nil {
		return cur, err
	}
	in := cur
	v := reflect.ValueOf(&in).Elem()
	for key, raw := range fields {
		f, ok := settingField(key)
		if !ok || !slices.Contains(settingKeys, key) {
			return cur, fmt.Errorf("unknown setting %q", key)
		}
		// zeroed first: a map sent is the whole map, not merged into it
		fv := v.FieldByIndex(f.Index)
		fv.SetZero()
		dec := json.NewDecoder(bytes.NewReader(raw))
		if err := dec.Decode(fv.Addr().Interface()); err != nil {
			return cur, fmt.Errorf("%s: %w", key, err)
		}
	}
	// replyModel replaces the older memberModel, written only beside it
	if _, sent := fields["replyModel"]; sent {
		in.MemberModel = false
	}
	in.ClocksSetIn(cur, zone)
	if err := checkSettings(in, cur); err != nil {
		return cur, err
	}
	if err := settings.Save(in); err != nil {
		return cur, err
	}
	if cur.ShowRequestText && !in.ShowRequestText {
		maskrec.ForgetText()
		if gw := served.Load(); gw != nil {
			gw.ForgetRequestText()
		}
	}
	// whether agents are told every model takes images follows Vision
	// (provider.Described)
	if strings.TrimSpace(in.Vision) != strings.TrimSpace(cur.Vision) {
		catalog.Touched()
	}
	return in, nil
}

// settingField is the field of settings.Settings saved under the JSON
// name key.
func settingField(key string) (reflect.StructField, bool) {
	t := reflect.TypeFor[settings.Settings]()
	for i := range t.NumField() {
		f := t.Field(i)
		if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name == key {
			return f, true
		}
	}
	return reflect.StructField{}, false
}

// checkSettings refuses a model picked in in that magpie can't route to
// now; one picked before (cur's) is kept as it is.
func checkSettings(in, cur settings.Settings) error {
	if v := strings.TrimSpace(in.Vision); v != "" && v != "off" && v != cur.Vision {
		if _, _, ok := provider.Resolve(v); !ok {
			return fmt.Errorf("no model %s to describe images", v)
		}
	}
	if v := strings.TrimSpace(in.ImageGen); v != "" && v != "off" && v != cur.ImageGen {
		if gateway.DrawerMissingOf(v) != "" {
			return fmt.Errorf("no model %s to generate images", v)
		}
	}
	if v := strings.TrimSpace(in.SpeechToText); v != "" && v != "off" && v != cur.SpeechToText && gateway.AudioMissingOf(catalog.ServesTranscription, v) != "" {
		return fmt.Errorf("no model %s to turn speech into text", v)
	}
	if v := strings.TrimSpace(in.TextToSpeech); v != "" && v != "off" && v != cur.TextToSpeech && gateway.AudioMissingOf(catalog.ServesSpeech, v) != "" {
		return fmt.Errorf("no model %s to read text aloud", v)
	}
	if v := strings.TrimSpace(in.VideoGen); v != "" && v != "off" && v != cur.VideoGen && gateway.VideomakerMissingOf(v) != "" {
		return fmt.Errorf("no model %s to make videos", v)
	}
	if v := strings.TrimSpace(in.VideoVision); v != "" && v != "off" && v != cur.VideoVision && gateway.VideoSeerMissingOf(v) != "" {
		return fmt.Errorf("no model %s that takes video", v)
	}
	for _, v := range in.Fallback {
		if v = strings.TrimSpace(v); v == "" || slices.Contains(cur.Fallback, v) {
			continue
		}
		if !strings.Contains(v, "/") {
			return fmt.Errorf("a fallback is a model's id such as deepseek/deepseek-v4, or a routing group's such as group/coding, not %q", v)
		}
		if _, _, ok := provider.FallbackGroup(v); ok {
			continue
		}
		if _, _, ok := provider.ResolveRoute(v); !ok {
			return fmt.Errorf("no model or routing group %s to fall back to", v)
		}
	}
	for _, v := range append([]string{in.Searcher}, in.SearcherThen...) {
		if v = strings.TrimSpace(v); v != "" && v != "off" && v != cur.Searcher && !slices.Contains(cur.SearcherThen, v) {
			id, _, _ := strings.Cut(v, "/")
			if !slices.ContainsFunc(gateway.Searchers(), func(c gateway.SearcherChoice) bool { return c.Provider.ID == id }) {
				return fmt.Errorf("%s can't search the web for other models", id)
			}
		}
	}
	return nil
}

// settingsJSON is the Settings page: the settings, with every secret left
// out, and the facts its rows show.
type settingsJSON struct {
	settings.Settings
	Version string `json:"version"`
	Gateway string `json:"gateway"` // the endpoint, as agents reach it

	SavedProxies []savedProxyJSON `json:"proxies"`
	ProxyNow     string           `json:"proxyNow"`
	ProxySource  string           `json:"proxySource"`
	// SystemZone names the zone the server's clock is in, the days' zone
	// while TimeZone is empty: an IANA name where the system gives one,
	// else its offset now ("UTC+08:00")
	SystemZone string `json:"systemZone"`

	VisionAuto      string     `json:"visionAuto,omitempty"`
	VisionModels    []modelRef `json:"visionModels"`
	VisionMissing   string     `json:"visionMissing,omitempty"`
	VisionNotMarked []string   `json:"visionNotMarked,omitempty"`
	VisionEfforts   []string   `json:"visionEfforts,omitempty"`
	VisionEffortNow string     `json:"visionEffortNow,omitempty"`

	MaskRouteModels   []modelRef          `json:"maskRouteModels"`
	MaskingSet        string              `json:"maskingSet"`
	MaskingPrint      string              `json:"maskingPrint"`
	UnmaskedProviders []modelRef          `json:"unmaskedProviders"`
	DisabledHits      map[string][]string `json:"disabledHits,omitempty"`

	ImageGenAuto        string     `json:"imageGenAuto,omitempty"`
	ImageGenMissing     string     `json:"imageGenMissing,omitempty"`
	ImageGenShown       string     `json:"imageGenShown,omitempty"`
	ImageGenModels      []modelRef `json:"imageGenModels"`
	ImageGenHidden      bool       `json:"imageGenHidden,omitempty"`
	VideoGenAuto        string     `json:"videoGenAuto,omitempty"`
	VideoGenMissing     string     `json:"videoGenMissing,omitempty"`
	VideoGenModels      []modelRef `json:"videoGenModels"`
	SpeechToTextAuto    string     `json:"speechToTextAuto,omitempty"`
	SpeechToTextMissing string     `json:"speechToTextMissing,omitempty"`
	SpeechToTextModels  []modelRef `json:"speechToTextModels"`
	TextToSpeechAuto    string     `json:"textToSpeechAuto,omitempty"`
	TextToSpeechMissing string     `json:"textToSpeechMissing,omitempty"`
	TextToSpeechModels  []modelRef `json:"textToSpeechModels"`
	VideoVisionAuto     string     `json:"videoVisionAuto,omitempty"`
	VideoVisionMissing  string     `json:"videoVisionMissing,omitempty"`
	VideoVisionModels   []modelRef `json:"videoVisionModels"`
	VideoVisionEfforts  []string   `json:"videoVisionEfforts,omitempty"`
	VideoVisionNow      string     `json:"videoVisionEffortNow,omitempty"`

	SearchAPIs      []searchAPIJSON    `json:"searchAPIs"`
	SearchVendors   []searchVendorJSON `json:"searchVendors"`
	SearchProvider  string             `json:"searchProvider,omitempty"`
	SearchChoices   []searchChoiceJSON `json:"searchChoices"`
	SearchAuto      string             `json:"searchAuto,omitempty"`
	SearchUnused    string             `json:"searchUnused,omitempty"`
	SearchEfforts   []string           `json:"searchEfforts,omitempty"`
	SearchEffortNow string             `json:"searchEffortNow,omitempty"`
	SearchRelays    []string           `json:"searchRelays,omitempty"`
	SearchFailed    *searchFailedJSON  `json:"searchFailed,omitempty"`
	SearchLeftOut   []string           `json:"searchLeftOut,omitempty"`

	CodexWarmed  *time.Time `json:"codexWarmed,omitempty"`
	ClaudeWarmed *time.Time `json:"claudeWarmed,omitempty"`
	CodexUsers   []string   `json:"codexUsers,omitempty"`
	ClaudeUsers  []string   `json:"claudeUsers,omitempty"`

	WorkBuddy         bool                      `json:"workbuddy"`
	WorkBuddyCheckins []provider.Checkin        `json:"workbuddyCheckins,omitempty"`
	Trae              bool                      `json:"trae"`
	TraeCheckins      []provider.Checkin        `json:"traeCheckins,omitempty"`
	MiniMax           bool                      `json:"minimax"`
	MiniMaxCheckins   []provider.Checkin        `json:"minimaxCheckins,omitempty"`
	Qoder             bool                      `json:"qoder"`
	QoderCheckins     []provider.Checkin        `json:"qoderCheckins,omitempty"`
	CheckinAccounts   []provider.CheckinAccount `json:"checkinAccounts,omitempty"`
	CheckinPlugins    []provider.PluginCheckin  `json:"checkinPlugins,omitempty"`
	CheckinRelays     []provider.RelayCheckin   `json:"checkinRelays,omitempty"`

	FX fxJSON `json:"fx"`
}

func settingsState() settingsJSON {
	s := settingsJSON{Settings: settings.Load(), Version: gateway.Version, Gateway: gateway.ReachURL()}
	s.Settings = withoutSecrets(s.Settings)
	s.FX = costFX(s.Settings)
	s.ProxyNow, s.ProxySource = netproxy.Describe()
	s.SystemZone = systemZone()
	s.Settings.Proxies, s.SavedProxies = nil, savedProxies() // passwords stay on disk
	s.CodexWarmed, s.ClaudeWarmed = latest(provider.CodexWarmed()), latest(provider.ClaudeWarmed())
	s.CodexUsers, s.ClaudeUsers = loginUsers("codex"), loginUsers("claude")
	s.WorkBuddy, s.WorkBuddyCheckins = provider.HasWorkBuddy(), provider.WorkBuddyCheckins()
	s.Trae, s.TraeCheckins = provider.HasTrae(), provider.TraeCheckins()
	s.MiniMax, s.MiniMaxCheckins = provider.HasMiniMax(), provider.MiniMaxCheckins()
	s.Qoder, s.QoderCheckins = provider.HasQoder(), provider.QoderCheckins()
	s.CheckinPlugins = provider.PluginCheckins()
	s.CheckinRelays = provider.RelayCheckins()
	s.CheckinAccounts = provider.CheckinAccounts()
	s.VisionAuto, s.VisionModels, s.VisionMissing = gateway.AutoVision(), []modelRef{}, gateway.VisionMissing()
	s.VisionEfforts, s.VisionEffortNow = gateway.VisionEfforts(), gateway.VisionEffortNow()
	s.VideoVisionEfforts, s.VideoVisionNow = gateway.VideoVisionEfforts(), gateway.VideoVisionEffortNow()
	// the pickers below offer each provider's models the newest first
	// (elis_pina on X)
	newest := provider.NewestFirst(provider.Served())
	for _, e := range newest {
		if e.Images && (e.ImageInput == nil || *e.ImageInput) && (e.Group != "" || e.Provider.Ready()) {
			m := modelRef{ID: e.ID, Name: e.Name, Provider: e.Provider.ID, PName: e.Provider.Name, Icon: e.Provider.Icon}
			if e.Group != "" {
				m.Provider, m.PName = "", e.Group
			}
			s.VisionModels = append(s.VisionModels, m)
		} else if e.Group == "" && !e.Images && e.ImageInput == nil && e.Provider.AddedByAddress() && e.Provider.Ready() &&
			!slices.Contains(s.VisionNotMarked, cmp.Or(e.Provider.Name, e.Provider.ID)) {
			// unknown, not answered: one its list or the user said no to
			// (ModelImages) isn't counted
			s.VisionNotMarked = append(s.VisionNotMarked, cmp.Or(e.Provider.Name, e.Provider.ID))
		}
	}
	s.MaskingSet, s.MaskingPrint = masking.ExportText(s.Settings), masking.Fingerprint(s.Settings)
	s.MaskRouteModels = []modelRef{}
	// only a provider or a group set to go unmasked can take one (most have none)
	unmaskedAny := slices.ContainsFunc(provider.All(), provider.Provider.SkipsRedaction) ||
		slices.ContainsFunc(provider.Groups(), func(g provider.Group) bool { return g.Redact == provider.RedactOff })
	s.UnmaskedProviders = []modelRef{}
	for _, p := range provider.All() {
		if p.SkipsRedaction() {
			s.UnmaskedProviders = append(s.UnmaskedProviders, modelRef{ID: p.ID, Name: p.Name, Provider: p.ID, PName: p.Name, Icon: p.Icon})
		}
	}
	for _, pat := range s.DisabledModels {
		if s.DisabledHits == nil {
			s.DisabledHits = map[string][]string{}
		}
		s.DisabledHits[pat] = provider.DisabledHits(pat)
	}
	for _, e := range newest {
		if e.Group != "" || e.Provider.Ready() && !e.Provider.DecideOnly() {
			m := modelRef{ID: e.ID, Name: e.Name, Provider: e.Provider.ID, PName: e.Provider.Name, Icon: e.Provider.Icon}
			if e.Group != "" {
				m.Provider, m.PName = "", e.Group
			}
			if (e.Group != "" || e.Provider.SkipsRedaction()) && unmaskedAny && gateway.MaskRoute(e.ID) {
				s.MaskRouteModels = append(s.MaskRouteModels, m)
			}
		}
	}
	shownRefs(s.Settings, s.VisionModels)
	shownRefs(s.Settings, s.MaskRouteModels)
	searchState(&s)
	s.ImageGenAuto, s.ImageGenModels, s.ImageGenMissing = gateway.AutoDrawer(), []modelRef{}, gateway.DrawerMissing()
	for _, p := range provider.All() {
		if !p.On() || p.DecideOnly() {
			continue
		}
		// those unticked in its editor left out, but the one picked here
		// (321sssrt on X): a hidden pick still draws, and shows as picked
		for _, m := range catalog.NewestFirst(gateway.Drawers(p)) {
			if p.DrawerHidden(m.ID) && gateway.ListedDrawer(s.ImageGen) != p.ID+"/"+m.ID {
				continue
			}
			name := m.Name
			if name == "" {
				name = m.ID
			}
			s.ImageGenModels = append(s.ImageGenModels, modelRef{ID: p.ID + "/" + m.ID, Name: name, Provider: p.ID, PName: p.Name, Icon: p.Icon, VendorPicks: gateway.VendorPicksDrawer(p)})
		}
	}
	// the routing groups with a member that draws (7up6666 on X): a
	// group picked here draws on its members in its routing's order. One
	// of image models only isn't served to agents (jzw690 on X), so it is
	// listed from the groups themselves
	listed := map[string]bool{}
	for _, e := range provider.Served() {
		if e.Group != "" && gateway.GroupDraws(e.ID) {
			listed[e.ID] = true
			s.ImageGenModels = append(s.ImageGenModels, modelRef{ID: e.ID, Name: e.Name, PName: e.Group})
		}
	}
	for _, g := range provider.Groups() {
		if ref := g.Ref(); !g.Hidden && !g.Disabled && !listed[ref] && gateway.GroupDraws(ref) {
			s.ImageGenModels = append(s.ImageGenModels, modelRef{ID: ref, Name: cmp.Or(g.Name, g.ID), PName: g.ID})
		}
	}
	shownRefs(s.Settings, s.ImageGenModels)
	if v := gateway.ListedDrawer(s.ImageGen); v != s.ImageGen {
		s.ImageGenShown = v
	}
	s.ImageGenHidden = gateway.DrawerHidden(s.ImageGen)
	s.VideoGenAuto, s.VideoGenModels, s.VideoGenMissing = gateway.AutoVideomaker(), []modelRef{}, gateway.VideomakerMissing()
	for _, p := range provider.All() {
		if !p.On() || p.DecideOnly() {
			continue
		}
		// one unticked in its editor is left out, but the one picked here
		for _, m := range catalog.NewestFirst(gateway.Videomakers(p)) {
			if p.VideomakerHidden(m.ID) && s.VideoGen != p.ID+"/"+m.ID {
				continue
			}
			s.VideoGenModels = append(s.VideoGenModels, modelRef{ID: p.ID + "/" + m.ID, Name: cmp.Or(m.Name, m.ID), Provider: p.ID, PName: p.Name, Icon: p.Icon})
		}
	}
	shownRefs(s.Settings, s.VideoGenModels)
	s.SpeechToTextAuto, s.SpeechToTextMissing, s.SpeechToTextModels = gateway.FirstServing(catalog.ServesTranscription), gateway.AudioMissing(catalog.ServesTranscription), audioRefs(catalog.ServesTranscription, s.SpeechToText)
	s.TextToSpeechAuto, s.TextToSpeechMissing, s.TextToSpeechModels = gateway.FirstServing(catalog.ServesSpeech), gateway.AudioMissing(catalog.ServesSpeech), audioRefs(catalog.ServesSpeech, s.TextToSpeech)
	shownRefs(s.Settings, s.SpeechToTextModels)
	shownRefs(s.Settings, s.TextToSpeechModels)
	// the models that take video, each provider's newest first
	s.VideoVisionAuto, s.VideoVisionMissing, s.VideoVisionModels = gateway.AutoVideoSeer(), gateway.VideoSeerMissing(), []modelRef{}
	seers := gateway.VideoSeers()
	for _, e := range provider.NewestFirst(provider.Served()) {
		if e.Group == "" && slices.Contains(seers, e.ID) {
			s.VideoVisionModels = append(s.VideoVisionModels, modelRef{ID: e.ID, Name: e.Name, Provider: e.Provider.ID, PName: e.Provider.Name, Icon: e.Provider.Icon})
		}
	}
	shownRefs(s.Settings, s.VideoVisionModels)
	return s
}

// withoutSecrets is s with every key, token and password left out: they
// are set by their own routes, and never read back.
func withoutSecrets(s settings.Settings) settings.Settings {
	s.LANKey, s.GitHubToken = "", ""
	s.BarkKey, s.TelegramToken, s.DiscordWebhook = "", "", ""
	s.PushoverToken, s.PushoverUser = "", ""
	s.DingTalkWebhook, s.DingTalkSecret, s.ServerChanKey = "", "", ""
	s.UpdateHook, s.UpdateHookToken = "", ""
	s.Proxies = nil // savedProxies, the passwords left on disk
	return s
}

// systemZone is SystemZone: TZ when it names a zone (a container's
// usual way), else the zone the system's clock links to, else its offset
// now.
func systemZone() string {
	if tz := strings.TrimPrefix(os.Getenv("TZ"), ":"); settings.ValidTimeZone(tz) {
		return tz
	}
	if n := time.Local.String(); n != "Local" && settings.ValidTimeZone(n) {
		return n
	}
	// the zone file the system links to: .../zoneinfo/Asia/Shanghai
	if p, err := os.Readlink("/etc/localtime"); err == nil {
		if _, n, ok := strings.Cut(p, "zoneinfo/"); ok && settings.ValidTimeZone(n) {
			return n
		}
	}
	_, off := time.Now().Zone()
	if off == 0 {
		return "UTC"
	}
	sign := "+"
	if off < 0 {
		sign, off = "-", -off
	}
	return fmt.Sprintf("UTC%s%02d:%02d", sign, off/3600, off%3600/60)
}

func latest(ts map[string]time.Time) *time.Time {
	var out *time.Time
	for _, t := range ts {
		if out == nil || t.After(*out) {
			out = &t
		}
	}
	return out
}

type fxJSON struct {
	Rate  float64    `json:"rate"`
	At    *time.Time `json:"at,omitempty"`
	Stale bool       `json:"stale"`
	// Yuan, with the currency "provider", are the providers whose costs
	// are shown in yuan, as they sell in it (provider.PricesInYuan)
	Yuan []string `json:"yuan,omitempty"`
}

// costFX is currentFX with, for the currency "provider", which providers'
// costs are in yuan.
func costFX(s settings.Settings) fxJSON {
	out := currentFX()
	if s.Currency == settings.CurrencyByProvider {
		out.Yuan = provider.YuanPriced()
	}
	return out
}

// currentFX is the rate known now, never waited for: a stale one is asked
// for behind it and shown on the next look (#541: the state waited up to
// 4s on the network after each TTL, at every morning's start-up).
func currentFX() fxJSON {
	r := provider.Soon()
	out := fxJSON{Rate: r.CNYPerUSD, Stale: r.Stale()}
	if !r.At.IsZero() {
		at := r.At
		out.At = &at
	}
	return out
}

type searchAPIJSON struct {
	Vendor string `json:"vendor"`
	Name   string `json:"name"`
	Key    string `json:"key,omitempty"` // masked
	URL    string `json:"url,omitempty"`
	Ready  bool   `json:"ready"`
	// Keys is how many keys it has, Pick how a search picks among them
	// (provider.SearchPick*), and Quota whether what each has left can be
	// read (gateway.SearchQuotas)
	Keys  int    `json:"keys,omitempty"`
	Pick  string `json:"pick,omitempty"`
	Quota bool   `json:"quota,omitempty"`
	// Off: switched off, kept but never asked (#2286)
	Off bool `json:"off,omitempty"`
	// Mix: asked together with the others marked so, their pages merged
	// (provider.SearchAPI.Mix, #2845)
	Mix bool `json:"mix,omitempty"`
	// KeyList is each key in its order, masked, on or off, and resting
	// (辰林鸭~ on Discord)
	KeyList []searchKeyJSON `json:"keyList"`
}

// searchKeyJSON is one key of a search API as its list shows it: never
// the key itself, which only Copy and Show ask for.
type searchKeyJSON struct {
	Ref    string `json:"ref"` // provider.SearchKeyRef
	Masked string `json:"masked"`
	Off    bool   `json:"off,omitempty"`
	// Rest is why the gateway asks it last now, RestUntil until when
	// (websearch.KeyRest)
	Rest      string    `json:"rest,omitempty"`
	RestUntil time.Time `json:"restUntil,omitzero"`
}

// searchChoiceJSON is a provider that can search for a model that can't,
// with the model it searches with when none is named, and its models.
type searchChoiceJSON struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Icon      string     `json:"icon,omitempty"`
	Small     string     `json:"small"`
	SmallName string     `json:"smallName,omitempty"`
	Models    []modelRef `json:"models"`
	// Service is a Kimi Code plan, which searches by its search service:
	// named by itself, with no model
	Service bool `json:"service,omitempty"`
	// Own is a Google sign-in or an AI Studio key, which searches for its
	// own models first
	Own bool `json:"own,omitempty"`
	// Search is a ChatGPT account, which searches by the ChatGPT backend's
	// search ("<id>/@search") besides its models
	Search bool `json:"search,omitempty"`
}

type searchVendorJSON struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	KeysURL string `json:"keysURL,omitempty"`
	NeedURL bool   `json:"needURL,omitempty"` // one the user runs
	// KeyOptional: it can be added with no key (You.com's free search, #1626)
	KeyOptional bool `json:"keyOptional,omitempty"`
	// its own address, the one used while no base URL is set (#1580)
	Base string `json:"base,omitempty"`
	// Auth: a plugin's API that signs in as the plugin's provider, taking
	// no key (provider.SearchVendor.Auth)
	Auth *searchAuthJSON `json:"auth,omitempty"`
	// Reads: a plugin's API that reads pages too, which Read pages with
	// can pick (provider.SearchVendor.Reads)
	Reads bool `json:"reads,omitempty"`
}

// searchAuthJSON is the provider a search API signs in as: its name, and
// how many of its accounts are on (0 with none signed in).
type searchAuthJSON struct {
	Name     string `json:"name"`
	SignedIn bool   `json:"signedIn"`
	On       int    `json:"on"`
}

func searchState(s *settingsJSON) {
	names := map[string]string{}
	for _, e := range provider.Served() {
		names[e.ID] = cmp.Or(e.Shown(s.Settings), e.Model)
	}
	s.SearchAPIs, s.SearchVendors = []searchAPIJSON{}, []searchVendorJSON{}
	listed := map[string]bool{} // the search APIs on the list, not switched off
	for _, a := range provider.StoredSearchAPIs() {
		if !a.Off {
			listed[a.Vendor] = true
		}
		j := searchAPIJSON{Vendor: a.Vendor, Name: a.Name(), URL: a.URL, Ready: a.Ready(), Keys: len(a.Keys()), Pick: a.Pick, Quota: gateway.CanReadSearchQuota(a), Off: a.Off, Mix: a.Mix}
		if a.Key != "" {
			j.Key = a.MaskedKey()
		}
		j.KeyList = []searchKeyJSON{}
		for _, k := range a.SearchKeys() {
			kj := searchKeyJSON{Ref: provider.SearchKeyRef(k.Key), Masked: provider.MaskSearchKey(k.Key), Off: k.Off}
			if !k.Off {
				kj.Rest, kj.RestUntil = websearch.KeyRest(a.Vendor, k.Key)
			}
			j.KeyList = append(j.KeyList, kj)
		}
		s.SearchAPIs = append(s.SearchAPIs, j)
	}
	// the providers whose sign-in a search API on the list searches with
	// (agy-cli's agy): they search the web, as that API, so they aren't
	// named among the left out, though no model of theirs searches by
	// itself (Kayphoon on Discord)
	apiSearches := map[string]bool{}
	for _, v := range provider.AllSearchVendors() {
		j := searchVendorJSON{ID: v.ID, Name: v.Name, KeysURL: v.KeysURL, NeedURL: v.WantsURL(), KeyOptional: v.KeyOptional, Base: v.Base, Reads: v.Plugin != "" && v.Reads}
		if v.Auth != "" {
			name, p := provider.SearchSignIn(v)
			j.Auth = &searchAuthJSON{Name: name}
			if p != nil {
				j.Auth.SignedIn = true
				j.Auth.On = gateway.SearchAccountsOn(*p)
				if listed[v.ID] {
					apiSearches[p.ID] = true
				}
			}
		}
		s.SearchVendors = append(s.SearchVendors, j)
	}
	s.SearchProvider = gateway.Searcher()
	s.SearchAuto, s.SearchUnused = gateway.AutoSearcher(), gateway.SearcherUnused()
	s.SearchEfforts, s.SearchEffortNow = gateway.SearchEfforts(), gateway.SearchEffortNow()
	if f, ok := gateway.SearcherFailed(); ok {
		s.SearchFailed = &searchFailedJSON{Searcher: f.Searcher, Why: f.Why, NothingFound: f.NothingFound, NotSearched: f.NotSearched, Instead: f.Instead, At: f.At}
	}
	s.SearchChoices = []searchChoiceJSON{}
	for _, c := range gateway.Searchers() {
		p := c.Provider
		j := searchChoiceJSON{ID: p.ID, Name: p.Name, Icon: p.Icon, Small: c.Small, SmallName: names[p.ID+"/"+c.Small], Models: []modelRef{}, Service: c.Service, Own: c.Own, Search: c.Search}
		for _, m := range c.Models {
			id := p.ID + "/" + m.ID
			j.Models = append(j.Models, modelRef{ID: id, Name: cmp.Or(names[id], m.Name, m.ID), Provider: p.ID, PName: p.Name, Icon: p.Icon})
		}
		shownRefs(s.Settings, j.Models)
		s.SearchChoices = append(s.SearchChoices, j)
	}
	for _, p := range gateway.RelaysSaidToSearch() {
		s.SearchRelays = append(s.SearchRelays, p.Name)
	}
	for _, p := range provider.All() {
		if p.On() && !apiSearches[p.ID] && !slices.ContainsFunc(s.SearchChoices, func(c searchChoiceJSON) bool { return c.ID == p.ID }) && !slices.Contains(s.SearchRelays, p.Name) {
			s.SearchLeftOut = append(s.SearchLeftOut, p.Name)
		}
	}
}

// searchFailedJSON is gateway.SearchFailure as Settings shows it.
type searchFailedJSON struct {
	Searcher     string    `json:"searcher"`
	Why          string    `json:"why,omitempty"`
	NothingFound bool      `json:"nothingFound,omitempty"`
	NotSearched  bool      `json:"notSearched,omitempty"`
	Instead      string    `json:"instead,omitempty"` // who, named after it, searched in its place
	At           time.Time `json:"at"`
}

// loginState is whether magpie opens at login, as the system will act on
// it. A var for the tests: the real one asks the user's own system.
func loginUsers(agent string) []string {
	var out []string
	for _, l := range provider.Logins(agent) {
		if l.User != "" && !slices.ContainsFunc(out, func(u string) bool { return strings.EqualFold(u, l.User) }) {
			out = append(out, l.User)
		}
	}
	return out
}

// editRedactRule is rules with the one at at, which must still be was,
// changed to to: tidied and checked as an added rule is, in the same place.
// It is refused when that rule is no longer there (changed or removed
// meanwhile), when to has neither a prefix nor a pattern (taking a rule
// away is Remove), and when to is another rule already listed.
func editRedactRule(rules []redact.Rule, at int, was, to redact.Rule) ([]redact.Rule, error) {
	if at < 0 || at >= len(rules) || rules[at] != was {
		return nil, fmt.Errorf("that masking rule is no longer there: it was changed or removed meanwhile")
	}
	tidy, err := redact.CheckRules([]redact.Rule{to})
	if err != nil {
		return nil, err
	}
	if len(tidy) == 0 {
		return nil, fmt.Errorf("a masking rule needs a prefix or a regular expression")
	}
	for i, o := range rules {
		if i != at && o == tidy[0] {
			return nil, fmt.Errorf("the masking rule %s is there already", o.Kind)
		}
	}
	next := slices.Clone(rules)
	next[at] = tidy[0]
	return next, nil
}

// bindUsage is the user's UsageBound with from's cards shown inside to's
// on the Overview, or on their own again when to is "". One level only: a
// provider is not bound to itself, to one bound on, nor while others are
// shown inside its own card.
func bindUsage(m map[string]string, from, to string) (map[string]string, error) {
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	if from == "" {
		return nil, fmt.Errorf("no provider to bind")
	}
	out := maps.Clone(m)
	if out == nil {
		out = map[string]string{}
	}
	if to == "" {
		delete(out, from)
		return out, nil
	}
	if to == from {
		return nil, fmt.Errorf("%s can't be shown inside its own card", from)
	}
	if on, ok := out[to]; ok {
		return nil, fmt.Errorf("%s is shown inside %s already", to, on)
	}
	for k, v := range out {
		if v == from {
			return nil, fmt.Errorf("%s shows %s inside its card", from, k)
		}
	}
	out[from] = to
	return out, nil
}

// quotaEveryWake has KeepQuotasRead take its interval again, once the
// settings changed it.
var quotaEveryWake = make(chan struct{}, 1)

func wakeQuotaEvery() {
	select {
	case quotaEveryWake <- struct{}{}:
	default:
	}
}

// KeepQuotasRead reads the allowances in the background every QuotaEvery
// until ctx ends (provider.KeepQuotasRead), for the server to run while
// it serves.
func KeepQuotasRead(ctx context.Context) { provider.KeepQuotasRead(ctx, quotaEveryWake) }

func settingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/settings", func(rw http.ResponseWriter, r *http.Request) {
		writeJSON(rw, settingsState())
	})
	mux.HandleFunc("POST /api/settings", func(rw http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			fail(rw, err)
			return
		}
		if _, err := applySettings(body); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	quotaSettingRoutes(mux)
	searchSettingRoutes(mux)
	modelSettingRoutes(mux)
	// Settings › Proxy's Test (#2076): the address Cloudflare sees a request
	// from through the proxy in force, and without it
	mux.HandleFunc("POST /api/proxy/check", handleProxyCheck)
	mux.HandleFunc("POST /api/egress/check", handleEgressCheck)
	// the model an agent's request masking would change goes to as
	// written (jessyoungyu on X): "" masks it as before; else a model whose
	// every route the user set to go unmasked (gateway.MaskRoute)
	mux.HandleFunc("POST /api/settings/redact-route", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		v := strings.TrimSpace(in.Model)
		if v != "" && !gateway.MaskRoute(v) {
			fail(rw, fmt.Errorf("%s can't take requests unmasked: pick a model on this computer or your network whose provider is set to Send requests unmasked, with no fallback elsewhere", v))
			return
		}
		s := settings.Load()
		s.RedactRouteTo = v
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	codexSettingRoutes(mux)
	checkinSettingRoutes(mux)
	maskingSettingRoutes(mux)
	searchAPIRoutes(mux)
}

// quotaSettingRoutes are the settings of how allowances are read and
// shown: used or left, read when needed or only when asked, and how often
// in the background.
func quotaSettingRoutes(mux *http.ServeMux) {
	// whether usage reads as used or left: the Usage page's toggle and
	// Settings', for every meter and the menu bar alike (#122)
	// the Usage page's arrangement of its allowance cards: their order,
	// the cards and the window rows its Overview leaves out, and a
	// provider whose cards it shows inside another's (Bound; To "" shows
	// them on their own again); one not sent stays as it is
	mux.HandleFunc("POST /api/usage/arrange", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Order         *[]string
			CardsHidden   *[]string
			WindowsHidden *[]string
			Bound         *struct{ From, To string }
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		if in.Bound != nil {
			m, err := bindUsage(s.UsageBound, in.Bound.From, in.Bound.To)
			if err != nil {
				fail(rw, err)
				return
			}
			s.UsageBound = m
		}
		if in.Order != nil {
			s.UsageOrder = *in.Order
		}
		if in.CardsHidden != nil {
			s.UsageCardsHidden = *in.CardsHidden
		}
		if in.WindowsHidden != nil {
			s.UsageWindowsHidden = *in.WindowsHidden
		}
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	mux.HandleFunc("POST /api/settings/quota-left", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ On bool }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		s.QuotaLeft = in.On
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// when allowances are read: whenever magpie needs them, or only when
	// the user asks (#1518)
	mux.HandleFunc("POST /api/settings/quota-reads", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Reads string `json:"reads"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		s.QuotaReads = in.Reads
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		wakeQuotaEvery() // which holds the background refresh too
		writeJSON(rw, settingsState())
	})
	// how often the allowances are read in the background, 0 for off
	// (Axel Burks on Discord)
	mux.HandleFunc("POST /api/settings/quota-every", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Every int `json:"every"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		s.QuotaEvery = in.Every
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		wakeQuotaEvery()
		writeJSON(rw, settingsState())
	})
}

// searchSettingRoutes are Settings › Models › Web search: searching
// for a model that searches by itself, magpie's web_fetch, the results a
// search is answered with, and what reads a page.
func searchSettingRoutes(mux *http.ServeMux) {
	// whether magpie searches for a model whose provider searches by itself
	// too (Settings › Models › Web search)
	mux.HandleFunc("POST /api/settings/search-all", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			On bool `json:"on"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		s.SearchAll = in.On
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// whether a search turn whose model has no fetch tool of its own gets
	// magpie's guarded web_fetch (Settings › Models › Web search, #9030)
	mux.HandleFunc("POST /api/settings/search-fetch", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			On bool `json:"on"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		s.SearchFetch = in.On
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// how many results a search that names no count is answered with
	// (Settings › Models › Web search, #5545): 0 for the default; one
	// out of range is refused by Save and nothing is written
	mux.HandleFunc("POST /api/settings/search-count", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ N int }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		if s.SearchCount != in.N {
			s.SearchCount = in.N
			if err := settings.Save(s); err != nil {
				fail(rw, err)
				return
			}
		}
		writeJSON(rw, settingsState())
	})
	// what reads a page for web_fetch and the chat page's read_url (Settings
	// › Models › Web search › Read pages with; iwinux on Discord): "" for
	// magpie's own fetch, or a search API on the list a plugin gives that
	// reads pages; any other is refused with nothing written
	mux.HandleFunc("POST /api/settings/page-reader", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Vendor string `json:"vendor"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if in.Vendor != "" {
			v, ok := provider.SearchVendorOf(in.Vendor)
			listed := slices.ContainsFunc(provider.StoredSearchAPIs(), func(a provider.SearchAPI) bool { return a.Vendor == in.Vendor })
			if !ok || v.Plugin == "" || !v.Reads || !listed {
				http.Error(rw, fmt.Sprintf("%s is not a search API on the list that reads pages", in.Vendor), http.StatusBadRequest)
				return
			}
		}
		s := settings.Load()
		if s.PageReader != in.Vendor {
			s.PageReader = in.Vendor
			if err := settings.Save(s); err != nil {
				fail(rw, err)
				return
			}
		}
		writeJSON(rw, settingsState())
	})
}

// modelSettingRoutes are the settings of how models are named and told:
// their names in the agents' lists and /v1/models, the load a busy one
// goes behind at, what routing saved and its tokens shown, the context
// window told, and the models turned off.
func modelSettingRoutes(mux *http.ServeMux) {
	// whether the agents' lists name a model with its provider's after it or
	// alone (#335): their files are written again, and Codex asks again
	mux.HandleFunc("POST /api/settings/plain-names", func(rw http.ResponseWriter, r *http.Request) {
		// Mode is on, own (#92: not on the names the user gave), off, id
		// (#8645: Model IDs as names) or first (Sinian__ on X: the
		// provider before the name); a body of On alone is the two-way
		// switch's, On meaning plain
		var in struct {
			On   bool
			Mode string
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		set := func() error { return provider.SetPlainNames(in.On) }
		if in.Mode != "" {
			set = func() error { return provider.SetSuffixMode(in.Mode) }
		}
		if err := set(); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// whether the gateway's /v1/models lists each model by its id without
	// the provider as well (settings.BareModelIDs, love1sbug on X), or
	// with only, by that id alone (BareModelIDsOnly, qQianye on X)
	mux.HandleFunc("POST /api/settings/bare-ids", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ On, Only bool }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := provider.SetBareIDs(in.On, in.Only); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// the load over which a model its plugin says is busy goes behind
	// the others (settings.BusyLoad, axelburks on Discord): 0 for off
	mux.HandleFunc("POST /api/settings/busy-load", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ At int }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		if s.BusyLoad != in.At {
			s.BusyLoad = in.At
			if err := settings.Save(s); err != nil {
				fail(rw, err)
				return
			}
		}
		writeJSON(rw, settingsState())
	})
	// what the routing groups saved, shown or not: {"on"} is Routing
	// savings everywhere (NoSavings), and On brings the small cards back
	// too; {"card"} is the small cards alone (NoSavingsCard), which their
	// × turns off and leaves the Routing groups page's panel be (chen, 12-05);
	// {"panel"} is that panel alone (NoSavingsPanel), its Hide (chen, 12-06),
	// and On brings it back as well; {"groups"} is the line under each
	// group's Tokens row (NoGroupSavings, chen, 12-07), with a row of its
	// own, and On brings it back too: On shows everything Off hid
	// (OnurBennm on X)
	mux.HandleFunc("POST /api/settings/savings", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ On, Card, Panel, Groups *bool }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if in.On == nil && in.Card == nil && in.Panel == nil && in.Groups == nil {
			http.Error(rw, `send "on", "card", "panel" or "groups"`, http.StatusBadRequest)
			return
		}
		s, err := settings.LoadChecked()
		if err != nil {
			fail(rw, err)
			return
		}
		if in.On != nil {
			s.NoSavings = !*in.On
			if *in.On {
				s.NoSavingsCard, s.NoSavingsPanel, s.NoGroupSavings = false, false, false
			}
		}
		if in.Card != nil {
			s.NoSavingsCard = !*in.Card
		}
		if in.Panel != nil {
			s.NoSavingsPanel = !*in.Panel
		}
		if in.Groups != nil {
			s.NoGroupSavings = !*in.Groups
		}
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// whether every routing group's Tokens row is shown (NoGroupTokens,
	// chen on Discord, 12-09): the row's right-click Hide this line and
	// Settings › General › Advanced's Tokens on group cards
	mux.HandleFunc("POST /api/settings/group-tokens", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ On *bool }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if in.On == nil {
			http.Error(rw, `send "on"`, http.StatusBadRequest)
			return
		}
		s, err := settings.LoadChecked()
		if err != nil {
			fail(rw, err)
			return
		}
		s.NoGroupTokens = !*in.On
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// whether Codex and Claude Code are told a model's whole context window
	// or the working one (settings.FullContext): their lists are written
	// again
	mux.HandleFunc("POST /api/settings/full-context", func(rw http.ResponseWriter, r *http.Request) {
		// At, when given, is a threshold to compact at instead, in
		// tokens: 0 is the working window again (#876)
		var in struct {
			On bool
			At *int
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		err := provider.SetFullContext(in.On)
		if err == nil && !in.On && in.At != nil {
			err = provider.SetCompactAt(*in.At)
		}
		if err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// the longest context window any model is told (settings.ContextCap):
	// At 0 takes the cap away; a model's or provider's own window stays
	mux.HandleFunc("POST /api/settings/context-cap", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ At int }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := provider.SetContextCap(in.At); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// whether that longest context also holds a window the user set
	// (settings.ContextCapAll)
	mux.HandleFunc("POST /api/settings/context-cap-mode", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ All bool }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := provider.SetContextCapAll(in.All); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// where Codex's requests for a thread's title go (#705): "" as Codex
	// sends them, "off", or a model's id
	// the models turned off for every request through magpie (#1867), each
	// an id or a glob, the list sent whole
	mux.HandleFunc("POST /api/settings/disabled-models", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ Models []string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := provider.SetDisabledModels(in.Models); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
}

// codexSettingRoutes are the settings of the Codex accounts: the service
// tier Codex's requests go at, the warm-ups (Claude's too), when their
// resets are spent, and their credits.
func codexSettingRoutes(mux *http.ServeMux) {
	// the service tier every request of Codex's goes at (JackyFill on X):
	// "" as Codex asks it, "default" with none, "priority" or "ultrafast"
	mux.HandleFunc("POST /api/settings/codex-service-tier", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ Tier string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := codex.SetServiceTier(in.Tier); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// Warm up now: one Codex or Claude account's warm-up sent at once, and
	// why it failed
	mux.HandleFunc("POST /api/warm-now", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ Agent, User string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := provider.WarmNow(r.Context(), in.Agent, in.User); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, map[string]bool{"ok": true})
	})
	// Warm up all: each of a Codex or Claude agent's accounts in use and not
	// in a window already warmed at once, and what each came to
	mux.HandleFunc("POST /api/warm-all", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ Agent string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		rs, err := provider.WarmAll(r.Context(), in.Agent)
		if err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, map[string]any{"results": rs})
	})
	// whether a Codex account spends one of its resets by itself once its
	// week is used up, the Usage card's toggle, set on its own
	// a Codex account's own daily warm-up time: "06:00", "off", or "" to
	// follow the one for all (#957)
	mux.HandleFunc("POST /api/settings/codex-warm-at", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ User, At, Zone string } // Zone: the browser's, the time's (plugins#1346)
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := codex.SetWarmAt(in.User, in.At, in.Zone); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// a Codex account's auto-use of its resets: at both times, or with When
	// ("week" or "expiring") at that one alone, the other kept (#2078)
	mux.HandleFunc("POST /api/settings/codex-auto-reset", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			User string
			On   bool
			When string
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if strings.TrimSpace(in.User) == "" {
			fail(rw, fmt.Errorf("which ChatGPT account?"))
			return
		}
		set := func() error { return codex.SetAutoReset(in.User, in.On) }
		if in.When != "" {
			set = func() error { return codex.SetAutoResetCase(in.User, in.When, in.On) }
		}
		if err := set(); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// how long before a Codex reset about to run out unused it is spent,
	// for every account with "before one expires" on; 0 is the default
	mux.HandleFunc("POST /api/settings/codex-reset-lead", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ Minutes int }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := codex.SetResetLead(in.Minutes); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// which Codex resets are spent by themselves, by the days they have
	// left: at least Least and at most Most, 0 for no bound (both 0 is
	// every one, the default)
	mux.HandleFunc("POST /api/settings/codex-reset-days", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ Least, Most int }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := codex.SetResetDays(in.Least, in.Most); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// how many hours before a used-up week renews no Codex reset is spent
	// by itself for it, 0 for never (the default; Steve055s on X)
	mux.HandleFunc("POST /api/settings/codex-reset-wait", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ Hours int }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := codex.SetResetWait(in.Hours); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// whether a Codex account spends its credits once its allowance is
	// used up, the Usage card's toggle, set on its own, and with Last
	// whether only after everything else (left as it is when not sent)
	mux.HandleFunc("POST /api/settings/codex-credits", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			User  string
			On    bool
			Last  *bool
			First *bool
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if strings.TrimSpace(in.User) == "" {
			fail(rw, fmt.Errorf("which ChatGPT account?"))
			return
		}
		// on alone keeps first or last as it was; either said sets it,
		// and one account has one of them
		mode := codex.CreditsOff
		if in.On {
			mode = codex.CreditsOn
			switch was := provider.CodexCreditsMode(in.User); {
			case in.Last != nil && *in.Last:
				mode = codex.CreditsLast
			case in.First != nil && *in.First:
				mode = codex.CreditsFirst
			case in.Last == nil && in.First == nil && (was == codex.CreditsLast || was == codex.CreditsFirst):
				mode = was
			}
		}
		if err := provider.SetCodexCreditsMode(in.User, mode); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
}

// checkinSettingRoutes are the daily check-ins each vendor, relay, plugin
// and account is pressed for, and their times, with the switches a plugin
// declares for its provider.
func checkinSettingRoutes(mux *http.ServeMux) {
	// whether WorkBuddy's daily check-in is pressed each day, the Usage
	// card's toggle (#694), set on its own as Settings' is
	mux.HandleFunc("POST /api/settings/workbuddy-checkin", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ On bool }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		s.WorkBuddyCheckin = in.On
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// and Trae CN's (#694)
	mux.HandleFunc("POST /api/settings/trae-checkin", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ On bool }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		s.TraeCheckin = in.On
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// and MiniMax Code's (#811)
	mux.HandleFunc("POST /api/settings/minimax-checkin", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ On bool }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		s.MiniMaxCheckin = in.On
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// and Qoder's daily credits
	mux.HandleFunc("POST /api/settings/qoder-checkin", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ On bool }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		s.QoderCheckin = in.On
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// a relay's daily check-in, on or off, by provider id
	mux.HandleFunc("POST /api/settings/relay-checkin", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Provider string
			On       bool
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := provider.SetRelayCheckin(in.Provider, in.On); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// one check-in's own time of day, by its By ("relay:<id>",
	// "plugin:<id>", "trae", "" WorkBuddy's): "21:30", or "" to follow the
	// time for every vendor (dsl_492)
	mux.HandleFunc("POST /api/settings/checkin-at", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ By, At, Zone string } // Zone: the browser's, the time's (plugins#1346)
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := provider.SetCheckinAt(in.By, in.At, in.Zone); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// and a plugin's own daily check-in, by its provider
	mux.HandleFunc("POST /api/settings/plugin-checkin", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Provider string
			On       bool
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if in.Provider == "" {
			fail(rw, errors.New("no provider"))
			return
		}
		s := settings.Load()
		s.PluginCheckins = maps.Clone(s.PluginCheckins)
		if s.PluginCheckins == nil {
			s.PluginCheckins = map[string]bool{}
		}
		s.PluginCheckins[in.Provider] = in.On
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// and a switch a plugin declares for its provider (auth.options, #2038),
	// by the plugin's own provider id, handed to the running host at once
	mux.HandleFunc("POST /api/settings/plugin-option", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Provider string
			Key      string
			On       bool
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if in.Provider == "" || !pluginOptionKey.MatchString(in.Key) {
			fail(rw, errors.New("no provider or no such option"))
			return
		}
		s := settings.Load()
		s.PluginOptions = maps.Clone(s.PluginOptions)
		if s.PluginOptions == nil {
			s.PluginOptions = map[string]map[string]bool{}
		}
		own := maps.Clone(s.PluginOptions[in.Provider])
		if own == nil {
			own = map[string]bool{}
		}
		own[in.Key] = in.On
		s.PluginOptions[in.Provider] = own
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		// best effort: a host that misses it reads them when it next starts
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		_ = plugin.SetProviderOptions(ctx)
		cancel()
		writeJSON(rw, settingsState())
	})
	// and one account's daily check-in, whichever vendor's (#1902): off
	// leaves it out while its vendor's is on
	mux.HandleFunc("POST /api/settings/checkin-account", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Key string
			On  bool
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if in.Key == "" {
			fail(rw, errors.New("no account"))
			return
		}
		s := settings.Load()
		off := slices.DeleteFunc(slices.Clone(s.CheckinOff), func(k string) bool { return k == in.Key })
		if !in.On {
			off = append(off, in.Key)
		}
		if len(off) == 0 {
			off = nil
		}
		s.CheckinOff = off
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
}

// maskingSettingRoutes are the user's own masking rules, and what is done
// with a value found besides masking it, or let go as written.
func maskingSettingRoutes(mux *http.ServeMux) {
	// the user's own masking rules, all of them each time: set on their own,
	// so a pattern that doesn't compile is said and the rest are kept (#195)
	mux.HandleFunc("POST /api/settings/redact-rules", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ Rules []redact.Rule }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		s.RedactRules = in.Rules
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// one masking rule changed in place (nf1qaz2w on Discord): the rule at
	// At, which must still be Was, becomes Rule, checked as an added one is.
	// A rule that can't be used is said and every rule is kept as it was.
	mux.HandleFunc("POST /api/settings/redact-rule", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			At   int         `json:"at"`
			Was  redact.Rule `json:"was"`
			Rule redact.Rule `json:"rule"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		next, err := editRedactRule(s.RedactRules, in.At, in.Was, in.Rule)
		if err != nil {
			fail(rw, err)
			return
		}
		s.RedactRules = next
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// what is done with a value of a kind found, other than masking it
	// (warn, block), all of them each time (#1977)
	mux.HandleFunc("POST /api/settings/redact-actions", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Actions map[string]string `json:"actions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		s.RedactActions = in.Actions
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// the values masking lets go as written, all of them each time (#1977)
	mux.HandleFunc("POST /api/settings/redact-allow", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Allow []string `json:"allow"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := settings.Load()
		s.RedactAllow = in.Allow
		if err := settings.Save(s); err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
}

// searchAPIRoutes are the web search APIs: added, changed, ordered or
// taken away, their keys, a key shown, and what each key has used of its
// limit.
func searchAPIRoutes(mux *http.ServeMux) {
	// a web search API added, given a new key or address, switched on or
	// off, or taken away; or the APIs put in a new order (#2286); or those
	// asked together named (Mix: two or more, or none for one at a time,
	// #2845)
	mux.HandleFunc("POST /api/settings/search-api", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Vendor, Key, URL, Pick string
			Remove                 bool
			On                     *bool
			Arrange                []string
			Mix                    []string
			// Append: the keys typed for an API added before go after its
			// own, which stay, rather than in their place
			Append bool
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		var err error
		switch {
		case in.Arrange != nil:
			err = provider.ArrangeSearchAPIs(in.Arrange)
		case in.Mix != nil:
			err = provider.MixSearchAPIs(in.Mix)
		case in.Remove:
			err = provider.RemoveSearchAPI(in.Vendor)
		case in.On != nil:
			err = provider.SwitchSearchAPI(in.Vendor, *in.On)
		case in.Append && in.Key != "" && slices.ContainsFunc(provider.StoredSearchAPIs(), func(a provider.SearchAPI) bool { return a.Vendor == in.Vendor }):
			if err = provider.SetSearchAPI(provider.SearchAPI{Vendor: in.Vendor, URL: in.URL, Pick: in.Pick}); err == nil {
				_, _, err = provider.AddSearchKeys(in.Vendor, in.Key)
			}
		default:
			err = provider.SetSearchAPI(provider.SearchAPI{Vendor: in.Vendor, Key: in.Key, URL: in.URL, Pick: in.Pick})
		}
		if err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, settingsState())
	})
	// one search API's list of keys (辰林鸭~ on Discord): keys added, one
	// removed or switched on or off, or the list put in a new order, each
	// key named by its ref (provider.SearchKeyRef), never by itself
	mux.HandleFunc("POST /api/settings/search-keys", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Vendor, Add, Ref string
			Remove           bool
			On               *bool
			Arrange          []string
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		var err error
		added, had := 0, 0
		switch {
		case in.Arrange != nil:
			err = provider.ArrangeSearchKeys(in.Vendor, in.Arrange)
		case in.Add != "":
			added, had, err = provider.AddSearchKeys(in.Vendor, in.Add)
		case in.Remove:
			err = provider.RemoveSearchKey(in.Vendor, in.Ref)
		case in.On != nil:
			err = provider.SwitchSearchKey(in.Vendor, in.Ref, *in.On)
		default:
			err = fmt.Errorf("nothing to change")
		}
		if err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, map[string]any{"settings": settingsState(), "added": added, "had": had})
	})
	// a search API's saved key, for its row's Show button (OnurBen on
	// Discord); like a provider's, it never leaves this machine
	mux.HandleFunc("POST /api/settings/search-key", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ Vendor, Ref string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if in.Ref != "" { // one key of its list
			k, err := provider.SearchKeyOf(in.Vendor, in.Ref)
			if err != nil {
				fail(rw, err)
				return
			}
			writeJSON(rw, map[string]string{"key": k})
			return
		}
		for _, a := range provider.StoredSearchAPIs() {
			if a.Vendor == in.Vendor {
				writeJSON(rw, map[string]string{"key": a.Key})
				return
			}
		}
		fail(rw, fmt.Errorf("no search API %q", in.Vendor))
	})
	// what each of a search API's keys has used of its limit (SlouchyQuill
	// on Discord), the keys masked; fresh reads again what was read lately
	mux.HandleFunc("POST /api/settings/search-quota", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Vendor string
			Fresh  bool
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		for _, a := range provider.StoredSearchAPIs() {
			if a.Vendor == in.Vendor {
				qs := gateway.SearchQuotas(r.Context(), a, in.Fresh)
				if qs == nil {
					qs = []gateway.SearchKeyQuota{}
				}
				writeJSON(rw, map[string]any{"keys": qs})
				return
			}
		}
		fail(rw, fmt.Errorf("no search API %q", in.Vendor))
	})
}
