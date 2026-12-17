package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/platform/edit"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/platform/lastgood"
	"github.com/yetone/magpie/internal/platform/steady"
	"github.com/yetone/magpie/internal/privacy/redact"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// Save validates and writes the settings, preserving current recording
// consent and which agents' sessions may be read.
func Save(s Settings) error {
	defer lockFile()()
	return save(s, false)
}

// Edit saves the settings as edit leaves them, read and written under one
// lock, so a save between the two isn't lost. A file that can't be read
// is unknown, never empty: Edit then writes nothing, nor when edit fails.
func Edit(edit func(*Settings) error) error {
	defer lockFile()()
	s, err := loadChecked()
	if err != nil {
		return err
	}
	if err := edit(&s); err != nil {
		return err
	}
	return save(s, false)
}

// save is called under fileMu. Only the consent setter may replace recording.
func save(s Settings, recording bool) error { return saveOwn(s, recording, false) }

// saveOwn is save; reads says s's SessionReads is the one to write, where
// any other save keeps the file's.
func saveOwn(s Settings, recording, reads bool) error {
	defer filememo.Forget() // read again, where a request holds it
	// what is written is settled: a Settings read from an older file was
	// settled as it was read, and one made without reading has its Dock
	// choice read as that file's would be
	s = s.settleDock().settleVideo().normal()
	if err := s.checkPicks(); err != nil {
		return err
	}
	if err := s.checkLimits(); err != nil {
		return err
	}
	if err := s.checkModels(); err != nil {
		return err
	}
	rules, err := redact.CheckRules(s.RedactRules)
	if err != nil {
		return err
	}
	s.RedactRules = rules
	if s.RedactActions, err = redactActions(s.RedactActions); err != nil {
		return err
	}
	if s.RedactAllow, err = redactAllow(s.RedactAllow); err != nil {
		return err
	}
	s.tidyLists()
	// Load may have returned defaults or only part of an unreadable file.
	// Do not replace it, including its permissions, with those values.
	consent := false
	var storedReads *SessionReads
	if b, err := steady.ReadFile(Path()); err == nil {
		b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
		if len(bytes.TrimSpace(b)) != 0 {
			var stored Settings
			if err := json.Unmarshal(b, &stored); err != nil {
				// a file a crash left all zero (#1505) is saved over once it
				// is kept aside, when Load had its last good generation
				bak, ferr := lastgood.Fallback(Path(), b, validSettings)
				if ferr != nil {
					return fmt.Errorf("could not read settings at %s; repair or move that file aside before saving: %w", Path(), err)
				}
				stored = Settings{}
				_ = json.Unmarshal(bytes.TrimPrefix(bak, []byte("\xef\xbb\xbf")), &stored)
			}
			consent = stored.GatewayConversations
			storedReads = stored.SessionReads
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("could not read settings at %s: %w", Path(), err)
	}
	if !recording {
		s.GatewayConversations = consent
	}
	if !reads {
		s.SessionReads = storedReads
	}
	// the file there now is kept first, before anything below can make
	// one: as the last good generation, or aside when it doesn't read
	// one edited by hand that doesn't parse is the user's, left as it is:
	// Load gave its last good generation, and saving that over it lost the
	// edit (sarosaka1023 on X)
	if err := lastgood.KeepEdited(Path(), validSettings, 0o600); err != nil {
		if e := (*lastgood.EditedError)(nil); errors.As(err, &e) {
			return fmt.Errorf("could not read settings at %s (%s); magpie left it unchanged and runs on its last good copy: repair or move that file aside before saving", Path(), e.Why)
		}
		return err
	}
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	// Restrict existing settings without changing the owner's permissions.
	if fi, err := os.Stat(Path()); err == nil && fi.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(Path(), fi.Mode().Perm()&0o700); err != nil {
			return err
		}
	}
	// Open without truncating: read-only settings must still reject saves,
	// and a new file must have the private mode WriteAtomic will preserve.
	f, err := os.OpenFile(Path(), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := edit.WriteAtomic(Path(), append(b, '\n')); err != nil {
		return err
	}
	// a request holding the catalog holds the settings too: it sees these
	if catalog.Forget != nil {
		catalog.Forget()
	}
	return nil
}

// checkPicks refuses a setting picked from outside its list or range: the
// look, the menu bar, currencies, warm-ups and check-ins, how often
// things are read and updated, and how long images, videos and recordings
// may take.
func (s *Settings) checkPicks() error {
	if !slices.Contains(Themes, s.Theme) {
		return fmt.Errorf("theme must be one of %v, not %q", Themes, s.Theme)
	}
	if s.Accent != "" && !validAccent.MatchString(s.Accent) {
		return fmt.Errorf("accent must be a colour as #rrggbb, not %q", s.Accent)
	}
	if w := s.WallpaperShow; w != 0 && (w < WallpaperShowMin || w > WallpaperShowMax) {
		return fmt.Errorf("how much the background image shows is %d%% to %d%%, not %d%%", WallpaperShowMin, WallpaperShowMax, w)
	}
	if !slices.Contains(Langs, s.Lang) {
		return fmt.Errorf("language must be one of %v, not %q", Langs, s.Lang)
	}
	for _, w := range s.ClaudeWaysOut {
		if !WayOut(w) {
			return fmt.Errorf("a way out for Claude must be a region code (US), an IP or a CIDR range, not %q", w)
		}
	}
	if !slices.Contains(Trays, s.Tray) {
		return fmt.Errorf("tray must be one of %v, not %q", Trays, s.Tray)
	}
	if s.SessionTerminal != "" && s.SessionTerminal != "system" && !validTerminalBundleID.MatchString(s.SessionTerminal) {
		return fmt.Errorf("session terminal must be an app bundle id or system, not %q", s.SessionTerminal)
	}
	if !slices.Contains(Currencies, s.Currency) {
		return fmt.Errorf("currency must be one of %v, not %q", Currencies, s.Currency)
	}
	if s.TotalCurrency != "" && !slices.Contains(TotalCurrencies, s.TotalCurrency) {
		return fmt.Errorf("total currency must be usd or cny, not %q", s.TotalCurrency)
	}
	if s.TrayCurrency != "" && !slices.Contains(TotalCurrencies, s.TrayCurrency) {
		return fmt.Errorf("menu bar currency must be usd or cny, not %q", s.TrayCurrency)
	}
	if !slices.Contains(Warmups, s.CodexWarmup) {
		return fmt.Errorf("codex warm-up must be off, week or all, not %q", s.CodexWarmup)
	}
	if !slices.Contains(Warmups, s.ClaudeWarmup) {
		return fmt.Errorf("claude warm-up must be off, week or all, not %q", s.ClaudeWarmup)
	}
	for _, at := range slices.Concat(s.CodexWarmAts, s.ClaudeWarmAts) {
		if _, _, ok := Clock(at); !ok {
			return fmt.Errorf("a warm-up's time of day must look like 06:00, not %q", at)
		}
	}
	for user, at := range s.CodexWarmAtOf {
		if _, _, ok := Clock(at); at != "off" && !ok {
			return fmt.Errorf("%s's warm-up time of day must look like 06:00 or be off, not %q", user, at)
		}
	}
	if _, _, ok := Clock(s.CheckinAt); s.CheckinAt != "" && !ok {
		return fmt.Errorf("the check-in's time of day must look like 09:00, not %q", s.CheckinAt)
	}
	for k, at := range s.CheckinAtOf {
		if _, _, ok := Clock(at); !ok {
			return fmt.Errorf("%s's check-in time of day must look like 09:00, not %q", k, at)
		}
	}
	if !slices.Contains(TrayEvery, s.TrayUsageEvery) {
		return fmt.Errorf("the menu bar's usage is refreshed every %v minutes, not %d", TrayEvery, s.TrayUsageEvery)
	}
	if !slices.Contains(UpdateEveries, s.UpdateEvery) {
		return fmt.Errorf("magpie checks for updates every %v minutes, not %d", UpdateEveries, s.UpdateEvery)
	}
	if !slices.Contains(UpdateChannels, s.UpdateChannel) {
		return fmt.Errorf("the update channel is %q, %q or empty (every version), not %q", UpdateStable, UpdateDaily, s.UpdateChannel)
	}
	if m := s.UpdateMirror; m != "" {
		if u, err := url.Parse(m); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("an update mirror is an http(s) address put before the github.com URL, like https://mirror.example/, not %q", m)
		}
	}
	if s.ImageTimeout < 0 || s.ImageTimeout > ImageTimeoutMost {
		return fmt.Errorf("image generation is given from 1 to %d minutes, or 0 for %d, not %d", ImageTimeoutMost, ImageTimeoutDefault, s.ImageTimeout)
	}
	if s.VideoTimeout < 0 || s.VideoTimeout > VideoTimeoutMost {
		return fmt.Errorf("a video's vendor is given from 1 to %d minutes a call, or 0 for %d, not %d", VideoTimeoutMost, VideoTimeoutDefault, s.VideoTimeout)
	}
	if !slices.Contains(ImageResolutions, s.ImageResolution) {
		return fmt.Errorf("an image is drawn at 1K, 2K, 4K or the model's own resolution (empty), not %q", s.ImageResolution)
	}
	if s.GatewayKeepDays < -1 || s.GatewayKeepDays > GatewayKeepDaysMost {
		return fmt.Errorf("recorded gateway conversations are kept from 1 to %d days, 0 for %d or -1 for ever, not %d", GatewayKeepDaysMost, GatewayKeepDaysDefault, s.GatewayKeepDays)
	}
	if s.GatewayKeepMB < -1 || s.GatewayKeepMB > GatewayKeepMBMost {
		return fmt.Errorf("recorded gateway conversations take from 1 to %d MiB, 0 for %d or -1 for no limit, not %d", GatewayKeepMBMost, GatewayKeepMBDefault, s.GatewayKeepMB)
	}
	if s.ClassifyTimeout < 0 || s.ClassifyTimeout > ClassifyTimeoutMost {
		return fmt.Errorf("a routing group's classifier is given from 1 to %d seconds, or 0 for %d, not %d", ClassifyTimeoutMost, ClassifyTimeoutDefault, s.ClassifyTimeout)
	}
	if s.GroupFirstToken < 0 {
		return fmt.Errorf("a routing group's member is given a number of seconds to its first token, or 0 to wait, not %d", s.GroupFirstToken)
	}
	return nil
}

// checkLimits refuses a routing group's, a search's or an alert's limit
// out of its range, and a day start or time zone that can't be.
func (s *Settings) checkLimits() error {
	// provider.PatienceOff and provider.PatienceLongest, which settings
	// can't import
	if s.GroupPatience < -1 || s.GroupPatience > 240 {
		return fmt.Errorf("a routing group whose every member is busy waits from 1 to 240 seconds, 0 for 60 or -1 for not at all, not %d", s.GroupPatience)
	}
	if s.SearchCount < 0 || s.SearchCount > SearchCountMost {
		return fmt.Errorf("a search is answered with from 1 to %d results, or 0 for %d, not %d", SearchCountMost, SearchCountDefault, s.SearchCount)
	}
	if s.BusyLoad < 0 || s.BusyLoad >= BusyLoadMost {
		return fmt.Errorf("busy models go last over a load from 1 to %d%%, or 0 for off, not %d", BusyLoadMost-1, s.BusyLoad)
	}
	if s.DayStart < 0 || s.DayStart > 6 {
		return fmt.Errorf("a day starts at an hour from 0 to 6, not %d", s.DayStart)
	}
	if s.TimeZone != "" && !ValidTimeZone(s.TimeZone) {
		return fmt.Errorf("a time zone is an IANA name such as Asia/Shanghai, or empty to follow the system, not %q", s.TimeZone)
	}
	if s.UsageAlert < 0 || s.UsageAlert > 100 {
		return fmt.Errorf("a usage alert is at a percentage from 1 to 100, or 0 for off, not %d", s.UsageAlert)
	}
	if s.ResetReminder < 0 || s.ResetReminder > 168 {
		return fmt.Errorf("a reset reminder is from 1 to 168 hours before, or 0 for off, not %d", s.ResetReminder)
	}
	if s.TurnDoneAlert < 0 || s.TurnDoneAlert > 86400 {
		return fmt.Errorf("a turn is said done after 1 to 86400 seconds, or 0 for off, not %d", s.TurnDoneAlert)
	}
	if err := CheckBark(s.BarkServer, s.BarkKey, s.BarkDaily); err != nil {
		return err
	}
	if err := CheckTelegram(s.TelegramToken, s.TelegramChat); err != nil {
		return err
	}
	if err := CheckTelegramAPI(s.TelegramAPI); err != nil {
		return err
	}
	if err := CheckDiscord(s.DiscordWebhook); err != nil {
		return err
	}
	if err := CheckUpdateHook(s.UpdateHook, s.UpdateHookToken); err != nil {
		return err
	}
	if err := CheckPushover(s.PushoverToken, s.PushoverUser); err != nil {
		return err
	}
	if err := CheckDingTalk(s.DingTalkWebhook, s.DingTalkSecret); err != nil {
		return err
	}
	if err := CheckServerChan(s.ServerChanKey); err != nil {
		return err
	}
	if math.IsNaN(s.BalanceAlert) || math.IsInf(s.BalanceAlert, 0) || s.BalanceAlert < 0 {
		return fmt.Errorf("a balance alert is at an amount of 0 or more (0 for off), not %v", s.BalanceAlert)
	}
	if s.ReplyModel != "" && !slices.Contains(ReplyModels, s.ReplyModel) {
		return fmt.Errorf("a reply's model names %q (the model asked for), %q or %q, not %q", ReplyAsked, ReplyMember, ReplyVendor, s.ReplyModel)
	}
	if !slices.Contains(QuotaEveries, s.QuotaEvery) {
		return fmt.Errorf("allowances are read in the background every %v minutes (0 for off), not %d", QuotaEveries, s.QuotaEvery)
	}
	if s.QuotaReads != "" && s.QuotaReads != "asked" {
		return fmt.Errorf(`allowances are read "" (whenever magpie needs them) or "asked" (only when asked), not %q`, s.QuotaReads)
	}
	if err := CheckPort(s.Port); err != nil {
		return err
	}
	if !slices.Contains(TextSizes, s.TextSize) {
		return fmt.Errorf("text size must be one of %v percent, not %d", TextSizes, s.TextSize)
	}
	return nil
}

// checkModels trims and checks the proxies, where updates come from, and
// the model named for each task: a model is named by its provider/model
// id.
func (s *Settings) checkModels() error {
	s.OTel.Endpoint = strings.TrimRight(strings.TrimSpace(s.OTel.Endpoint), "/")
	if err := s.OTel.Check(); err != nil {
		return err
	}
	if err := checkProxies(s.Proxies); err != nil {
		return err
	}
	s.ProxyNames = rememberProxyNames(s.ProxyNames, s.Proxies)
	s.Proxy = strings.TrimSpace(s.Proxy)
	if err := CheckProxyIn(s.Proxy, s.Proxies); err != nil {
		return err
	}
	if s.Proxy != "" && s.Proxy != "direct" && !IsProxyRef(s.Proxy) {
		s.ProxyCustom = s.Proxy
	}
	s.PluginProxy = strings.TrimSpace(s.PluginProxy)
	if err := CheckProxyIn(s.PluginProxy, s.Proxies); err != nil {
		return fmt.Errorf("plugin downloads: %w", err)
	}
	if s.PluginProxy != "" && s.PluginProxy != "direct" && !IsProxyRef(s.PluginProxy) {
		s.PluginProxyCustom = s.PluginProxy
	}
	s.UpdateProxy = strings.TrimSpace(s.UpdateProxy)
	if err := CheckProxyIn(s.UpdateProxy, s.Proxies); err != nil {
		return fmt.Errorf("updates: %w", err)
	}
	if s.UpdateProxy != "" && s.UpdateProxy != "direct" && !IsProxyRef(s.UpdateProxy) {
		s.UpdateProxyCustom = s.UpdateProxy
	}
	switch s.UpdateSource {
	case "", UpdateSourceSite, UpdateSourceGitHub:
	default:
		return fmt.Errorf("the update source must be site or github, not %q", s.UpdateSource)
	}
	s.Vision = strings.TrimSpace(s.Vision)
	if s.Vision != "" && s.Vision != "off" && !strings.Contains(s.Vision, "/") {
		return fmt.Errorf("the vision model must be a model's id such as openai/gpt-5-mini, or off, not %q", s.Vision)
	}
	s.Translate = strings.TrimSpace(s.Translate)
	if s.Translate != "" && s.Translate != "off" && !strings.Contains(s.Translate, "/") {
		return fmt.Errorf("the translation model must be a model's id such as openai/gpt-5-mini, or off, not %q", s.Translate)
	}
	s.GroupDraft = strings.TrimSpace(s.GroupDraft)
	if s.GroupDraft != "" && !strings.Contains(s.GroupDraft, "/") {
		return fmt.Errorf("the model routing groups are drafted with must be a model's id such as openai/gpt-5-mini, not %q", s.GroupDraft)
	}
	s.CodexTitles = strings.TrimSpace(s.CodexTitles)
	if s.CodexTitles != "" && s.CodexTitles != "off" && !strings.Contains(s.CodexTitles, "/") {
		return fmt.Errorf("the model for Codex's titles must be a model's id such as openai/gpt-5-mini, or off, not %q", s.CodexTitles)
	}
	s.CodexDescriptions = strings.TrimSpace(s.CodexDescriptions)
	if s.CodexDescriptions != "" && s.CodexDescriptions != "off" && !strings.Contains(s.CodexDescriptions, "/") {
		return fmt.Errorf("the model for Codex's descriptions must be a model's id such as openai/gpt-5-mini, or off, not %q", s.CodexDescriptions)
	}
	s.CodexPredictions = strings.TrimSpace(s.CodexPredictions)
	if s.CodexPredictions != "" && s.CodexPredictions != "off" && !strings.Contains(s.CodexPredictions, "/") {
		return fmt.Errorf("the model for Codex's composer predictions must be a model's id such as openai/gpt-5-mini, or off, not %q", s.CodexPredictions)
	}
	s.CodexAutoReview = strings.TrimSpace(s.CodexAutoReview)
	if s.CodexAutoReview != "" && s.CodexAutoReview != CodexAutoReviewSession && !strings.Contains(s.CodexAutoReview, "/") {
		return fmt.Errorf("the model for Codex's auto-review must be a model's id such as openai/gpt-5-mini, not %q", s.CodexAutoReview)
	}
	s.CodexSubagentModel = strings.TrimSpace(s.CodexSubagentModel)
	if s.CodexSubagentModel != "" && s.CodexSubagentModel != CodexSubagentLead && !strings.Contains(s.CodexSubagentModel, "/") {
		return fmt.Errorf("the model for Codex's subagents must be a model's id such as codex/gpt-5.5, not %q", s.CodexSubagentModel)
	}
	s.CodexServiceTier = strings.TrimSpace(s.CodexServiceTier)
	if !slices.Contains(CodexServiceTiers, s.CodexServiceTier) {
		return fmt.Errorf("Codex's service tier must be one of %q, not %q", CodexServiceTiers[1:], s.CodexServiceTier)
	}
	s.CodexClient = strings.TrimSpace(s.CodexClient)
	if !slices.Contains(CodexClients, s.CodexClient) {
		return fmt.Errorf("the Codex client must be one of %q, not %q", CodexClients[1:], s.CodexClient)
	}
	s.CodexOpen = strings.TrimSpace(s.CodexOpen)
	if !slices.Contains(CodexOpens, s.CodexOpen) {
		return fmt.Errorf("Open Codex with must be one of %q, not %q", CodexOpens[1:], s.CodexOpen)
	}
	s.RedactRouteTo = strings.TrimSpace(s.RedactRouteTo)
	if s.RedactRouteTo != "" && !strings.Contains(s.RedactRouteTo, "/") {
		return fmt.Errorf("the model for requests masking would change must be a model's id such as ollama/qwen3, not %q", s.RedactRouteTo)
	}
	s.DesktopSubagentModel = strings.TrimSpace(s.DesktopSubagentModel)
	if s.DesktopSubagentModel != "" && !strings.Contains(s.DesktopSubagentModel, "/") {
		return fmt.Errorf("the model for Claude Desktop's subagents must be a model's id such as deepseek/deepseek-v4, not %q", s.DesktopSubagentModel)
	}
	s.AgySubagentModel = strings.TrimSpace(s.AgySubagentModel)
	if s.AgySubagentModel != "" && !strings.Contains(s.AgySubagentModel, "/") {
		return fmt.Errorf("the model for Antigravity CLI's subagents must be a model's id such as deepseek/deepseek-v4, not %q", s.AgySubagentModel)
	}
	s.DshCompactModel = strings.TrimSpace(s.DshCompactModel)
	if s.DshCompactModel != "" && !strings.Contains(s.DshCompactModel, "/") {
		return fmt.Errorf("the model for DeepSeek Harness's compaction must be a model's id such as deepseek/deepseek-v4, not %q", s.DshCompactModel)
	}
	s.CodexCompactModel = strings.TrimSpace(s.CodexCompactModel)
	if s.CodexCompactModel != "" && !strings.Contains(s.CodexCompactModel, "/") {
		return fmt.Errorf("the model for Codex's compaction must be a model's id such as deepseek/deepseek-v4, not %q", s.CodexCompactModel)
	}
	s.CodexSuggestions = strings.TrimSpace(s.CodexSuggestions)
	if s.CodexSuggestions != "" && !strings.Contains(s.CodexSuggestions, "/") {
		return fmt.Errorf("the model for Codex's prompt suggestions must be a model's id such as deepseek/deepseek-v4, not %q", s.CodexSuggestions)
	}
	s.DesktopSubagentEffort = strings.ToLower(strings.TrimSpace(s.DesktopSubagentEffort))
	if e := s.DesktopSubagentEffort; e != "" && (!slices.Contains(catalog.EffortRank, e) || e == "ultra") {
		return fmt.Errorf("%q is not a reasoning effort for Claude Desktop's subagents", e)
	}
	s.Searcher = strings.TrimSpace(s.Searcher)
	var then []string
	for _, v := range s.SearcherThen {
		if v = strings.TrimSpace(v); v != "" && v != "off" && v != s.Searcher && !slices.Contains(then, v) {
			then = append(then, v)
		}
	}
	s.SearcherThen = then
	// trimmed, each once (what can be named is checked where it is set,
	// settingsapi.Merge: a refusal here would hold every other save back)
	var fallback []string
	for _, v := range s.Fallback {
		if v = strings.TrimSpace(v); v != "" && !slices.Contains(fallback, v) {
			fallback = append(fallback, v)
		}
	}
	s.Fallback = fallback
	for _, e := range []*string{&s.VisionEffort, &s.VideoVisionEffort, &s.SearcherEffort} {
		if *e = strings.ToLower(strings.TrimSpace(*e)); *e != "" && !slices.Contains(catalog.EffortRank, *e) {
			return fmt.Errorf("a model's reasoning must be one of %s, or empty for the default, not %q", strings.Join(catalog.EffortRank, ", "), *e)
		}
	}
	if s.SearchFirst = strings.TrimSpace(s.SearchFirst); s.SearchFirst == SearchFirstModel {
		s.SearchFirst = ""
	}
	if s.SearchFirst != "" && s.SearchFirst != SearchFirstAPI {
		return fmt.Errorf("web search must go first to %q or %q, not %q", SearchFirstModel, SearchFirstAPI, s.SearchFirst)
	}
	s.ImageGen = strings.TrimSpace(s.ImageGen)
	if s.ImageGen != "" && s.ImageGen != "off" && !strings.Contains(s.ImageGen, "/") {
		return fmt.Errorf("the image generation model must be a model's id such as openai/gpt-image-2, or off, not %q", s.ImageGen)
	}
	for _, f := range []struct {
		v    *string
		what string
	}{{&s.SpeechToText, "speech-to-text model must be a model's id such as openai/whisper-1"}, {&s.TextToSpeech, "text-to-speech model must be a model's id such as openai/gpt-4o-mini-tts"}} {
		if *f.v = strings.TrimSpace(*f.v); *f.v != "" && *f.v != "off" && !strings.Contains(*f.v, "/") {
			return fmt.Errorf("the %s, or off, not %q", f.what, *f.v)
		}
	}
	s.VideoGen = strings.TrimSpace(s.VideoGen)
	if s.VideoGen != "" && s.VideoGen != "off" && !strings.Contains(s.VideoGen, "/") {
		return fmt.Errorf("the video generation model must be a model's id such as grok/grok-imagine-video, or off, not %q", s.VideoGen)
	}
	s.VideoVision = strings.TrimSpace(s.VideoVision)
	if s.VideoVision != "" && s.VideoVision != "off" && !strings.Contains(s.VideoVision, "/") {
		return fmt.Errorf("the video recognition model must be a model's id such as gemini/gemini-3-flash, or off, not %q", s.VideoVision)
	}
	if s.SpeechLanguage = strings.ToLower(strings.TrimSpace(s.SpeechLanguage)); s.SpeechLanguage != "" && !languageCode(s.SpeechLanguage) {
		return fmt.Errorf("the speech language must be an ISO-639-1 code such as zh or en, not %q", s.SpeechLanguage)
	}
	if s.SpeechVoice = strings.TrimSpace(s.SpeechVoice); len(s.SpeechVoice) > 64 {
		return fmt.Errorf("a voice's name is at most 64 characters, not %d", len(s.SpeechVoice))
	}
	if s.SpeechFormat = strings.ToLower(strings.TrimSpace(s.SpeechFormat)); s.SpeechFormat != "" && !slices.Contains(SpeechFormats, s.SpeechFormat) {
		return fmt.Errorf("the speech format must be one of %s, not %q", strings.Join(SpeechFormats, ", "), s.SpeechFormat)
	}
	return nil
}

// tidyLists puts each list of ids in its one form: the agents' and the
// usage cards' order and what is hidden, the tray's, and the Codex
// accounts' resets and credits.
func (s *Settings) tidyLists() {
	s.AgentOrder, s.AgentsHidden, s.AgentsShown = ids(s.AgentOrder), ids(s.AgentsHidden), ids(s.AgentsShown)
	s.AgentsHere = ids(s.AgentsHere)
	s.UsageOrder = ids(s.UsageOrder)
	s.PluginPageOrder = ids(s.PluginPageOrder)
	s.PanelUsageHidden = ids(s.PanelUsageHidden)
	s.UsageAgentsHidden = ids(s.UsageAgentsHidden)
	s.UsageCardsHidden = ids(s.UsageCardsHidden)
	s.UsageWindowsHidden = ids(s.UsageWindowsHidden)
	s.ClientAgents = clientAgents(s.ClientAgents)
	s.UsageBound = usageBound(s.UsageBound)
	s.UsageCleared = usageCleared(s.UsageCleared)
	s.TrayUsages = ids(s.TrayUsages)
	s.TrayWindows = trayWindows(s.TrayWindows)
	s.CardHide = cardHide(s.CardHide)
	s.BuiltinOn = builtinOn(s.BuiltinOn)
	for i, u := range s.CodexAutoReset {
		s.CodexAutoReset[i] = strings.ToLower(u)
	}
	s.CodexAutoReset = ids(s.CodexAutoReset)
	only := map[string]string{}
	for u, c := range s.CodexAutoResetOnly {
		if u = strings.ToLower(u); (c == "week" || c == "expiring") && slices.Contains(s.CodexAutoReset, u) {
			only[u] = c
		}
	}
	s.CodexAutoResetOnly = nil
	if len(only) > 0 {
		s.CodexAutoResetOnly = only
	}
	for i, u := range s.CodexNoCredits {
		s.CodexNoCredits[i] = strings.ToLower(u)
	}
	s.CodexNoCredits = ids(s.CodexNoCredits)
	for i, u := range s.CodexCreditsLast {
		s.CodexCreditsLast[i] = strings.ToLower(u)
	}
	s.CodexCreditsLast = ids(s.CodexCreditsLast)
	for i, u := range s.CodexCreditsFirst {
		s.CodexCreditsFirst[i] = strings.ToLower(u)
	}
	s.CodexCreditsFirst = ids(s.CodexCreditsFirst)
	s.TrayUsage = ""
	if len(s.TrayUsages) > 0 {
		s.TrayUsage = s.TrayUsages[0]
	}
}
