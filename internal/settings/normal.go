package settings

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"
)

func (s Settings) normal() Settings {
	s.Name = CleanName(s.Name)
	s.ClaudeWaysOut = cleanWaysOut(s.ClaudeWaysOut)
	if s.Theme == "" {
		s.Theme = "system"
	}
	if s.Lang == "" {
		s.Lang = "system"
	}
	if s.Tray == "" {
		s.Tray = "panel"
	}
	if s.Currency == "" {
		s.Currency = "usd"
	}
	if s.CodexWarmup == "off" {
		s.CodexWarmup = ""
	}
	if s.ClaudeWarmup == "off" {
		s.ClaudeWarmup = ""
	}
	if s.TrayUsageEvery == 0 {
		s.TrayUsageEvery = 3
	}
	if s.UpdateEvery == 0 {
		s.UpdateEvery = 360
	}
	if s.TextSize == 0 {
		s.TextSize = DefaultTextSize()
	}
	// one card, as a magpie before TrayUsages kept it; an empty list
	// sent on purpose (all of them turned off) stays empty
	if s.TrayUsages == nil && s.TrayUsage != "" {
		s.TrayUsages = []string{s.TrayUsage}
	}
	// the times of day: the one a magpie before the lists kept, when the
	// list isn't there (an empty one sent on purpose stays empty), each as
	// 06:00 whichever way it came (6:00, 06:00:00), earliest first, once;
	// and the first kept as the one for that older magpie
	for _, w := range []struct {
		at  *string
		ats *[]string
	}{{&s.CodexWarmAt, &s.CodexWarmAts}, {&s.ClaudeWarmAt, &s.ClaudeWarmAts}} {
		if *w.ats == nil && strings.TrimSpace(*w.at) != "" {
			*w.ats = []string{*w.at}
		}
		*w.ats = clocks(*w.ats)
		*w.at = ""
		if len(*w.ats) > 0 {
			*w.at = (*w.ats)[0]
		}
	}
	// the check-in's time of day, as 09:00 whichever way it came
	s.CheckinAt = strings.TrimSpace(s.CheckinAt)
	if h, m, ok := Clock(s.CheckinAt); ok {
		s.CheckinAt = fmt.Sprintf("%02d:%02d", h, m)
	}
	// a check-in's own, by its key; one with none isn't kept
	if s.CheckinAtOf != nil {
		of := map[string]string{}
		for k, at := range s.CheckinAtOf {
			k, at = strings.TrimSpace(k), strings.TrimSpace(at)
			if h, m, ok := Clock(at); ok {
				at = fmt.Sprintf("%02d:%02d", h, m)
			}
			if k != "" && at != "" {
				of[k] = at
			}
		}
		s.CheckinAtOf = of
		if len(of) == 0 {
			s.CheckinAtOf = nil
		}
	}
	s.BarkServer, s.BarkKey, s.BarkDaily = normalBark(s.BarkServer, s.BarkKey, s.BarkDaily)
	s.TelegramToken, s.TelegramChat = strings.TrimSpace(s.TelegramToken), strings.TrimSpace(s.TelegramChat)
	s.TelegramAPI = NormalTelegramAPI(s.TelegramAPI)
	s.DiscordWebhook = strings.TrimSpace(s.DiscordWebhook)
	s.UpdateHook, s.UpdateHookToken = strings.TrimSpace(s.UpdateHook), strings.TrimSpace(s.UpdateHookToken)
	s.PushoverToken, s.PushoverUser = strings.TrimSpace(s.PushoverToken), strings.TrimSpace(s.PushoverUser)
	s.DingTalkWebhook, s.DingTalkSecret = strings.TrimSpace(s.DingTalkWebhook), strings.TrimSpace(s.DingTalkSecret)
	s.ServerChanKey = strings.TrimSpace(s.ServerChanKey)
	// a reply's model name: memberModel, as a magpie before replyModel
	// kept it, when replyModel isn't set, and kept beside it for that
	// magpie
	switch s.ReplyModel {
	case "":
		if s.MemberModel {
			s.ReplyModel = ReplyMember
		}
	case ReplyAsked:
		s.ReplyModel = ""
	}
	s.MemberModel = s.ReplyModel == ReplyMember
	// an account's own, by its name in lower case; one with none follows
	// CodexWarmAt and isn't kept
	if s.CodexWarmAtOf != nil {
		of := map[string]string{}
		for user, at := range s.CodexWarmAtOf {
			user, at = strings.ToLower(strings.TrimSpace(user)), strings.ToLower(strings.TrimSpace(at))
			if h, m, ok := Clock(at); ok {
				at = fmt.Sprintf("%02d:%02d", h, m)
			}
			if user != "" && at != "" {
				of[user] = at
			}
		}
		s.CodexWarmAtOf = of
		if len(of) == 0 {
			s.CodexWarmAtOf = nil
		}
	}
	// the zones the times were typed in, of the times still set
	s.ClockZones = normalClockZones(s)
	return s
}

// Clock reads a time of day, "06:00" (seconds, as a time field may send
// them, are dropped), as its hour and minute.
func twoDigits(s string) (int, bool) {
	a, b := s[0]-'0', s[1]-'0'
	if a > 9 || b > 9 {
		return 0, false
	}
	return int(a)*10 + int(b), true
}

func Clock(at string) (hour, min int, ok bool) {
	if len(at) < 4 {
		return 0, 0, false
	}
	var h, i int
	if at[1] == ':' {
		d := at[0] - '0'
		if d > 9 {
			return 0, 0, false
		}
		h, i = int(d), 2
	} else if at[2] == ':' {
		var hok bool
		h, hok = twoDigits(at[0:2])
		if !hok || h >= 24 {
			return 0, 0, false
		}
		i = 3
	} else {
		return 0, 0, false
	}
	rest := at[i:]
	switch len(rest) {
	case 2:
		m, mok := twoDigits(rest)
		if mok && m < 60 {
			return h, m, true
		}
		return 0, 0, false
	case 5:
		if rest[2] != ':' {
			return 0, 0, false
		}
		m, mok := twoDigits(rest[0:2])
		s, sok := twoDigits(rest[3:5])
		if mok && sok && m < 60 && s < 60 {
			return h, m, true
		}
		return 0, 0, false
	default:
		// Match time.Parse("15:04:05", ...) for fractional seconds without
		// allocating time.ParseError on empty or short strings.
		if len(rest) > 5 && rest[2] == ':' && (rest[5] == '.' || rest[5] == ',') {
			if t, err := time.Parse("15:04:05", at); err == nil {
				return t.Hour(), t.Minute(), true
			}
		}
		return 0, 0, false
	}
}

// clocks is ats as 06:00 (one Clock can't read kept as it came, for Save
// to name), earliest first, with no empties or repeats; nil when none,
// and an empty list stays one.
func clocks(ats []string) []string {
	if ats == nil {
		return nil
	}
	out := []string{}
	for _, at := range ats {
		at = strings.TrimSpace(at)
		if h, m, ok := Clock(at); ok {
			at = fmt.Sprintf("%02d:%02d", h, m)
		}
		if at != "" && !slices.Contains(out, at) {
			out = append(out, at)
		}
	}
	slices.Sort(out)
	return out
}

// ids trims, drops empties and repeats, and keeps the first of each.
func ids(in []string) []string {
	var out []string
	for _, x := range in {
		if x = strings.TrimSpace(x); x != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// BuiltinTools are the rows of the MCP page's built-in tools, each by the
// tool that heads it, in the page's order: web_search (web_fetch with it),
// speech_to_text, text_to_speech, analyze_image, generate_image,
// generate_video (generation_result with either) and analyze_video.
var BuiltinTools = []string{"web_search", "speech_to_text", "text_to_speech", "analyze_image", "generate_image", "generate_video", "analyze_video"}

// BuiltinToolOn is whether the MCP router lists the built-in tool that
// heads a row of BuiltinTools (BuiltinOn).
func (s Settings) BuiltinToolOn(tool string) bool { return slices.Contains(s.BuiltinOn, tool) }

// builtinOn is BuiltinOn as kept: the tools it knows, once each, in the
// page's order; nil when none is on.
func builtinOn(in []string) []string {
	var out []string
	for _, t := range BuiltinTools {
		if slices.Contains(in, t) {
			out = append(out, t)
		}
	}
	return out
}

// CardParts are what CardHide can leave off an allowance card, in the order
// the card shows them.
var CardParts = []string{"pace", "whole", "cost", "resets"}

// cardHide is CardHide as kept: the parts it knows, once each, in the
// card's order; nil when none, as every part is shown.
func cardHide(in []string) []string {
	var out []string
	for _, p := range CardParts {
		if slices.Contains(in, p) {
			out = append(out, p)
		}
	}
	return out
}

// trayWindows is TrayWindows as kept: each provider's kinds trimmed, once
// each, and a provider with none left out, as it shows every window.
func trayWindows(m map[string][]string) map[string][]string {
	out := map[string][]string{}
	for p, kinds := range m {
		if p, kinds = strings.TrimSpace(p), ids(kinds); p != "" && len(kinds) > 0 {
			out[p] = kinds
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// WayOut says whether w is a way out ClaudeWaysOut can hold: a region's
// two-letter code, an IP, or a CIDR range.
func WayOut(w string) bool {
	if len(w) == 2 && w[0] >= 'A' && w[0] <= 'Z' && w[1] >= 'A' && w[1] <= 'Z' {
		return true
	}
	if _, err := netip.ParseAddr(w); err == nil {
		return true
	}
	_, err := netip.ParsePrefix(w)
	return err == nil
}

// cleanWaysOut trims each way out, writes a region's code in capitals,
// and drops blanks and repeats; nil when none is left.
func cleanWaysOut(ws []string) []string {
	var out []string
	for _, w := range ws {
		if w = strings.TrimSpace(w); len(w) == 2 {
			w = strings.ToUpper(w)
		}
		if w != "" && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}
