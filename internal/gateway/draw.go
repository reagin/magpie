package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/media/imagegen"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
)

// The gateway draws: /v1/images/generations and /v1/images/edits take
// OpenAI's images request and answer in its shape, whichever vendor draws.
// A model on an images API (gpt-image, dall-e, imagen, flux, seedream,
// qwen-image…) is asked there. OpenRouter uses its /images endpoint for
// those models; its chat image models (gemini-*-image, gpt-5-image) stay on
// chat completions with modalities. Gemini at Google is asked on its own
// generateContent. A request that names no model draws with the Settings'
// image generation model, or one magpie picks (AutoDrawer).

// DrawAgent is the User-Agent magpie's generate_image tool adds to its own.
const DrawAgent = "magpie-image/1"

// drawTimeout is how long a vendor is given to draw: to answer, and to send
// all of its answer. It is Settings' Image generation timeout (neighbads on
// X: a slow image endpoint needs more than the 5 minutes it was fixed at),
// read as each request comes, in drawUnits.
func drawTimeout() time.Duration {
	return settings.Shared().ImageWait() / time.Minute * drawUnit
}

// drawUnit is a minute of drawTimeout: a test makes it shorter, rather than
// wait the minutes out.
var drawUnit = time.Minute

// maxDrawings is how many images one request may ask for.
const maxDrawings = 4

func (s *Server) images(edit bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		inputBody, admitted := s.requestBody(w, r, provider.Chat)
		if !admitted {
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(inputBody))
		defer func() {
			if r.MultipartForm != nil {
				r.MultipartForm.RemoveAll()
			}
		}()
		start := time.Now()
		d, err := readDrawing(r)
		if err != nil {
			writeError(w, provider.Chat, 400, err.Error())
			return
		}
		if edit && len(d.Images) == 0 {
			writeError(w, provider.Chat, 400, "an edit needs the image to edit")
			return
		}
		who := callerOf(r)
		call := Call{Time: start, From: provider.Chat, Agent: who.agent, Via: who.via, Model: d.Model, headers: headerLogOf(r.Context())}
		usage.Saw(agentOf(r))
		fail := func(code int, msg string) {
			call.Status, call.Error, call.Millis = code, msg, time.Since(start).Milliseconds()
			writeError(w, provider.Chat, code, msg)
			s.record(call)
		}
		named := d.Model != "" // a gateway key's models hold one the caller names (#882)
		if d.Model == "" {
			m, ok := drawer()
			if !ok {
				if v := DrawerMissing(); v != "" {
					fail(400, fmt.Sprintf("no model to draw with: the Image generation model picked in magpie's Settings, %q, isn't set up any more: pick another in Extensions → MCP → Built-in tools → Image generation, or name one", v))
					return
				}
				fail(400, "no model to draw with: pick one in magpie's Extensions → MCP → Built-in tools → Image generation, or name one")
				return
			}
			d.Model, call.Model = m, m
		}
		p, model, ok := s.drawingModel(r, d.Model)
		if !ok {
			if agentOf(r) == "codex" && !strings.Contains(d.Model, "/") {
				fail(400, "no model to draw with: Codex's provider has no matching image model and magpie's Extensions → MCP → Built-in tools → Image generation has none enabled")
				return
			}
			if off, isOff := provider.SwitchedOff(d.Model); isOff && nameTold(r, d.Model) {
				fail(404, switchedOff(off, d.Model))
				return
			}
			fail(404, fmt.Sprintf("magpie knows no model %q to draw with", d.Model))
			return
		}
		g, ms, isGroup := drawingGroup(d.Model, p, model)
		if isGroup {
			r = heldByGroup(r, g) // held to the group's accounts, if it is
		}
		keyWho, keyHeld := keyHolds(r)
		if named && (isGroup && !groupGiven(r, keyWho, keyHeld, g, ms) || keyHeld && !isGroup && !modelAllowed(keyWho, p, model)) {
			// a group's limit spent is its image (video) members', which a
			// chat's FindGroup leaves out (provider.MakesOnly)
			if isGroup && !groupBarred(keyWho, g) {
				fail(keyGroupRefusal(w, keyWho, d.Model, ms))
				return
			}
			fail(keyModelRefusal(w, keyWho, d.Model))
			return
		}
		if msg, off := modelOff(p, model, d.Model); off { // disabled by the user (#1867)
			fail(403, msg)
			return
		}
		// the models to draw on, the next asked while one fails: a routing
		// group's members in its routing's order (#2005), else the one
		tries := []provider.Member{{Provider: p, Model: model}}
		if isGroup {
			var paused []provider.Paused
			if ms, paused = provider.PausedOut(g.Live(), ms, ruleAgentOf(r), "", ruleClock()); len(ms) == 0 && len(paused) > 0 {
				fail(503, pausedError(d.Model, paused))
				return
			}
			var keeps map[string]bool
			if keyHeld {
				keeps = groupKeeps(keyWho, g, ms)
			}
			t := s.drawingTries(keyRouted(access.Caller(r.Context()), g), ms, keeps, drawsModel)
			if len(t) == 0 && keeps != nil {
				fail(keyGroupRefusal(w, keyWho, d.Model, ms))
				return
			}
			if len(t) > 0 {
				tries = t
			}
		}
		// masked unless every model it may be drawn on is a provider the
		// user set to go unmasked (unmaskedMembers), as a chat's is
		var hits maskHits
		if !unmaskedMembers(tries) {
			var unmask func()
			w, d.Prompt, unmask, hits, err = redactedPromptHits(r.Context(), w, d.Prompt)
			defer unmask()
			// the fields passed on as they came are masked as the prompt is,
			// as a video's are
			if err == nil {
				var extra maskHits
				err = maskStrings(r.Context(), d.Extra, &extra)
				hits.add(extra)
			}
			if err != nil {
				fail(maskStatus(err), err.Error())
				return
			}
		}
		// the Routing page lists it as it does a chat, each account or
		// member asked a try of its one route (sideRoute)
		var grp *GroupRef
		if isGroup {
			grp = groupRef(g, ms)
		}
		side := s.beginSide(r, start, call.Model, p.ID, grp)
		side.masked(noteMasked(r, "image", hits, d.Prompt, side.id(), p.ID, call.Model))
		noteRulesAlone(r, hits)
		call.Provider, call.To = p.ID, provider.Chat
		ctx, cancel := imagegen.DrawWithin(withSide(r.Context(), side), drawTimeout())
		defer cancel()
		// the account that drew, or refused last, is the one recorded
		var (
			drew    provider.Provider
			out     imagegen.Drawn
			code    int
			capBack time.Time
			skipped []string
		)
		var heard heardHeaders
		for i, m := range tries {
			call.Provider, model = m.Provider.ID, m.Model
			heard.put(nil)
			tryCtx := withReplySink(ctx, m.Provider.ID, heard.put)
			drew, out, code, capBack, err = s.drawOnAccounts(tryCtx, memberOn(r, g, m), m.Provider, m.Model, d)
			// a group's next member is asked as a chat's would be: while
			// this one's vendor fails, is out of quota or doesn't serve the
			// model; a refusal of the request itself is the request's
			if err == nil || ctx.Err() != nil || i+1 == len(tries) || !retryable(code, []byte(err.Error())) {
				break
			}
			skipped = append(skipped, m.Provider.ID+"/"+m.Model+": "+err.Error())
		}
		heard.into(w.Header())
		p = drew
		call.Fallback = strings.Join(skipped, "; ")
		call.Millis = time.Since(start).Milliseconds()
		call.Status, call.Usage.Input, call.Usage.Output = code, out.Input, out.Output
		if err == nil && len(out.Images) == 0 {
			code, err = 502, errors.New(model+" drew nothing"+imagegen.VendorSaid(out.Text))
			call.Status = code
		}
		providerKeyID, providerKeyName := "", ""
		if p.Account == nil && p.Key != "" {
			providerKeyID, providerKeyName = provider.KeyID(p.Key), p.KeyName
		}
		var cost *float64
		if err == nil && code >= 200 && code < 300 {
			cost = mediaCost(p, model, out.SentModel, "", start, drawMediaUse(d, out))
		}
		side.end(p, model, call.Status, err, ir.Usage{Input: out.Input, Output: out.Output}, "", cost)
		appendUsage(r, usage.Record{RouteID: side.id(), Operation: "generate_content", Time: start, Agent: call.Agent, Via: call.Via, Provider: p.ID, Host: p.Where(), Model: model, Requested: call.Model, ProviderKeyID: providerKeyID, ProviderKeyName: providerKeyName, ProviderAccount: accountOf(p),
			Input: out.Input, Output: out.Output, OwnCost: cost, Millis: call.Millis, Status: call.Status, Session: sessionOf(r.Header)})
		if err != nil {
			call.Error = err.Error()
			s.record(call)
			if d := time.Until(capBack); d > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(int(d.Seconds())+1))
			}
			msg := err.Error()
			if len(skipped) > 0 {
				msg += " (tried first: " + call.Fallback + ")"
			}
			writeError(w, provider.Chat, code, msg)
			return
		}
		s.record(call)
		// asked for the image itself, one the vendor keeps at a URL is
		// fetched through the vendor's proxy (#1576: the 4K image a relay
		// drew in 40 s was lost to generate_image's own download), from
		// public addresses or the vendor's own host only: the URL is in
		// its answer, which the request can steer (vendorClient). One
		// that can't be fetched is answered by its URL all the same, never
		// dropped: it is drawn, and paid for.
		data := make([]map[string]any, 0, len(out.Images))
		for _, im := range out.Images {
			if im.URL != "" && imagegen.Inline(d.Want) {
				if b, mt, err := FetchImage(p.Via(provider.WithModel(r.Context(), p.ID, model)), vendorClient(p), im.URL); err == nil {
					im = media.Picture{Mime: mt, Data: b}
				} else if s.debug {
					log.Printf("images: %s's image at %s is answered by its URL: %v", p.ID, im.URL, err)
				}
			}
			e := map[string]any{}
			if im.URL != "" {
				e["url"] = im.URL
			} else {
				e["b64_json"] = base64.StdEncoding.EncodeToString(im.Data)
				e["mime_type"] = im.Mime
			}
			if out.Revised != "" {
				e["revised_prompt"] = out.Revised
			}
			data = append(data, e)
		}
		res := map[string]any{"created": start.Unix(), "model": p.ID + "/" + model, "data": data,
			"usage": map[string]int{"input_tokens": out.Input, "output_tokens": out.Output, "total_tokens": out.Input + out.Output}}
		if out.Text != "" {
			res["text"] = out.Text
		}
		if len(out.FittedFrom) > 0 {
			res["fitted_from"] = out.FittedFrom
		}
		writeJSON(w, 200, res)
	}
}

// drawingGroup is the routing group a drawing names, with its members
// ready now: by its id ("group/<id>"), or by a bare model id the group
// goes by (provider.GroupFor) that resolved to one of its members. Any
// other names a model on its own.
func drawingGroup(asked string, p provider.Provider, model string) (provider.Group, []provider.Member, bool) {
	return groupToMake(asked, p, model, drawingMembers)
}

// groupToMake is drawingGroup with the group's members found by find:
// a drawing's take its image models in (drawingMembers), a video's are
// FindGroup's.
func groupToMake(asked string, p provider.Provider, model string, find func(ref string) (provider.Group, []provider.Member, bool)) (provider.Group, []provider.Member, bool) {
	ref := asked
	if !provider.IsGroupRef(ref) {
		gid, ok := provider.GroupFor(ref)
		if !ok {
			return provider.Group{}, nil, false
		}
		ref = gid
	}
	g, ms, ok := find(ref)
	if !ok || len(ms) == 0 {
		return provider.Group{}, nil, false
	}
	if ref != asked && !slices.ContainsFunc(ms, func(m provider.Member) bool { return m.Provider.ID == p.ID && m.Model == model }) {
		return provider.Group{}, nil, false
	}
	return g, ms, true
}

// drawingTries are a group's members to draw on, once each, in the order
// its routing tries them for a chat (planGroup); each is gone over on its
// own keys or accounts by drawOnAccounts. A member planning leaves out (all
// its keys barred, say) goes last, so its refusal is the one told only
// when every other failed too; one a calling key may not use (keeps, when
// not nil) is never asked. A group with chat models beside the ones that
// make it (makes) is asked on those alone: its chat members are its
// conversations', and asking one to draw sends the request to a model, or
// a provider's images API, the user never put there to draw
// (changqiu4890 on Discord).
func (s *Server) drawingTries(g provider.Group, ms []provider.Member, keeps map[string]bool, makes func(p provider.Provider, model string) bool) []provider.Member {
	if slices.ContainsFunc(ms, func(m provider.Member) bool { return makes(m.Provider, m.Model) }) {
		ms = slices.DeleteFunc(slices.Clone(ms), func(m provider.Member) bool { return !makes(m.Provider, m.Model) })
	}
	// a member on an account of its own (EastonXvii on X) is one of its
	// own beside the same model on another, or on any: each is asked once
	var out []provider.Member
	seen := map[string]bool{}
	add := func(m provider.Member) bool {
		ref := m.Provider.ID + "/" + m.Model
		k := ref + provider.AccountMark + m.Account
		if seen[k] || keeps != nil && !keeps[ref] {
			return false
		}
		seen[k] = true
		out = append(out, m)
		return true
	}
	cs, _ := s.planGroup(g.Live(), ms, provider.Chat)
	for _, c := range cs {
		for _, m := range ms {
			if m.Provider.ID == c.p.ID && m.Model == c.model && memberHeld(c, m, g) == "" && add(m) {
				break
			}
		}
	}
	for _, m := range ms {
		add(m)
	}
	return out
}

// readDrawing reads an images request: JSON, or the multipart form OpenAI's
// edits take.
func readDrawing(r *http.Request) (imagegen.Drawing, error) {
	var d imagegen.Drawing
	var resolution string
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct == "multipart/form-data" {
		if err := r.ParseMultipartForm(64 << 20); err != nil {
			return d, err
		}
		f := r.MultipartForm
		get := func(k string) string {
			if v := f.Value[k]; len(v) > 0 {
				return strings.TrimSpace(v[0])
			}
			return ""
		}
		d.Model, d.Prompt, d.Size, d.Quality, d.Background, d.Format, d.Want = get("model"), get("prompt"), get("size"), get("quality"), get("background"), get("output_format"), get("response_format")
		d.N, _ = strconv.Atoi(get("n"))
		d.Complexity = get("complexity")
		d.Form = true
		resolution = get("resolution")
		for k := range f.Value {
			d.ExtraOf(k, get(k))
		}
		for _, k := range []string{"image", "image[]"} {
			for _, fh := range f.File[k] {
				pic, err := readPart(fh)
				if err != nil {
					return d, err
				}
				d.Images = append(d.Images, pic)
			}
		}
		if fhs := f.File["mask"]; len(fhs) > 0 {
			pic, err := readPart(fhs[0])
			if err != nil {
				return d, err
			}
			d.Mask = &pic
		}
		if fhs := f.File["markup"]; len(fhs) > 0 {
			pic, err := readPart(fhs[0])
			if err != nil {
				return d, err
			}
			d.Markup = &pic
		}
	} else {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return d, err
		}
		var in struct {
			Model          string          `json:"model"`
			Prompt         string          `json:"prompt"`
			Size           string          `json:"size"`
			Quality        string          `json:"quality"`
			Complexity     string          `json:"complexity"`
			Background     string          `json:"background"`
			Format         string          `json:"output_format"`
			N              int             `json:"n"`
			Image          json.RawMessage `json:"image"`
			Images         json.RawMessage `json:"images"`
			Mask           json.RawMessage `json:"mask"`
			Markup         json.RawMessage `json:"markup"`
			ResponseFormat string          `json:"response_format"`
			Resolution     any             `json:"resolution"`
		}
		if err := json.Unmarshal(body, &in); err != nil {
			return d, fmt.Errorf("the request isn't JSON: %v", err)
		}
		d = imagegen.Drawing{Model: in.Model, Prompt: in.Prompt, Size: in.Size, Quality: in.Quality, Complexity: strings.TrimSpace(in.Complexity), Background: in.Background, Format: in.Format, Want: strings.TrimSpace(in.ResponseFormat), N: in.N}
		if in.Resolution != nil {
			resolution = fmt.Sprint(in.Resolution)
		}
		var all map[string]any
		json.Unmarshal(body, &all)
		for k, v := range all {
			d.ExtraOf(k, v)
		}
		for _, raw := range []json.RawMessage{in.Image, in.Images} {
			for _, src := range imageSources(raw) {
				pic, err := pictureOf(src)
				if err != nil {
					return d, err
				}
				d.Images = append(d.Images, pic)
			}
		}
		if srcs := imageSources(in.Mask); len(srcs) > 0 {
			pic, err := pictureOf(srcs[0])
			if err != nil {
				return d, err
			}
			d.Mask = &pic
		}
		if srcs := imageSources(in.Markup); len(srcs) > 0 {
			pic, err := pictureOf(srcs[0])
			if err != nil {
				return d, err
			}
			d.Markup = &pic
		}
	}
	if d.Mask != nil && d.Markup != nil {
		return d, errors.New("give a mask or a markup layer, not both: an edit takes one")
	}
	d.Model = strings.TrimSpace(d.Model)
	// Ark's layer_decomposition splits the image it is given into layers,
	// and takes no prompt
	if strings.TrimSpace(d.Prompt) == "" && (d.Extra["layer_decomposition"] == nil || len(d.Images) == 0) {
		return d, errors.New("say what to draw in prompt")
	}
	if err := d.SettleTier(resolution); err != nil {
		return d, err
	}
	if d.N <= 0 {
		d.N = 1
	}
	if d.N > maxDrawings {
		return d, fmt.Errorf("n is at most %d", maxDrawings)
	}
	return d, nil
}

// imageSources are the images a JSON field gives: a URL, {"image_url": …},
// or a list of either.
func imageSources(raw json.RawMessage) []string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}
	}
	var obj struct {
		ImageURL json.RawMessage `json:"image_url"`
		URL      string          `json:"url"`
	}
	if json.Unmarshal(raw, &obj) == nil && (len(obj.ImageURL) > 0 || obj.URL != "") {
		if obj.URL != "" {
			return []string{obj.URL}
		}
		return imageSources(obj.ImageURL)
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		var out []string
		for _, e := range list {
			out = append(out, imageSources(e)...)
		}
		return out
	}
	return nil
}

// pictureOf is the image at a data: URL, or an http one left for the vendor
// to fetch.
func pictureOf(src string) (media.Picture, error) {
	src = strings.TrimSpace(src)
	if rest, ok := strings.CutPrefix(src, "data:"); ok {
		meta, data, ok := strings.Cut(rest, ",")
		if !ok || !strings.HasSuffix(meta, ";base64") {
			return media.Picture{}, errors.New("an image's data: URL must be base64")
		}
		b, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return media.Picture{}, fmt.Errorf("an image's data: URL isn't base64: %v", err)
		}
		return media.Picture{Mime: strings.TrimSuffix(meta, ";base64"), Data: b}, nil
	}
	if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		return media.Picture{URL: src}, nil
	}
	return media.Picture{}, errors.New("an image is a data: or http(s) URL")
}

func readPart(fh *multipart.FileHeader) (media.Picture, error) {
	f, err := fh.Open()
	if err != nil {
		return media.Picture{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return media.Picture{}, err
	}
	mt := fh.Header.Get("Content-Type")
	if mt == "" || mt == "application/octet-stream" {
		mt = http.DetectContentType(b)
	}
	return media.Picture{Mime: mt, Data: b}, nil
}

// eachDrawing asks once for each of n images, at once, for a vendor that
// draws one image an answer; what they drew and cost is summed.
func (s *Server) eachDrawing(ctx context.Context, n int, ask func(context.Context) (imagegen.Drawn, int, error)) (imagegen.Drawn, int, error) {
	type result struct {
		out     imagegen.Drawn
		code    int
		err     error
		headers http.Header
	}
	sink, hasSink := ctx.Value(replySinkKey{}).(replySink)
	results := make([]result, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			branch := ctx
			var heard heardHeaders
			if hasSink {
				branch = withReplySink(ctx, sink.id, heard.put)
			}
			o, c, e := ask(branch)
			headers := http.Header{}
			heard.into(headers)
			results[i] = result{o, c, e, headers}
		}()
	}
	wg.Wait()
	var out imagegen.Drawn
	code := 200
	var firstErr error
	var headers, errorHeaders http.Header
	for _, r := range results {
		if headers == nil || len(out.Images) == 0 && len(r.out.Images) > 0 {
			headers = r.headers
		}
		out.Input += r.out.Input
		out.Output += r.out.Output
		if r.err == nil && len(r.out.Images) > 0 {
			if len(out.Images) == 0 {
				out.MediaTokens = r.out.MediaTokens
			} else {
				for part, n := range out.MediaTokens {
					if more, ok := r.out.MediaTokens[part]; ok {
						out.MediaTokens[part] = n + more
					} else {
						delete(out.MediaTokens, part)
					}
				}
			}
		}
		out.Images = append(out.Images, r.out.Images...)
		if r.out.Text != "" && out.Text == "" {
			out.Text = r.out.Text
		}
		if r.err != nil && firstErr == nil {
			firstErr, code = r.err, r.code
			errorHeaders = r.headers
		}
	}
	// some images drawn is an answer; none, the first failure
	if len(out.Images) == 0 && firstErr != nil {
		if hasSink {
			sink.put(errorHeaders)
		}
		return out, code, firstErr
	}
	if hasSink {
		sink.put(headers)
	}
	return out, 200, nil
}

// keyLacksModel says a vendor answered 404 that the model isn't one this
// key or account serves: a relay's "Model "gpt-image-2" is not supported by
// any configured account in this group" for a key of its text models
// alone, while the provider's next key serves it (#1657). The next is
// asked; a bare 404, a wrong address, is the request's and asks none.
func keyLacksModel(code int, err error) bool {
	return code == http.StatusNotFound && err != nil && modelRefused(code, []byte(err.Error()))
}

// saidStatus is the status an error said inside a drawing's 200 stands
// for, which drawOnAccounts goes by: Antigravity tells a model's quota used
// up as the stream's error event as well as a 429 ("You have exhausted
// your capacity on this model. Your quota will reset after 3h19m30s."),
// and told as a 502 it ended the drawing on the spent account while the
// next one had its quota (01huadalang on Discord). Out of quota, or
// rate limited, it is the 429 it would have been; out of credit, the 402;
// anything else the 502 it was, which asks no other account.
func saidStatus(msg string) int {
	b := failwords.Of([]byte(msg))
	switch {
	case failwords.UsedUp.Match(b), failwords.QuotaCodes.Match(b), failwords.Rate.Match(b):
		return http.StatusTooManyRequests
	case failwords.Credit.Match(b):
		return http.StatusPaymentRequired
	}
	return http.StatusBadGateway
}
