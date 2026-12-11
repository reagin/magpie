package provider

// Copilot's Auto: the model Copilot picks for the account, the only one a
// Student plan (Copilot Student / edu) may choose. Copilot's /models doesn't
// list it; its clients add it to their pickers themselves (Copilot CLI
// 1.0.79: {id:"auto", name:"Auto"} first, its AUTO_MODEL_ID) and, when it is
// picked, ask POST {api}/models/session with
// {"auto_mode":{"model_hints":["auto"]}} for a session: a session_token, the
// selected_model the requests then name, the available_models and when it
// expires_at (unix seconds). Every request of the session carries the token
// in Copilot-Session-Token, with the selected model in its body.
//
// VS Code's Copilot Chat asks the same (automodeService.ts, through
// @vscode/copilot-api's RequestType.AutoModels: {endpoints.api}/models/session)
// with an API version, X-GitHub-Api-Version 2025-10-01, which the editors'
// requests otherwise leave out: without it Copilot answers 404 (#256). Its
// answer has no selected_model: the client takes the first of
// available_models it knows.
//
// Copilot Chat 0.69 (now in microsoft/vscode, extensions/copilot:
// automodeService.ts, autoV2Fetcher.ts) asks neither: POST {api}/auto with
// the turn's prompt, {"prompt": …}, at X-GitHub-Api-Version 2026-08-01
// (another, or none, is 404 "invalid apiVersion"), which answers a
// session_token, the selected_model (its id, supported_endpoints and
// capabilities) and expires_at, a day on. Its pick is made among the
// models the account is served, where /models/session still names the
// same few for every plan (gpt-5.3-codex, gpt-5.4, gpt-5.4-mini,
// claude-haiku-4.5): a Student plan was refused each of those (#256), and
// an Individual one is picked gpt-6-luna. magpie asks /auto first, at
// Copilot Chat's default tier ("balance"), and /models/session only when
// /auto doesn't answer: a pick of /auto's the account was refused has the
// model it may pick by hand stand in. Each pick a request is sent with is
// noted on its try in the route (AutoPick).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/claude"
	"github.com/yetone/magpie/internal/provider/copilot"
)

// copilotAutoResolve is the account's Auto session, asked again a couple of
// minutes before it expires, when fresh is set or once the account was
// refused its model.
func copilotAutoResolve(ctx context.Context, app copilotApp, fresh bool) (copilot.AutoSession, error) {
	copilot.AutoMu.Lock()
	defer copilot.AutoMu.Unlock()
	if a, ok := copilot.AutoSessions[app.Token]; ok && !fresh && (a.ExpiresAt == 0 || time.Until(time.Unix(a.ExpiresAt, 0)) > 2*time.Minute) && !copilot.Refuses(app.Token, a.Model) {
		return a, nil
	}
	s, err := app.session(ctx)
	if err != nil {
		return copilot.AutoSession{}, err
	}
	base := s.apiBase(app.Host)
	a, why, answered := copilotAutoRoute(ctx, app, s, base)
	if why == "" {
		copilot.AutoSessions[app.Token] = a
		return a, nil
	}
	if answered {
		// /auto answered with a model the account was refused: Copilot
		// Chat asks nothing else, and /models/session names the same few
		// models for every plan, which a Student one is refused (#256)
		return copilotAutoFallback(ctx, app, "/auto "+why)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/models/session", strings.NewReader(`{"auto_mode":{"model_hints":["auto"]}}`))
	if err != nil {
		return copilot.AutoSession{}, err
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range s.headers() {
		req.Header.Set(k, v)
	}
	req.Header.Set("X-GitHub-Api-Version", copilot.AutoVersion)
	res, err := Keyed(http.DefaultClient).Do(req)
	if err != nil {
		return copilot.AutoSession{}, errors.New("Copilot Auto: " + err.Error())
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var v struct {
		Token     string          `json:"session_token"`
		Selected  json.RawMessage `json:"selected_model"`
		Available []string        `json:"available_models"`
		ExpiresAt int64           `json:"expires_at"`
	}
	if res.StatusCode == http.StatusNotFound {
		return copilotAutoFallback(ctx, app, "/auto "+why+"; /models/session: "+APIError(b, res.Status))
	}
	if res.StatusCode/100 != 2 || json.Unmarshal(b, &v) != nil || v.Token == "" {
		return copilot.AutoSession{}, errors.New("Copilot Auto: " + APIError(b, res.Status))
	}
	// a model's id, or (Auto v2) the model itself
	var model string
	if json.Unmarshal(v.Selected, &model) != nil {
		var m struct {
			ID string `json:"id"`
		}
		json.Unmarshal(v.Selected, &m)
		model = m.ID
	}
	// one the account was refused is passed over for another available
	if model != "" && copilot.Refuses(app.Token, model) {
		model = ""
	}
	available := slices.DeleteFunc(slices.Clone(v.Available), func(id string) bool { return copilot.Refuses(app.Token, id) })
	// none named: the first available the account's list served, as VS
	// Code picks among the models it knows
	if model == "" {
		copilot.SeenMu.Lock()
		for _, id := range available {
			if _, ok := copilot.Seen[id]; ok {
				model = id
				break
			}
		}
		copilot.SeenMu.Unlock()
	}
	if model == "" && len(available) > 0 {
		model = available[0]
	}
	if model == "" && len(v.Available) > 0 {
		// every model Auto offers the account was refused it: the one it
		// may pick by hand, as when it has no Auto
		return copilotAutoFallback(ctx, app, "/auto "+why+"; every model /models/session offers was refused")
	}
	if model == "" {
		return copilot.AutoSession{}, errors.New("Copilot Auto picked no model")
	}
	a = copilot.AutoSession{Token: v.Token, Model: model, ExpiresAt: v.ExpiresAt, Via: "/models/session", Skipped: why}
	copilot.AutoSessions[app.Token] = a
	return a, nil
}

// copilotAutoRoute asks POST /auto for the model, as Copilot Chat does, at
// its default tier: why says what went wrong when Copilot doesn't answer it
// (an older API, Auto v2 not offered the account), answered being set when
// it did with a pick the account was refused.
func copilotAutoRoute(ctx context.Context, app copilotApp, s copilotSession, base string) (a copilot.AutoSession, why string, answered bool) {
	prompt, _ := ctx.Value(copilot.AutoPromptKey{}).(string)
	if strings.TrimSpace(prompt) == "" {
		prompt = "hi" // a model test, or a turn of tool results alone
	}
	body, _ := json.Marshal(map[string]string{"prompt": prompt, "tier": "balance"})
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/auto", bytes.NewReader(body))
	if err != nil {
		return copilot.AutoSession{}, err.Error(), false
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range s.headers() {
		req.Header.Set(k, v)
	}
	req.Header.Set("X-GitHub-Api-Version", copilot.AutoV2Version)
	res, err := Keyed(http.DefaultClient).Do(req)
	if err != nil {
		return copilot.AutoSession{}, err.Error(), false
	}
	defer res.Body.Close()
	var v struct {
		Token    string `json:"session_token"`
		Selected struct {
			ID        string   `json:"id"`
			Endpoints []string `json:"supported_endpoints"`
		} `json:"selected_model"`
		ExpiresAt int64 `json:"expires_at"`
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	switch {
	case res.StatusCode/100 != 2:
		return copilot.AutoSession{}, APIError(b, res.Status), false
	case json.Unmarshal(b, &v) != nil || v.Token == "" || v.Selected.ID == "":
		return copilot.AutoSession{}, "picked no model: " + claude.ClipLine(QuotedReply(b)), false
	case copilot.Refuses(app.Token, v.Selected.ID):
		return copilot.AutoSession{}, "picked " + v.Selected.ID + ", which the account was refused", true
	}
	// the pick's endpoints, which the account's list may not give
	copilot.SeenMu.Lock()
	if _, ok := copilot.Seen[v.Selected.ID]; !ok || len(v.Selected.Endpoints) > 0 {
		copilotSee(v.Selected.ID, v.Selected.Endpoints)
	}
	copilot.SeenMu.Unlock()
	exp := time.Now().Add(copilot.AutoReuse).Unix()
	if v.ExpiresAt > 0 && v.ExpiresAt < exp {
		exp = v.ExpiresAt
	}
	return copilot.AutoSession{Token: v.Token, Model: v.Selected.ID, ExpiresAt: exp, Via: "/auto"}, "", true
}

// copilotAutoFallback stands in for an Auto session Copilot has none of for
// the account (404): the model it may pick by hand likeliest served (see
// copilotModels) and not refused it, sent without a session, for a while;
// with none, an error that says so.
func copilotAutoFallback(ctx context.Context, app copilotApp, why string) (copilot.AutoSession, error) {
	copilotTermsMu.Lock()
	picks, known := copilotPicks[app.Token]
	copilotTermsMu.Unlock()
	if !known {
		copilotModels(ctx, app)
		copilotTermsMu.Lock()
		picks = copilotPicks[app.Token]
		copilotTermsMu.Unlock()
	}
	picks = slices.DeleteFunc(slices.Clone(picks), func(id string) bool { return copilot.Refuses(app.Token, id) })
	if len(picks) == 0 {
		return copilot.AutoSession{}, errors.New("Copilot doesn't offer Auto to this account (" + why + "), and lists no model it may pick by hand that it serves; check the plan at github.com/settings/copilot")
	}
	a := copilot.AutoSession{Model: picks[0], ExpiresAt: time.Now().Add(10 * time.Minute).Unix(), Via: copilot.AutoFallback, Skipped: why}
	copilot.AutoSessions[app.Token] = a
	return a, nil
}

// ResolveAuto turns a request for a model the account picks itself
// (Copilot's Auto) into one for the model it picked: ctx then carries what
// the request is signed with. Any other model comes back as it was.
func (p Provider) ResolveAuto(ctx context.Context, model string) (context.Context, string, error) {
	if p.Account == nil || p.Account.auto == nil || model != copilot.CopilotAuto {
		return ctx, model, nil
	}
	a, err := p.Account.auto(p.Via(ctx))
	if err != nil {
		return ctx, model, err
	}
	return context.WithValue(ctx, copilot.AutoKey{}, a), a.Model, nil
}

// AutoNext is the model Copilot's Auto picks now for a request ctx resolved
// for it (ResolveAuto), "" for any other: once Retry has said a refused
// pick is worth sending again, the one it goes as.
func (p Provider) AutoNext(ctx context.Context) string {
	if _, ok := ctx.Value(copilot.AutoKey{}).(copilot.AutoSession); !ok || p.Account == nil || p.Account.auto == nil {
		return ""
	}
	a, err := p.Account.auto(p.Via(ctx))
	if err != nil {
		return ""
	}
	return a.Model
}

// copilotAutoSign puts the Auto session on a request: the one ctx carries
// when the body names its model, or, for a body asking for "auto" itself
// (a test of the model), a session asked for here with the body's model
// swapped for the one picked.
func copilotAutoSign(ctx context.Context, app copilotApp, req *http.Request, body []byte) (model string, err error) {
	model = bodyModel(body)
	a, auto := ctx.Value(copilot.AutoKey{}).(copilot.AutoSession)
	auto = auto && a.Model == model
	if auto && !copilot.Refuses(app.Token, model) && copilot.AutoHeld(app.Token, &a) {
		if a.Token != "" {
			req.Header.Set("Copilot-Session-Token", a.Token)
		}
		copilot.NotePick(ctx, a, req)
		return model, nil
	}
	// Auto's pick sent again once the account was refused it
	// (copilotRefused) goes as Auto's next pick
	if model != copilot.CopilotAuto && !auto {
		return model, nil
	}
	a, err = copilotAutoResolve(ctx, app, false)
	if err != nil {
		return model, err
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil {
		return model, errors.New("Copilot Auto: the request isn't JSON")
	}
	m["model"], _ = json.Marshal(a.Model)
	nb, _ := json.Marshal(m)
	SetBody(req, nb)
	if a.Token != "" {
		req.Header.Set("Copilot-Session-Token", a.Token)
	}
	copilot.NotePick(ctx, a, req)
	return a.Model, nil
}

// copilotSee keeps what Copilot said model is served on; under
// copilot.SeenMu.
func copilotSee(model string, endpoints []string) {
	copilot.Seen[model] = copilotAPIs(endpoints)
	copilot.SeenWS[model] = slices.Contains(endpoints, "ws:/responses")
}

func copilotSeenAPIs(model string) []Protocol {
	copilot.SeenMu.Lock()
	defer copilot.SeenMu.Unlock()
	var out []Protocol
	for _, a := range copilot.Seen[model] {
		out = append(out, Protocol(a))
	}
	return out
}

// ForgetCopilotForTest drops what magpie keeps of each Copilot account for
// the process's life — its session (and the API endpoint it named), Auto's
// session, the models it was refused, may pick or saw, and the GitHub
// tokens whose trade was refused — so a test run again (-count), or after
// another that refused the same token, asks the fake GitHub it serves
// rather than the last run's.
func ForgetCopilotForTest() {
	copilotMu.Lock()
	copilotSessions = map[string]copilotSession{}
	copilotMu.Unlock()
	copilot.AutoMu.Lock()
	copilot.AutoSessions = map[string]copilot.AutoSession{}
	copilot.AutoMu.Unlock()
	copilotTermsMu.Lock()
	copilotTerms, copilotPicks = map[string]map[string]bool{}, map[string][]string{}
	copilotTermsMu.Unlock()
	copilot.SeenMu.Lock()
	copilot.Seen, copilot.SeenWS = map[string][]string{}, map[string]bool{}
	copilot.SeenMu.Unlock()
	copilot.RefusedMu.Lock()
	copilot.RefusedAt = map[string]map[string]time.Time{}
	copilot.RefusedMu.Unlock()
	copilotRefusals.Lock()
	copilotRefusals.at, copilotRefusals.status, copilotRefusals.said = map[string]time.Time{}, map[string]int{}, map[string]error{}
	copilotRefusals.Unlock()
}
