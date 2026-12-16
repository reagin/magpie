package provider

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/probelog"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// AccountModelsForTest is p as a signed-in agent whose model list is models,
// so a test can count how often the list is read.
func AccountModelsForTest(p Provider, models func() []catalog.Model) Provider {
	p.Account = &Account{Agent: p.ID, models: models, magpieList: true}
	return p
}

// Result is what a probe of one endpoint came back with.
type Result struct {
	Account  string   `json:"account,omitempty"`
	Protocol Protocol `json:"protocol"`
	OK       bool     `json:"ok"`
	Status   int      `json:"status,omitempty"`
	Millis   int64    `json:"ms"`
	Model    string   `json:"model,omitempty"`
	Error    string   `json:"error,omitempty"`
	// otherAPI: the vendor said the model isn't served on the API asked
	// (catalog.WrongEndpoint), so another may be asked instead
	otherAPI bool
	// modelGone: the vendor said it serves this key not the model asked,
	// on any API (modelUnservedHere), so another model may be asked
	modelGone bool
	// Queued is the vendor's queue message when a plugin's model was
	// queued instead of answered (Qoder's "queued the request for ...").
	// The model is served, so the test is OK: it waits where an agent's
	// turn waits it out.
	Queued string `json:"queued,omitempty"`
	// V1 is the base the request was answered at once the /v1 it was
	// typed without was added (missingV1): the editor's URL takes it
	V1 string `json:"v1,omitempty"`
	// Unserved: the vendor serves this key nothing on this API, whatever
	// the model (catalog.APIRefused: sub2api's "This group does not allow
	// /v1/messages dispatch"). Not a failure of the key: the gateway asks
	// its models on its other APIs.
	Unserved bool `json:"unserved,omitempty"`
	// Region is the region of the provider's preset the key was taken
	// at, once refused at the one it was tested at (testOtherPlace): the
	// editor moves the provider there.
	Region string `json:"region,omitempty"`
}

// Test sends the smallest possible request to each endpoint the vendor
// serves, signed with a key made for it and asking for a model that key
// sees, and reports what came back.
func (p Provider) Test(ctx context.Context) []Result {
	out := p.test(ctx)
	if rs := p.testOtherPlace(ctx, out); rs != nil {
		return rs
	}
	return out
}

// testPreset is the preset a provider's regions are read from (Preset):
// a var, for a test's regions at its own servers.
var testPreset = Preset

// testOtherPlace is the test at the other place of the provider's preset,
// China's or Global's, when the key was refused at this one (401) and is
// taken there: a vendor whose two places keep their own accounts turns a
// key of the other away as invalid (Sidrune AI's global.sidrune.ai, Axo
// 11-20: "Invalid API key" on every endpoint for a China key). Its
// results say the region (Result.Region), for the editor to move there.
// Nil when the key is refused there too, or the preset has no such pair.
func (p Provider) testOtherPlace(ctx context.Context, out []Result) []Result {
	if !keyRefused(out) {
		return nil
	}
	for _, q := range p.atOtherPlace() {
		rs := q.test(ctx)
		if !slices.ContainsFunc(rs, func(x Result) bool { return x.OK }) {
			continue
		}
		for i := range rs {
			rs[i].Region = q.placeID
		}
		return rs
	}
	return nil
}

// placed is the provider put at another region of its preset, with that
// region's id.
type placed struct {
	Provider
	placeID, placeName string
}

// atOtherPlace is the provider at each region of its preset that is the
// other place than the one it is at, China's for Global's and Global's
// for China's (placeOf): a vendor's two places keep their own accounts.
// None when it has no preset with such a pair, or is at no place.
func (p Provider) atOtherPlace() []placed {
	if p.Preset == "" {
		return nil
	}
	pr := testPreset(p.Preset)
	if pr == nil || len(pr.Regions) < 2 {
		return nil
	}
	at := p.regionOf(pr)
	if at == nil || placeOf(*at) == "" {
		return nil
	}
	var out []placed
	for _, r := range pr.Regions {
		if placeOf(r) == "" || placeOf(r) == placeOf(*at) {
			continue
		}
		q := p
		q.atRegionOf(pr, r)
		out = append(out, placed{q, r.ID, r.Name})
	}
	return out
}

// MoveToKeyPlace moves a provider whose model list refused its key (a
// 401, listErr from its Fetch) to the other place of its preset whose
// list takes the key, and saves it there: a Sidrune AI key of China's
// typed into a provider at Global (Axo, 11-20). It says the name of the
// region moved to, or "" when none takes the key, and the provider as
// saved.
func MoveToKeyPlace(ctx context.Context, p Provider, listErr error) (Provider, string) {
	le := (*catalog.ListError)(nil)
	if !errors.As(listErr, &le) || le.Status != http.StatusUnauthorized {
		return p, ""
	}
	for _, q := range p.atOtherPlace() {
		if _, err := q.List(ctx); err != nil {
			continue
		}
		if err := Save(q.Provider); err != nil {
			return p, ""
		}
		return q.Provider, q.placeName
	}
	return p, ""
}

// keyRefused says no endpoint answered and one refused the key itself.
func keyRefused(rs []Result) bool {
	return !slices.ContainsFunc(rs, func(x Result) bool { return x.OK }) &&
		slices.ContainsFunc(rs, func(x Result) bool { return x.Status == http.StatusUnauthorized })
}

func (p Provider) test(ctx context.Context) []Result {
	ctx = withUnreached(p.ownRequests(p.Via(ctx), probelog.KindTest))
	if p.DecideOnly() {
		return p.testDecide(ctx)
	}
	_, listErr := p.Fetch(ctx)
	if client := testClient(ctx); client != "" {
		// the one endpoint that agent's requests go to
		proto := clientProto(client, p.Speaks())
		q, model, ok := p.testWith(proto)
		if why := p.TestsAs(client); why != "" {
			return []Result{{Protocol: proto, Model: model, Error: why}}
		}
		if !ok {
			return []Result{{Protocol: proto, Model: model, Error: "no key is on for this endpoint"}}
		}
		if model == "" && q.zenPublic() {
			return []Result{{Protocol: proto, Error: zenPublicNone}}
		}
		sent := UpstreamName(p, model)
		url, body := tiny(ctx, q, proto, sent)
		ctx, b := q.tested(p.loggedAs(ctx, q), sent, url, asClient(client, proto, body, q.AsksWhole()))
		return []Result{probe(ctx, q, proto, url, b, model, testWait)}
	}
	if p.isClaudeAccount() {
		model := p.testModel(p, Anthropic)
		q := p.routedTo(model)
		return []Result{q.testClaude(p.loggedAs(ctx, q), model)}
	}
	if p.testsTranslated() {
		model := p.testModel(p, CodeAssist)
		q := p.routedTo(model)
		return []Result{q.testTranslated(p.loggedAs(ctx, q), model)}
	}
	var out []Result
	for _, proto := range p.Speaks() {
		if p.IsVertex() && (proto == Chat || proto == Anthropic) {
			// a partner model, and Claude, answer only once the project
			// has turned them on in Model Garden: the provider is tested
			// on Gemini, and such a model by its own test (TestModel)
			continue
		}
		q, model, ok := p.testWith(proto)
		if !ok {
			out = append(out, Result{Protocol: proto, Model: model, Error: "no key is on for this endpoint"})
			continue
		}
		if model == "" && q.zenPublic() {
			// an API Zen serves no free model on: public reaches none
			// of its models, which is no fault of the key's
			continue
		}
		sent := UpstreamName(p, model)
		url, body := tiny(ctx, q, proto, sent)
		ctx, b := q.tested(p.loggedAs(ctx, q), sent, url, body)
		r := probe(ctx, q, proto, url, b, model, testWait)
		// a model the vendor lists and serves this key on no account
		// (sub2api's 404 "… is not supported by any configured account in
		// this group") says nothing of the key: the next model it sees is
		// asked, a few at most
		for tried := []string{model}; r.modelGone && len(tried) < testModels; {
			next := p.testModel(q, proto, tried...)
			if next == "" {
				break
			}
			tried = append(tried, next)
			if len(p.KeysOn()) == 0 {
				q = p.routedTo(next)
			}
			sent := UpstreamName(p, next)
			url, body := tiny(ctx, q, proto, sent)
			ctx, b := q.tested(p.loggedAs(ctx, q), sent, url, body)
			r = probe(ctx, q, proto, url, b, next, testWait)
		}
		if le := (*catalog.ListError)(nil); model == "" && errors.As(listErr, &le) && le.Status == http.StatusUnauthorized {
			// no model to ask, the list having refused the key: the
			// refusal is what the key is told, not the list's absence
			r.Status, r.Error = le.Status, cmp.Or(le.Msg, le.StatusText)
		}
		out = append(out, r)
	}
	if len(out) == 0 && p.zenPublic() {
		out = append(out, Result{Protocol: Chat, Error: zenPublicNone})
	}
	if p.IsRemoteMagpie() {
		// The model list already checked its key and named its decisions.
		if model := p.Jev(); listErr == nil && model != "" {
			out = append(out, Result{Protocol: "decide", Model: model, OK: true, Status: http.StatusOK})
		}
	} else if p.Decides() {
		out = append(out, p.testDecide(ctx)...)
	}
	return out
}

// ModelTest says why p's models can't each be sent a test request ("" when
// they can): "decide" for a decision API whose models can't each be sent
// a System One question (AsksDecideModels), whose endpoint Test asks it
// for them; "own-api" for a sign-in reached
// through its agent's own API (Cursor, Devin, Kiro, Zed, Qoder, a Google
// sign-in), which the gateway translates every request for, so a probe
// has no endpoint to go to. A Google sign-in's are asked through the
// gateway's translator (testsTranslated). Vertex AI's generateContent is
// asked as it is.
func (p Provider) ModelTest() string {
	if p.DecideOnly() {
		if p.AsksDecideModels() {
			return ""
		}
		return "decide"
	}
	if p.isClaudeAccount() || p.testsTranslated() || p.IsVertex() {
		return ""
	}
	for _, pr := range p.Speaks() {
		if pr == Chat || pr == Responses || pr == Anthropic || pr == Gemini && p.Gemini != "" {
			return ""
		}
	}
	return "own-api"
}

// AsksDecideModels reports whether each of p's decision models can be
// sent a System One question of its own (TestModels): where the API is
// System One's, TypeSafe's or a gateway's that serves it as it is
// (Vercel's TypeSafe API, OpenRouter's), or Workers AI's, which DecideAsk
// wraps it for (ARNO on Discord: cloudflare-jev's models couldn't be
// tested from their right-click); not Vercel's evaluation models, which
// name the model in headers of their own. Google's Decisions API, which
// DecideAsk asks as it takes it, can be too.
func (p Provider) AsksDecideModels() bool {
	v := p.DecideVia()
	return p.Decides() && (v == ViaSystemOne || v == ViaVercel || v == ViaCloudflare || v == ViaGoogle)
}

// testWait is how long a probe waits for an answer; drawWait, for a
// picture, which takes an images API longer than a word takes chat;
// pluginTestWait, for a plugin's provider, whose fetch may renew the
// sign-in or ask its vendor more than once before it answers, as it does
// for the gateway, which gives it no such bound (mingxia_16024 on
// Discord: every Qoder and WorkBuddy model's test ended at 20s while
// agents were answered), and for a remote magpie, whose gateway serves
// such plugins' models in turn and asks again where its own retries do
// (plugins#827: a plugin model tested in 60s here had 20s through it).
// connectWait is how long a probe waits for its connection (a TLS
// handshake done, through any proxy) before it gives up on the host: an
// address nothing answers at is said in that time, not the whole wait's
// (RIck on Discord: a failing test took too long to say so).
var (
	testWait       = 20 * time.Second
	drawWait       = 2 * time.Minute
	pluginTestWait = time.Minute
	connectWait    = 10 * time.Second
)

// TestModels sends each of models the smallest request, a few at a time,
// on the endpoint it's served on and with a key that sees it: whether each
// answers, not only whether the vendor does. Results are in models' order.
func (p Provider) TestModels(ctx context.Context, models []string) []Result {
	ctx = withUnreached(p.ownRequests(p.Via(ctx), probelog.KindTest))
	out := make([]Result, len(models))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, model := range models {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if err := context.Cause(ctx); err != nil {
				// stopped, or out of time, before its turn came
				out[i] = Result{Model: model, Error: "not asked: " + err.Error()}
				return
			}
			out[i] = p.testOne(ctx, model)
		}()
	}
	wg.Wait()
	return out
}

func (p Provider) testOne(ctx context.Context, model string) Result {
	if pat, off := ModelDisabled(p.ID, model); off {
		// the user disabled it (#1867): not even a test reaches it
		return Result{Model: model, Error: fmt.Sprintf("model %s/%s is disabled in magpie (it matches %q in Settings › Models › Disabled models)", p.ID, model, pat)}
	}
	if p.DecidesModel(model) && p.AsksDecideModels() {
		// a decision model is sent the smallest System One question, a
		// yes-or-no (ARNO on Discord: a System One model typed in by hand
		// couldn't be tested from its right-click)
		t0 := time.Now()
		r := Result{Protocol: "decide", Model: model}
		err := p.AskSystemOne(ctx, model)
		r.Millis = time.Since(t0).Milliseconds()
		if err != nil {
			r.Error = err.Error()
			if de := (*DecideError)(nil); errors.As(err, &de) {
				r.Status = de.Status
			}
			return r
		}
		r.OK, r.Status = true, http.StatusOK
		return r
	}
	client := testClient(ctx)
	if why := p.TestsAs(client); why != "" {
		return Result{Protocol: clientProto(client, p.Speaks()), Model: model, Error: why}
	}
	// the account a request for it goes to, not the pool's first: one
	// the user lets serve it whose own list has it, as routing takes it
	// (AccountsFor; #4992, scutken: a newapi pool's grok-4.7, served by
	// its third account alone, was asked of the first and failed 503 "no
	// available channel" while real requests were answered)
	var acct Provider
	if ref := testOnRef(ctx); ref != "" && p.Account != nil {
		// the account the user picked to test (TestOn)
		var found bool
		if acct, found = p.accountNamed(ref); !found {
			return Result{Model: model, Error: fmt.Sprintf("no account %q", ref)}
		}
	} else if ref != "" {
		var found bool
		if p, found = p.keyNamed(ref); !found {
			return Result{Model: model, Error: "no such key"}
		}
		acct = p
	} else {
		var ok bool
		if acct, ok = p.accountFor(model); !ok {
			return Result{Model: model, Error: AccountsBarred}
		}
	}
	ctx, p = p.loggedAs(ctx, acct), acct
	if p.isClaudeAccount() {
		return p.testClaude(ctx, model)
	}
	if client == "" && p.chatGPTDraws(model) {
		// a ChatGPT account's GPT Image draws on its Codex backend's images
		// API, as the gateway draws it (drawImages): asked as a chat on
		// /responses it is refused, "The 'gpt-image-2.5' model is not
		// supported when using Codex with a ChatGPT account" (ChangQiu on
		// Discord)
		b, _ := json.Marshal(map[string]any{"model": model, "prompt": "a dot", "n": 1, "quality": "low"})
		return probe(ctx, p, Chat, strings.TrimRight(p.Base(Responses), "/")+"/images/generations", b, model, drawWait)
	}
	if p.testsTranslated() || client == "" && p.pluginTranslated(model) {
		return p.testTranslated(ctx, model)
	}
	var protos []Protocol
	for _, pr := range p.Speaks() {
		if pr == Chat || pr == Responses || pr == Anthropic || pr == Gemini {
			protos = append(protos, pr)
		}
	}
	if len(protos) == 0 || p.DecidesModel(model) {
		return Result{Model: model, Error: "this provider can't be sent a test request"}
	}
	// a model the user said makes videos is asked on /videos, where a
	// test would start a paid render: it is said so, not failed as a chat
	if client == "" && p.ModelKind(model) == KindVideo {
		return Result{Model: model, Error: "a video model isn't tested: it makes videos at the provider's /videos API, which a test would pay for"}
	}
	// the endpoint the vendor's list says serves it, else Anthropic's for a
	// Claude model, else the one it prefers; an image model draws on the
	// chat endpoint's images API
	proto := protos[0]
	draws := client == "" && p.drawsOnImages(model) && slices.Contains(protos, Chat)
	if client != "" {
		// on the API that agent's requests go to (TestAs)
		proto = clientProto(client, protos)
	} else if draws {
		proto = Chat
	} else if retrievalOf(model) != "" && slices.Contains(protos, Chat) {
		// an embedding or rerank model, at the OpenAI-style base's
		// /embeddings or /rerank, where the gateway sends it (tiny)
		proto = Chat
	} else if apis := p.APIs(model); apis != nil {
		if i := slices.IndexFunc(protos, func(pr Protocol) bool { return slices.Contains(apis, pr) }); i >= 0 {
			proto = protos[i]
		}
	} else if isClaude(model) && slices.Contains(protos, Anthropic) {
		proto = Anthropic
	}
	// a key made for that endpoint, else one made for any, that sees it
	q, ok := p.keySeeing(proto, model)
	if !ok {
		why := "no key that's on sees this model"
		if p.keysBarred(model) {
			why = KeysBarred
		}
		return Result{Protocol: proto, Model: model, Error: why}
	}
	if draws {
		// as the gateway does, one the images API doesn't serve is tried
		// in chat, and only its answer said when that fails too. Both go
		// out under the name magpie knows the model by: the gateway builds
		// those bodies itself and an upstream name is never written into
		// one, so asking for the model's own here is what tests a drawing
		// the way a real one is made — a name the vendor serves drawings
		// by is not one magpie sends them as
		url, body := tinyDrawing(q, model)
		r := probe(ctx, q, proto, url, []byte(body), model, drawWait)
		if !r.OK && q.Account == nil && ((r.Status == 404 || r.Status == 405) && HostOf(q.Chat) != "openrouter.ai" || r.Status == 400 && catalog.PointsToChat(r.Error)) {
			url, body := tiny(ctx, q, proto, model)
			ctx, b := q.tested(ctx, model, url, body)
			if c := probe(ctx, q, proto, url, b, model, testWait); c.OK {
				return c
			}
		}
		return r
	}
	r := q.testOn(ctx, client, proto, model, UpstreamName(p, model))
	if !r.OK && client == "" && proto == Chat && r.Status == 400 && catalog.DrawsID(model) && catalog.PointsToImagesAPI(r.Error) {
		// an image model its name doesn't place on the images API
		// (agnes-image-2.5-flash, #1837), which the vendor turns away in
		// chat naming that API: the gateway draws with it there, so it is
		// tested there
		url, body := tinyDrawing(q, model)
		if d := probe(ctx, q, proto, url, []byte(body), model, drawWait); d.OK {
			return d
		}
	}
	if !r.OK && r.otherAPI && client != ClientClaudeCode && retrievalOf(model) == "" {
		// the vendor's word that the model isn't served on that API: it
		// is asked on the next one that may serve it, as the gateway asks
		// a request there (usable), and that one's answer is the model's
		// (#3766, char1eslu: models AgentRouter turns away on chat
		// completions were red there while the gateway answered them on
		// Responses). As Codex it is asked with Codex's headers, as the
		// gateway sends them on Responses and Chat; as Claude Code it
		// stays, since the gateway sends Claude Code's on Messages alone.
		apis := p.APIs(model)
		for _, next := range protos {
			if next == proto || !(apis == nil && !p.NamedOnlyOn(next) || slices.Contains(apis, next)) {
				continue
			}
			q, ok := p.keySeeing(next, model)
			if !ok {
				continue
			}
			if n := q.testOn(ctx, client, next, model, UpstreamName(p, model)); n.OK || !n.otherAPI {
				return n
			}
		}
	}
	return r
}

// testOn is model's test on proto's endpoint with p's key, asked for by
// its upstream name, as client would ask it when one is named (TestAs).
func (p Provider) testOn(ctx context.Context, client string, proto Protocol, model, upstream string) Result {
	url, body := tiny(ctx, p, proto, upstream)
	if client != "" {
		body = asClient(client, proto, body, p.AsksWhole())
	}
	ctx, b := p.tested(ctx, upstream, url, body)
	return probe(ctx, p, proto, url, b, model, testWait)
}

// testModels is how many models a test of one endpoint asks at most, the
// first and the next ones when each is refused as a model the key isn't
// served (Result.modelGone).
const testModels = 3
