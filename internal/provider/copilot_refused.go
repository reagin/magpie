package provider

// A model Copilot's /models offers an account that the account still can't
// call. A Copilot Student plan (#371, #256) is listed models it is answered
// 400 "The requested model is not supported." (code model_not_supported)
// for, policy "enabled" or not: of the seven its list had enabled, gpt-4.1
// alone was served. Neither its policy nor anything else in the list tells
// them apart, so Copilot's answer does: a model refused so is left out of
// the account's models for a while, an agent's pick of it too, and Auto,
// whose pick it was, picks another and the request is sent again.

import (
	"context"
	"time"

	"github.com/yetone/magpie/internal/provider/copilot"
)

// copilotRefused notes a refusal of model for the account, and says whether
// the request is worth sending again: when Auto picked the model, as Auto
// then picks another.
func copilotRefused(ctx context.Context, app copilotApp, model string, status int, body []byte) bool {
	a, ok := ctx.Value(copilot.AutoKey{}).(copilot.AutoSession)
	if status == 400 && copilot.SessionGone.Match(body) && ok && a.Model == model && a.Token != "" {
		// Auto's session isn't taken for its pick any more: it is let
		// go, and the request sent with one asked anew
		copilot.AutoMu.Lock()
		if cur, held := copilot.AutoSessions[app.Token]; held && cur.Token == a.Token {
			delete(copilot.AutoSessions, app.Token)
		}
		copilot.AutoMu.Unlock()
		return true
	}
	if status != 400 || !copilot.NotServed.Match(body) {
		return false
	}
	// Auto's: the request the gateway resolved for it, or a model test
	// asking for "auto" itself
	auto := ok && a.Model == model || model == copilot.Auto
	if auto && (model == copilot.Auto || copilot.Refuses(app.Token, model)) {
		// sent as the pick asked for in its stead (copilotAutoSign)
		copilot.AutoMu.Lock()
		cur, ok := copilot.AutoSessions[app.Token]
		copilot.AutoMu.Unlock()
		if !ok {
			return false
		}
		model = cur.Model
	}
	if model == "" || model == copilot.Auto {
		return false
	}
	if auto {
		copilot.PickRefused(ctx, model, APIError(body, "400"))
	}
	copilot.RefusedMu.Lock()
	if copilot.RefusedAt[app.Token] == nil {
		copilot.RefusedAt[app.Token] = map[string]time.Time{}
	}
	now := time.Now()
	was := copilot.RefusedAt[app.Token][model]
	copilot.RefusedAt[app.Token][model] = now
	copilot.RefusedMu.Unlock()
	if was.IsZero() || now.Sub(was) >= copilot.RefusedFor {
		// Model availability changed without a file write.
		dropHeld()
	}
	if !auto {
		return false
	}
	// Auto's session, or the model standing in for it, is asked anew
	copilot.AutoMu.Lock()
	if cur, ok := copilot.AutoSessions[app.Token]; ok && cur.Model == model {
		delete(copilot.AutoSessions, app.Token)
	}
	copilot.AutoMu.Unlock()
	return true
}
