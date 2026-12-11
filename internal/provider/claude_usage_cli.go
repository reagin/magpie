package provider

// A Claude account's allowance, as Claude Code's own /usage tells it:
// magpie runs `claude -p /usage` (a command Claude Code answers itself,
// asking no model) and reads its lines, never asking Anthropic itself.

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	// the zone /usage names its resets in: Windows has no zone database,
	// and without one a reset was read in the machine's own zone
	_ "time/tzdata"

	"github.com/yetone/magpie/internal/provider/claude"
	"github.com/yetone/magpie/internal/provider/cursor"
)

// readClaudeUsage is the allowance of the account in configDir, from
// Claude Code's /usage. Empty reads the account it is signed in to.
func readClaudeUsage(ctx context.Context, configDir string) ([]QuotaWindow, error) {
	text, err := claude.RunUsage(ctx, configDir)
	if err != nil {
		return []QuotaWindow{}, err
	}
	ws, err := parseClaudeUsage(text, time.Now())
	if errors.Is(err, claude.ErrUsageUnavailable) && claudeUsageBased(configDir) {
		// a seat Claude Code itself holds no rate limits for: nothing to
		// wait for
		return []QuotaWindow{claudeNoLimitsWindow()}, nil
	}
	return ws, err
}

// claudeNoLimitsWindow is a plan without 5-hour or weekly limits: told as
// text, set aside, so routing holds nothing against it.
func claudeNoLimitsWindow() QuotaWindow {
	return QuotaWindow{Name: "5-hour and weekly limits", Display: "None on this plan", Text: true, Aside: true}
}

// claudeUsageBased says the account in configDir ("" the user's own) is a
// seat Claude Code holds no rate limits for, by what it saved of the
// account's organization (.claude.json's oauthAccount): a usage-based
// Claude Enterprise seat (seatTier "enterprise_usage_based", Claude
// Code's vmr) or an organization billed by usage (billingType
// "usage_based", its fD). Its /usage then never draws a window. A read
// that fails says no.
func claudeUsageBased(configDir string) bool {
	path := claudeProfilePath()
	if configDir != "" {
		path = filepath.Join(configDir, ".claude.json")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var p struct {
		Account *struct {
			SeatTier    string `json:"seatTier"`
			BillingType string `json:"billingType"`
		} `json:"oauthAccount"`
	}
	if json.Unmarshal(b, &p) != nil || p.Account == nil {
		return false
	}
	return p.Account.SeatTier == "enterprise_usage_based" || p.Account.BillingType == "usage_based"
}

// claudeExtraWindow reads that line, when text has it: the month's spend of
// the cap set aside (Aside), so a cap spent never stops the account the way
// a plan window used up does: only Anthropic decides whether a request
// spends it.
func claudeExtraWindow(lines []string) (QuotaWindow, bool) {
	for _, line := range lines {
		m := claude.ExtraLineRE.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		spent, err1 := strconv.ParseFloat(m[1], 64)
		limit, err2 := strconv.ParseFloat(m[2], 64)
		if err1 != nil || err2 != nil || limit <= 0 {
			continue
		}
		return QuotaWindow{Name: "Usage credits", Used: math.Min(100, spent/limit*100), Aside: true, Extra: true,
			Amount: spent, Limit: limit, Unit: strings.ToUpper(m[3])}, true
	}
	return QuotaWindow{}, false
}

// claudeOveragesWindow is the window an account on overages is read with,
// beside ws: spent (usedPast, roomLeft), so the switch moves Claude Code
// off it as off one whose window is used up, and told as its text. It
// ends when the last of ws's used-up windows renews, as Claude Code's
// overages do; none named, at the next reading.
func claudeOveragesWindow(ws []QuotaWindow) QuotaWindow {
	// the GUI says a Text row used 100 "In use" in the reader's language
	w := QuotaWindow{Name: "Extra usage", Used: 100, Display: "In use", Text: true}
	for _, x := range ws {
		if x.Used >= 100 && x.ResetsAt != nil && (w.ResetsAt == nil || x.ResetsAt.After(*w.ResetsAt)) {
			w.ResetsAt = x.ResetsAt
		}
	}
	return w
}

// parseClaudeUsage reads /usage's windows; now dates a reset that names no
// year.
func parseClaudeUsage(text string, now time.Time) ([]QuotaWindow, error) {
	out := []QuotaWindow{}
	text = strings.TrimSpace(cursor.Ansi.ReplaceAllString(text, ""))
	lines := strings.Split(text, "\n")
	// Account errors take precedence over notices (and partial readings).
	for _, line := range lines {
		// the counts are no HTTP status, wherever the line has them: the
		// interactive panel's words come joined on one line
		// (claudetui.usagePart)
		if claude.Denied(claude.UsageCounts.ReplaceAllString(line, "")) {
			return out, errors.New("Claude Code's /usage told no allowance: " + claude.ClipLine(strings.TrimSpace(line)))
		}
	}
	const week = 7 * 24 * time.Hour
	for _, line := range lines {
		m := claude.UsageLineRE.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		used, err := strconv.ParseFloat(m[3], 64)
		if err != nil {
			continue
		}
		w := QuotaWindow{Name: "5 hours", Used: used, Span: 5 * time.Hour}
		if m[1] != "session" {
			w.Name, w.Span = "7 days", week
			// "Sonnet only" (Claude Code 2.1.316's week of Sonnet) is the
			// Sonnet week: "7 days · Sonnet", counting sonnet, the window
			// its seven_day_sonnet header keeps (claudeKinds). Read whole,
			// it counted models named "sonnet-only", which none is, so
			// routing never saw the Sonnet week used up (StringKe, #4532)
			scope := strings.TrimSpace(m[2])
			if s, ok := strings.CutSuffix(strings.ToLower(scope), " only"); ok && s != "" {
				scope = strings.TrimSpace(scope[:len(s)])
			}
			if scope != "" && !strings.EqualFold(scope, "all models") {
				w.Name, w.Model = "7 days · "+scope, claudeScopeModel(scope)
			}
		}
		if slices.ContainsFunc(out, func(x QuotaWindow) bool { return x.Name == w.Name }) {
			continue
		}
		if t, ok := claude.ResetTime(m[4], now, w.Span); ok {
			w.ResetsAt = &t
		}
		out = append(out, w)
	}
	if slices.ContainsFunc(lines, claude.Overages.MatchString) {
		out = append(out, claudeOveragesWindow(out))
	}
	if len(out) == 0 {
		if slices.ContainsFunc(lines, func(line string) bool { return strings.TrimSpace(line) == claude.NoLimitsLine }) {
			out = append(out, claudeNoLimitsWindow())
			if w, ok := claudeExtraWindow(lines); ok {
				out = append(out, w)
			}
			return out, nil
		}
		if text == claude.NoWindow {
			// the interactive panel loaded with none of the account's
			// windows: none has started (claudeWithUnstarted)
			return out, nil
		}
		if text == "" || slices.ContainsFunc(lines, func(line string) bool {
			return strings.TrimSuffix(strings.TrimSpace(line), ".") == "You are currently using your subscription to power your Claude Code usage"
		}) {
			return out, claude.ErrUsageUnavailable
		}
		// a panel with no figure says nothing of the account's allowance:
		// unknown, its words told whole, not the first line clipped, which
		// left out why (koohoko5924); its counts, told in the error, would
		// read as a 401 or 403 where the error is matched again
		// (claude.UsageDenied)
		var said []string
		for _, line := range lines {
			line = strings.TrimSpace(claude.UsageCounts.ReplaceAllString(line, ""))
			if line != "" {
				said = append(said, line)
			}
		}
		if len(said) == 0 {
			return out, errors.New("Claude Code's /usage showed no usage figures")
		}
		return out, errors.New("Claude Code's /usage showed no usage figures: " + claude.ClipReason(strings.Join(said, " · ")))
	}
	if w, ok := claudeExtraWindow(lines); ok {
		out = append(out, w)
	}
	return out, nil
}
