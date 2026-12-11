package provider

// What magpie spent of a Codex account's rate-limit resets, kept so the
// user can see it afterwards (foobra12 on Discord: "magpie会自动使用codex
// 重置卡吗 我发现刚才好像不小心自动给我使用了一张"). Auto-use spends one
// in the background — its week used up, or one about to run out — and
// before this only the gateway's log said so; a reset gone from the card
// read the same whether magpie spent it, the user did, or it ran out. Each
// use is kept in codex-resets-used.json, by account, and shown on the
// account's card and by `magpie quota auto-reset`.

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/settings"
)

// noteResetUsed keeps that a reset of user's was used, for why, when out
// says one was, and says when keeping it failed: the reset is spent on
// the server either way, so the caller names the loss rather than treat
// the spend as failed (#5556). A file that doesn't parse is copied aside
// first, not written over unread.
func noteResetUsed(user, why string, out codex.ResetOutcome) error {
	if user == "" || out.Code != "reset" {
		return nil
	}
	codex.ResetsUsedMu.Lock()
	defer codex.ResetsUsedMu.Unlock()
	us, err := codex.ReadResetsUsed()
	if err != nil {
		p := codex.ResetsUsedPath()
		if b, rerr := os.ReadFile(p); rerr == nil {
			_ = os.WriteFile(p+".bad-"+time.Now().UTC().Format("20060102T150405.000000000"), b, 0o600)
		}
		us = nil
	}
	now := time.Now().UTC()
	us = slices.DeleteFunc(us, func(u codex.ResetUse) bool { return now.Sub(u.At) > codex.ResetsUsedKeep })
	us = append(us, codex.ResetUse{User: user, At: now, Why: why, Windows: out.Windows})
	if len(us) > codex.ResetsUsedMost {
		us = us[len(us)-codex.ResetsUsedMost:]
	}
	b, _ := json.MarshalIndent(us, "", "  ")
	if err := os.MkdirAll(settings.Dir(), 0o755); err != nil {
		return fmt.Errorf("keeping that a reset was used to %s: %w", codex.ResetsUsedPath(), err)
	}
	if err := writeChanged(codex.ResetsUsedPath(), append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("keeping that a reset was used to %s: %w", codex.ResetsUsedPath(), err)
	}
	return nil
}
