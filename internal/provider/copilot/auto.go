package copilot

import (
	"context"
	"log"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/provider/catalog"
)

// CopilotAuto is the model id that has Copilot pick the model.
const CopilotAuto = "auto"

// AutoVersion is the API version VS Code's Copilot Chat asks for an
// Auto session with; the Copilot CLI's headers name their own.
const AutoVersion = "2025-10-01"

// AutoV2Version is the one POST /auto takes, as Copilot Chat 0.69
// (@vscode/copilot-api 0.5) sends it.
const AutoV2Version = "2026-08-01"

// AutoReuse is how long an Auto session is used for: /auto's lasts a
// day, which Copilot Chat keeps for one conversation; magpie, one for the
// account, has Copilot pick again within the hour.
const AutoReuse = time.Hour

// AutoModel is Auto as magpie lists it.
var AutoModel = catalog.Model{ID: CopilotAuto, Name: "Auto"}

type AutoSession struct {
	Token     string
	Model     string // the model Copilot picked
	ExpiresAt int64
	// Via: where the pick came from, "/auto", "/models/session" or
	// AutoFallback; Skipped: why /auto's wasn't taken, when it isn't
	Via, Skipped string
}

// AutoFallback is an Auto pick that is the model the account may pick by
// hand, Copilot having no Auto session to give it (copilotAutoFallback).
const AutoFallback = "fallback"

// AutoPick is a model Copilot's Auto picked for a try of a request: where
// the pick came from, why not from /auto when it didn't, and Copilot's
// refusal of it, which the route shows (#256: a Student plan's picks were
// refused, the tries logged as "auto"). API is the path it was sent to
// (/responses, /chat/completions), Session whether Auto's session token
// went with it.
type AutoPick struct {
	Model   string `json:"model"`
	Via     string `json:"via"`
	Skipped string `json:"skipped,omitempty"`
	Refused string `json:"refused,omitempty"`
	API     string `json:"api,omitempty"`
	Session bool   `json:"session,omitempty"`
}

type autoPicks struct {
	mu     sync.Mutex
	list   []AutoPick
	onPick func(model string)
}

type autoPicksKey struct{}

// WithAutoPicks has the Auto picks a request is sent with noted: the func
// returns them. onPick, when set, is told each model the request goes as,
// for the reply to name the one it went as last.
func WithAutoPicks(ctx context.Context, onPick func(model string)) (context.Context, func() []AutoPick) {
	p := &autoPicks{onPick: onPick}
	return context.WithValue(ctx, autoPicksKey{}, p), func() []AutoPick {
		p.mu.Lock()
		defer p.mu.Unlock()
		return slices.Clone(p.list)
	}
}

// NotePick notes req is sent with a: once, while it isn't refused.
func NotePick(ctx context.Context, a AutoSession, req *http.Request) {
	p, ok := ctx.Value(autoPicksKey{}).(*autoPicks)
	if !ok || a.Model == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	pick := AutoPick{Model: a.Model, Via: a.Via, Skipped: a.Skipped, API: req.URL.Path, Session: req.Header.Get("Copilot-Session-Token") != ""}
	if n := len(p.list); n > 0 && p.list[n-1].Model == a.Model && p.list[n-1].Via == a.Via && p.list[n-1].API == pick.API && p.list[n-1].Refused == "" {
		return
	}
	p.list = append(p.list, pick)
	if p.onPick != nil {
		p.onPick(a.Model)
	}
	if a.Skipped != "" {
		log.Printf("copilot auto: %s picked %s (/auto: %s)", a.Via, a.Model, a.Skipped)
	}
}

// PickRefused notes Copilot refused the pick of model, saying said.
func PickRefused(ctx context.Context, model, said string) {
	p, ok := ctx.Value(autoPicksKey{}).(*autoPicks)
	if !ok {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := len(p.list) - 1; i >= 0; i-- {
		if p.list[i].Model == model {
			if p.list[i].Refused == "" {
				p.list[i].Refused = said
				log.Printf("copilot auto: %s (%s) refused: %s", model, p.list[i].Via, said)
			}
			return
		}
	}
}

var (
	AutoMu       sync.Mutex
	AutoSessions = map[string]AutoSession{} // by GitHub token
)

type AutoKey struct{}

type AutoPromptKey struct{}

// WithAutoPrompt carries the prompt of the request Copilot's Auto picks a
// model for: POST /auto picks for a prompt.
func WithAutoPrompt(ctx context.Context, prompt string) context.Context {
	return context.WithValue(ctx, AutoPromptKey{}, prompt)
}

// CopilotRefusal is Copilot saying the account may not call the model it
// was asked for, which Auto, having picked it, picks another for.
func CopilotRefusal(body []byte) bool { return NotServed.Match(body) }

// AutoHeld reports whether a's pick is still the account's Auto
// session's, a then being that session (asked anew after a was let go): one
// Copilot no longer took for its pick (SessionGone) was let go, and
// the request goes with a session asked anew.
func AutoHeld(token string, a *AutoSession) bool {
	if a.Token == "" {
		return true
	}
	AutoMu.Lock()
	defer AutoMu.Unlock()
	cur, ok := AutoSessions[token]
	if ok && cur.Model == a.Model {
		*a = cur
	}
	return ok && cur.Model == a.Model
}

// Seen keeps the endpoints of every chat model Copilot's list
// named, listed by magpie or not: the model Auto picks may be one the
// account can't pick by hand, and is served on its own APIs all the same.
var (
	SeenMu sync.Mutex
	Seen   = map[string][]string{}
	// SeenWS: the models served over the Responses WebSocket
	SeenWS = map[string]bool{}
)
