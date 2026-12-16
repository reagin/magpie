package gateway

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/antigravity"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/media/imagegen"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// drawOnAccounts is draw on a subscription's accounts in the order its
// text requests go over them (the provider's candidates, without its
// fallback models): one whose plan won't draw (chatgpt.com's 403
// {"detail":"Forbidden"} for a plan without images) or is out of them
// hands the request to the next, as a Plus account further down draws
// what the pinned one may not (#545). The refusal is of images alone, so
// no account rests for text over it. It answers with the account that
// drew, or the last one's error when every one refused. A provider's keys
// are gone over the same way (#1657): a key whose own list of models
// leaves the image model out never draws, nor is the first key used for
// one only another lists; with every key or account set not to serve the
// model, it is refused with why, as a chat is.
func (s *Server) drawOnAccounts(ctx context.Context, r *http.Request, p provider.Provider, model string, d imagegen.Drawing) (provider.Provider, imagegen.Drawn, int, time.Time, error) {
	if p.Account == nil && p.Key == "" {
		// no key and no account (a local ollama): nothing to go over
		tried := sideOf(ctx).try(candidateOf(p, model))
		heardReply(ctx, p, nil)
		out, code, err := s.draw(ctx, p, model, d)
		tried(code, err)
		return p, out, code, time.Time{}, err
	}
	cs, refused, back, msg := s.drawingAccounts(r, p, model, d.Model)
	if refused != 0 {
		return p, imagegen.Drawn{}, refused, back, errors.New(msg)
	}
	cs = probeOne(cs) // of those resting, only the one back soonest (#1799)
	var out imagegen.Drawn
	var code int
	var err error
	for i, c := range cs {
		p = c.p
		tried := sideOf(ctx).try(c)
		heardReply(ctx, p, nil)
		out, code, err = s.draw(ctx, p, model, d)
		tried(code, err)
		if err != nil && ctx.Err() == nil {
			restDrawer(c, code, err.Error())
		}
		if err == nil || ctx.Err() != nil || i+1 == len(cs) || !accountRefusedDrawing(code) && !keyLacksModel(code, err) {
			break
		}
	}
	return p, out, code, time.Time{}, err
}

// drawingAccounts are the accounts or keys of p (which has some) a request
// for model that isn't a chat goes over when model is one magpie names
// itself beside p's chat models (a drawing, a WorkBuddy plan's video), in
// the order its text requests go over them: an account's own list of
// models never bars one where it can't name it (listsCantName), an
// account whose list lacks it is asked last, and those the calling key may
// not use are left out (#905). With none left it gives the status, when
// it is back for a cap (else zero), and what the caller is told (asked is
// the model as the caller named it).
func (s *Server) drawingAccounts(r *http.Request, p provider.Provider, model, asked string) ([]candidate, int, time.Time, string) {
	q := p.Alone()
	cs := s.candidates(q, model, provider.Chat)
	// an account whose list lacks the image model is put aside for text
	// when another's list is unknown; for drawing it is asked last
	_, _, left, barred := perKeyBarred(q, model, provider.Chat)
	if listsCantName(q) {
		// its accounts' own lists of models are picked from its chat
		// models, which its image models are never among: a list keeps
		// an account from no drawing, as it couldn't name one
		for _, c := range barred {
			if c.capped == nil {
				left = append(left, c)
			}
		}
		barred = slices.DeleteFunc(barred, func(c candidate) bool { return c.capped == nil })
	}
	for _, c := range left {
		if !slices.ContainsFunc(cs, func(o candidate) bool { return o.p.AccountID() == c.p.AccountID() }) {
			cs = append(cs, c)
		}
	}
	// the accounts the calling key may not use are left out of the whole
	// fan-out (#905): the next one a refusal hands the request to no less
	// than the first, so none it may not use draws
	if keyWho, held := accountHolds(r); held {
		cs = slices.DeleteFunc(cs, func(c candidate) bool { return !accountAllowed(keyWho, c) })
		if len(cs) == 0 {
			return nil, http.StatusForbidden, time.Time{}, keyAccountsError(keyWho, asked)
		}
	}
	if len(cs) == 0 && slices.ContainsFunc(barred, func(c candidate) bool { return c.capped != nil }) {
		// every account is held at its usage cap
		msg, back := cappedError(model, barredOf(barred, q, false, provider.Chat, nil), time.Now())
		return nil, http.StatusTooManyRequests, back, msg
	}
	if len(cs) == 0 && len(barred) > 0 {
		// every key or account is set not to serve the model (#474)
		return nil, http.StatusForbidden, time.Time{}, barredError(asked, barredOf(barred, q, false, provider.Chat, nil))
	}
	if len(cs) == 0 {
		cs = []candidate{{p: p, model: model, rest: p.ID}}
	}
	return cs, 0, time.Time{}, ""
}

// restDrawer rests the image model on c's account when the account is out
// of its quota for it, until the reset the refusal names (Antigravity's
// "Your quota will reset after 3h19m30s.", failwords.ResetsAt), or a ChatGPT
// account's image window's as its headers told it (codex.ImageHeardOf), else
// quotaRest; a 429 the headers said came with that window full is out of
// quota whatever its words. Only the model rests (restID), never the
// account: its text models draw on allowances of their own. The next
// drawing then asks the accounts that still have it first (restLast in
// candidates), and a chat on that image model goes past it too, where
// before every drawing asked the spent account first again (01huadalang
// on Discord). A failure of any other kind rests nothing, as before: a
// key, a request refused, a vendor down; nor does any on a provider set
// never to rest for a limit (LimitRestOff).
func restDrawer(c candidate, code int, msg string) {
	if c.p.Account == nil || c.p.LimitRestOff || c.model == "" || c.off {
		return
	}
	now := time.Now()
	agent, user := c.p.Account.UsageAgent(), c.p.Account.User
	// the image window a ChatGPT account's reply told (#6412)
	heard, told := codex.ImageHeardOf(agent, user, now)
	told = told && strings.HasPrefix(c.model, codexDrawerFamily)
	if failure(code, []byte(msg)) != failQuota && (code != http.StatusTooManyRequests || !told || heard.Used < 100) {
		// a 429 whose words read as a short rate limit ("image limit
		// reached") is the allowance's when the headers said it is full
		return
	}
	r := Rest{Why: failQuota, Status: code, By: "quota", Key: c.restID(), Model: c.model,
		agent: agent, user: user, said: msg}
	d := quotaRest
	if w := failwords.ResetsAt([]byte(msg), now); w > 0 {
		d, r.By = min(w, longestQuota), "resets"
	} else if told {
		// a ChatGPT image refusal whose body names no reset: its window's,
		// as the reply's headers told it, not quotaRest's guess
		d, r.By = min(heard.Resets.Sub(now), longestQuota), "resets"
	}
	if most := c.p.LimitRestMost(); most > 0 {
		d = min(d, most) // the most the user set a limit rests it (#1421)
	}
	r.Until = onWall(now.Add(d))
	restingUntil.Lock()
	restingUntil.m[r.Key] = r.Until
	restingUntil.note[r.Key] = r
	restingUntil.Unlock()
}

// accountRefusedDrawing says a failure to draw was the account's — its
// sign-in, its plan, its allowance — not the request's, so another
// account of the subscription may draw it.
func accountRefusedDrawing(code int) bool {
	switch code {
	case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden, http.StatusTooManyRequests:
		return true
	}
	return false
}

// draw asks the provider for d's images, on the API model draws on there,
// and on the other when that one isn't served. A drawing asked at a tier
// the vendor turns away is asked once more at the model's own size
// (draw_tier.go), so a resolution set in Settings never keeps an image
// from being drawn.
func (s *Server) draw(ctx context.Context, p provider.Provider, model string, d imagegen.Drawing) (imagegen.Drawn, int, error) {
	out, code, err := s.drawAsked(ctx, p, model, d)
	if imagegen.TierRefused(d, code, err) && ctx.Err() == nil {
		plain := d
		plain.Tier = ""
		plain.Size = d.Shape()
		if o, c, e := s.drawAsked(ctx, p, model, plain); e == nil {
			out, code, err, d = o, c, e, plain
		}
	}
	if err == nil {
		out.Resolution = cmp.Or(d.Tier, d.Size)
	}
	return out, code, err
}

func (s *Server) drawAsked(ctx context.Context, p provider.Provider, model string, d imagegen.Drawing) (imagegen.Drawn, int, error) {
	// the headers the user gave the image model
	ctx = provider.WithModel(ctx, p.ID, model)
	if media.DrawsWorkBuddy(p) {
		return s.drawWorkBuddy(ctx, p, model, d)
	}
	if drawsMuse(p) {
		return s.drawMuse(ctx, p, model, d)
	}
	if imagegen.DrawsCodex(p) || media.DrawsGrok(p) {
		return s.drawImages(ctx, p, model, d)
	}
	if imagegen.DrawsCopilot(p) {
		return s.drawImages(ctx, p, model, d)
	}
	if googleAccount(p) || pluginDrawsGemini(p, model) {
		out, code, err := s.drawCodeAssist(ctx, p, model, d)
		if err == nil && p.Account != nil {
			own := p.OwnModelID(model)
			sent := antigravity.SentID(own, "", p.Account.Agent)
			out.SentModel = provider.UpstreamNameAsIn(wiresOf(ctx), p.ID, own, sent)
		}
		return out, code, err
	}
	if vertexDrawsGemini(p, model) {
		// on generateContent, which an express-mode key, with no chat
		// completions at all, is served too (#7263)
		return s.drawGemini(ctx, p, model, d)
	}
	if p.Base(provider.Chat) == "" && p.Base(provider.Responses) == "" {
		return imagegen.Drawn{}, 400, fmt.Errorf("%s can't draw: magpie draws only through an OpenAI-compatible API, and %s has none", p.Name, p.Name)
	}
	via := viaFor(p, model)
	out, code, err := s.drawOn(ctx, p, model, d, via)
	if err != nil && via != viaGemini && (((code == 404 || code == 405) && !(imagegen.IsOpenRouter(p) && via == viaImages)) || pointsAway(via, code, err)) {
		other := viaChat
		if via == viaChat {
			other = viaImages
		}
		// the vendor named the other API: its answer there is the one to
		// tell, not the refusal that sent the request on
		if o, c, e := s.drawOn(ctx, p, model, d, other); e == nil || pointsAway(via, code, err) {
			return o, c, e
		}
	}
	return out, code, err
}

// pointsAway is whether a vendor turned a drawing away on one API with
// words that send it to the other: a 400 on chat completions saying "Use
// /v1/images/generations" (Agnes, #1837), a relay's 403 whose keys reach
// the images API alone and says so (#8958), or one on the images API
// naming chat completions. The model is then asked there, as when the API
// it was asked on isn't served at all (404, 405). A 403 that names no
// other API stays the answer.
func pointsAway(via drawVia, code int, err error) bool {
	if code != http.StatusBadRequest && code != http.StatusUnprocessableEntity && code != http.StatusForbidden {
		return false
	}
	if via == viaChat {
		return catalog.PointsToImagesAPI(err.Error())
	}
	return catalog.PointsToChat(err.Error())
}

func (s *Server) drawOn(ctx context.Context, p provider.Provider, model string, d imagegen.Drawing, via drawVia) (imagegen.Drawn, int, error) {
	switch via {
	case viaGemini:
		return s.drawGemini(ctx, p, model, d)
	case viaChat:
		return s.drawChat(ctx, p, model, d)
	}
	return s.drawImages(ctx, p, model, d)
}
