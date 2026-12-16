package gateway

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/media/imagegen"
	"github.com/yetone/magpie/internal/gateway/media/videogen"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
)

// The gateway makes videos: POST /v1/videos, GET /v1/videos/{id} and
// GET /v1/videos/{id}/content take OpenAI's Videos API and answer in its
// shape, so its SDKs work unchanged. A video takes seconds to minutes, so a
// request starts one and answers at once with its id; the id is what asks
// for it again. It says who is making the video, video_<provider>.<the
// vendor's id>.<when it started>, so the gateway keeps nothing.
//
// A Grok subscription uses the Imagine API of the backend Grok Build talks
// to: <cli-chat-proxy.grok.com/v1>/videos/generations starts one and answers
// with its request_id. Volcengine Agent Plan uses Ark's asynchronous content
// generation tasks under its /api/plan/v3 base.
//
// Another magpie's videos (a Remote magpie's, #545) are asked of it, at its
// own videos API: its id for one goes, encoded, in the id given here, and
// what it answers comes back with this magpie's id and name for the model.
// A provider set up with a base URL whose own model list marks a model
// "kind": "video" (#1446) is asked the same way, at the OpenAI-shaped
// videos API under its base, on the key that started the video.

// maxVideoBytes is the most of a video the gateway passes on.
const maxVideoBytes = 512 << 20

// videoTimeout is how long a video's vendor is given to answer each of its
// calls: to take the video on, say how it goes, and send it. A video is
// made between them, so it is a setting of its own, not the image
// generation timeout; read as each call comes.
func videoTimeout() time.Duration {
	return settings.Shared().VideoWait()
}

// Videomakers are the models a provider can make videos with: a Grok
// subscription's, another magpie's, a preset plan's models when magpie
// implements that vendor's video API, a MiniMax API key's H3 models
// (media/videogen), a WorkBuddy plan's those its config lists
// (video_workbuddy.go), and those a provider's own model list marks as
// video models (videogen.CustomMakers).
func Videomakers(p provider.Provider) []catalog.Model { return VideomakersOf(p, p.Available) }

// VideomakersOf is Videomakers with p's model list from avail, called only
// when it is wanted, as DrawersOf is: the Providers page has each
// provider's list at hand. What avail gives is only read.
func VideomakersOf(p provider.Provider, avail func() []catalog.Model) []catalog.Model {
	api := videoAPIOf(p)
	switch {
	case api == nil:
		return nil
	case api.Models != nil:
		return api.Models(p, avail)
	case len(p.PlanVideos()) > 0:
		// a plan's (the Volcengine Agent Plan's Seedance)
		return videogen.PlanModels(p, avail)
	}
	return videogen.CustomMakersOf(p, avail)
}

// OfferedVideomakers are Videomakers less those the user unticked in p's
// editor (provider.HiddenVideomakers, axelburks on Discord), as
// OfferedDrawers are of its image models: the video models a list offers to
// pick from and Automatic picks among. A request that names a hidden one
// still makes its video (bareVideomaker and videosCreate read Videomakers).
func OfferedVideomakers(p provider.Provider) []catalog.Model {
	ms := Videomakers(p)
	if len(p.HiddenVideomakers) == 0 {
		return ms
	}
	return slices.DeleteFunc(slices.Clone(ms), func(m catalog.Model) bool { return p.VideomakerHidden(m.ID) })
}

// markedKey is p on its key whose mark is by (keyMark), while that key is
// still on.
func markedKey(p provider.Provider, by string) (provider.Provider, bool) {
	if p.IsPlugin() {
		// the plugin's account that started it, while it is still on
		for _, q := range append([]provider.Provider{p}, p.AlsoOn()...) {
			if videogen.KeyMark(q) == by {
				return q, true
			}
		}
		return p, false
	}
	if p.Key == "" {
		return p, by == "0"
	}
	for _, k := range p.KeysOn() {
		if q := p.WithKey(k); videogen.KeyMark(q) == by && videoAPIOf(q) != nil {
			return q, true
		}
	}
	return p, false
}

// videomaker is the model a request that names none makes its video with:
// the Settings' VideoGen while it resolves, else AutoVideomaker's. None
// when it is off or no provider makes videos.
func videomaker() (string, bool) {
	st := settings.Shared()
	if st.VideoGen == "off" {
		return "", false
	}
	if v := st.VideoGen; v != "" && VideomakerMissingOf(v) == "" {
		return v, true
	}
	m := AutoVideomaker()
	return m, m != ""
}

// Videomaker is the model a request that names none makes its video with
// (videomaker), as provider/model: "" when it is off or none can.
func Videomaker() string {
	m, _ := videomaker()
	return m
}

// VideomakerMissing is the model Settings › Models › Images › Video generation
// names when magpie can't make videos with it any more, so that
// AutoVideomaker's makes them in its place, as DrawerMissing is Image
// generation's. "" when none is named, it is off, or it resolves.
func VideomakerMissing() string { return VideomakerMissingOf(settings.Shared().VideoGen) }

// VideomakerMissingOf is v, a Video generation pick, when magpie can't
// make videos with it: its provider is gone, off or decide-only, or no
// longer has it among its Videomakers (a custom provider's model the user
// no longer marks a video model, #1399). A routing group resolves while
// one of its members makes videos.
func VideomakerMissingOf(v string) string {
	if v == "" || v == "off" {
		return ""
	}
	if provider.IsGroupRef(v) {
		if _, _, ok := mediaGroupFirst(v, provider.KindVideo); ok {
			return ""
		}
		return v
	}
	id, model, _ := strings.Cut(v, "/")
	p, err := provider.Find(id)
	if err != nil || !p.On() || p.DecideOnly() {
		return v
	}
	if slices.ContainsFunc(Videomakers(*p), func(m catalog.Model) bool { return m.ID == model }) {
		return ""
	}
	return v
}

// AutoVideomaker is the model a request that names none makes its video
// with: the first model of the first provider that makes any. "" when none
// can. A MiniMax API key's H3 comes after every other: it is paid by the
// second from the key's balance, and a key set up for chat would
// otherwise take videos a subscription made before. A WorkBuddy plan's
// are never picked, as its images aren't (AutoDrawer): each costs the
// plan's credits.
func AutoVideomaker() string {
	// the provider the pick is held to makes them while it can (heldPick,
	// auto_picks.go): one added later doesn't take it over
	held := heldPick(slotVideo)
	m := autoVideomaker(held)
	settlePick(slotVideo, held, held != "" && providerOfRef(m) == held, providerOfRef(m))
	return m
}

func autoVideomaker(held string) string {
	if held != "" {
		if p, err := provider.Find(held); err == nil && p.On() && !p.DecideOnly() && !media.FilmsWorkBuddy(*p) {
			if ms := autoVideomakers(*p); len(ms) > 0 {
				return p.ID + "/" + ms[0].ID
			}
		}
	}
	paid := ""
	for _, p := range provider.All() {
		if !p.On() || p.DecideOnly() || media.FilmsWorkBuddy(p) {
			// a WorkBuddy plan's videos cost its credits: it makes them
			// only with its model picked or named, as it draws
			continue
		}
		if ms := autoVideomakers(p); len(ms) > 0 {
			if media.MiniMax.Key(p) {
				if paid == "" {
					paid = p.ID + "/" + ms[0].ID
				}
				continue
			}
			return p.ID + "/" + ms[0].ID
		}
	}
	return paid
}

// autoVideomakers are p's OfferedVideomakers Automatic may pick: none
// another magpie said its own Automatic never picks (a WorkBuddy plan's
// there).
func autoVideomakers(p provider.Provider) []catalog.Model {
	ms := OfferedVideomakers(p)
	if !slices.ContainsFunc(ms, func(m catalog.Model) bool { return m.PickedOnly }) {
		return ms
	}
	return slices.DeleteFunc(slices.Clone(ms), func(m catalog.Model) bool { return m.PickedOnly })
}

// bareVideomaker is the provider that makes videos with model named without
// its provider: grok-imagine-video, as the vendor names it, not only
// grok/grok-imagine-video.
func bareVideomaker(name string) (provider.Provider, string, bool) {
	if strings.Contains(name, "/") {
		return provider.Provider{}, "", false
	}
	for _, p := range provider.All() {
		if !p.On() || p.DecideOnly() {
			continue
		}
		for _, m := range Videomakers(p) {
			if m.ID == name {
				return p, name, true
			}
		}
	}
	// any grok-imagine-video*, as videosCreate takes with the provider
	// named: the vendor's newer ones work before magpie lists them (#1857)
	for _, p := range provider.All() {
		if p.On() && !p.DecideOnly() && media.DrawsGrok(p) && strings.HasPrefix(name, videogen.GrokFamily) {
			return p, name, true
		}
	}
	return provider.Provider{}, "", false
}

// filmingRead are the fields of a videos request magpie reads itself.
var filmingRead = []string{"model", "prompt", "seconds", "size", "input_reference", "last_frame", "reference_images", "reference_images[]"}

// readFilming reads a videos request: JSON, or the multipart form OpenAI's
// takes, the image to start from its input_reference.
func readFilming(r *http.Request) (videogen.Filming, error) {
	var f videogen.Filming
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct == "multipart/form-data" {
		if err := r.ParseMultipartForm(64 << 20); err != nil {
			return f, err
		}
		m := r.MultipartForm
		get := func(k string) string {
			if v := m.Value[k]; len(v) > 0 {
				return strings.TrimSpace(v[0])
			}
			return ""
		}
		f.Model, f.Prompt, f.Seconds, f.Size, f.Form = get("model"), get("prompt"), get("seconds"), get("size"), true
		for k := range m.Value {
			if !slices.Contains(filmingRead, k) {
				if f.Extra == nil {
					f.Extra = map[string]any{}
				}
				f.Extra[k] = get(k)
			}
		}
		if fhs := m.File["input_reference"]; len(fhs) > 0 {
			pic, err := readPart(fhs[0])
			if err != nil {
				return f, err
			}
			f.Start = &pic
		}
		if fhs := m.File["last_frame"]; len(fhs) > 0 {
			pic, err := readPart(fhs[0])
			if err != nil {
				return f, err
			}
			f.End = &pic
		}
		for _, k := range []string{"reference_images", "reference_images[]"} {
			for _, fh := range m.File[k] {
				pic, err := readPart(fh)
				if err != nil {
					return f, err
				}
				f.References = append(f.References, pic)
			}
		}
	} else {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return f, err
		}
		var in struct {
			Model           string          `json:"model"`
			Prompt          string          `json:"prompt"`
			Seconds         json.RawMessage `json:"seconds"`
			Size            string          `json:"size"`
			InputReference  json.RawMessage `json:"input_reference"`
			LastFrame       json.RawMessage `json:"last_frame"`
			ReferenceImages json.RawMessage `json:"reference_images"`
		}
		if err := json.Unmarshal(body, &in); err != nil {
			return f, fmt.Errorf("the request isn't JSON: %v", err)
		}
		f = videogen.Filming{Model: in.Model, Prompt: in.Prompt, Size: in.Size, Seconds: strings.Trim(strings.TrimSpace(string(in.Seconds)), `"`)}
		var all map[string]any
		json.Unmarshal(body, &all)
		for k, v := range all {
			if !slices.Contains(filmingRead, k) {
				if f.Extra == nil {
					f.Extra = map[string]any{}
				}
				f.Extra[k] = v
			}
		}
		if f.Seconds == "null" {
			f.Seconds = ""
		}
		if srcs := imageSources(in.InputReference); len(srcs) > 0 {
			pic, err := filmPictureOf(srcs[0])
			if err != nil {
				return f, err
			}
			f.Start = &pic
		}
		if srcs := imageSources(in.LastFrame); len(srcs) > 0 {
			pic, err := filmPictureOf(srcs[0])
			if err != nil {
				return f, err
			}
			f.End = &pic
		}
		for _, src := range imageSources(in.ReferenceImages) {
			pic, err := filmPictureOf(src)
			if err != nil {
				return f, err
			}
			f.References = append(f.References, pic)
		}
	}
	f.Model = strings.TrimSpace(f.Model)
	// a video made from an image, or from content of Ark's own, may be
	// asked with no prompt (Ark's image-to-video takes none): whether
	// the vendor making it may is startVideo's to say
	if strings.TrimSpace(f.Prompt) == "" && f.Start == nil && f.End == nil && len(f.References) == 0 && !f.HasContent() {
		return f, errors.New("say what to film in prompt")
	}
	// -1 is Ark's "the model picks the length" (Seedance 2.0 and 2.5);
	// startVideo turns it away for any other vendor
	if f.Seconds == "-1" {
		return f, nil
	}
	if f.Seconds != "" {
		n, err := videogen.ParseSeconds(f.Seconds)
		if err != nil {
			return f, err
		}
		f.Seconds = strconv.Itoa(n)
	}
	return f, nil
}

// filmPictureOf is pictureOf, and an asset:// of Ark's asset library too
// (a video's images may be one), kept as it is.
func filmPictureOf(src string) (media.Picture, error) {
	if src = strings.TrimSpace(src); strings.HasPrefix(src, "asset://") {
		return media.Picture{URL: src}, nil
	}
	return pictureOf(src)
}

// idPart is what a provider id or a vendor's request id is made of; an id
// is put in a URL, so nothing that would change its path gets through.
var idPart = lazyre.New(`^[A-Za-z0-9_-]+$`)

// parseVideoID is the provider, vendor id, start and signer of a video's id.
func parseVideoID(id string) (providerID, vendorID string, started time.Time, by string, ok bool) {
	rest, found := strings.CutPrefix(id, "video_")
	if !found {
		return
	}
	parts := strings.Split(rest, ".")
	if len(parts) != 4 || !idPart.MatchString(parts[0]) || !idPart.MatchString(parts[1]) || !idPart.MatchString(parts[3]) {
		return
	}
	sec, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return
	}
	return parts[0], parts[1], time.Unix(sec, 0), parts[3], true
}

// arkOwnFields are an Ark task's fields that a video of OpenAI's shape
// has its own of, which it isn't given Ark's in place of.
var arkOwnFields = []string{"id", "object", "model", "status", "progress", "created_at", "updated_at", "error", "prompt", "size", "seconds"}

// videoObject is a video as OpenAI's API gives it.
func videoObject(id, model string, started time.Time, st videogen.State, f videogen.Filming) map[string]any {
	status, progress := "queued", 0
	switch st.Status {
	case "done", "succeeded":
		status, progress = "completed", 100
	case "running":
		status, progress = "in_progress", st.Progress
	case "failed", "expired", "cancelled":
		status, progress = "failed", st.Progress
	default:
		if st.Progress > 0 {
			status, progress = "in_progress", st.Progress
		}
	}
	obj := map[string]any{"id": id, "object": "video", "created_at": started.Unix(), "status": status, "progress": progress, "model": model}
	if f.Prompt != "" {
		obj["prompt"] = f.Prompt
	}
	if f.Size != "" {
		obj["size"] = f.Size
	}
	switch {
	case st.Video.Duration > 0:
		obj["seconds"] = strconv.FormatFloat(st.Video.Duration, 'f', -1, 64)
	case st.Duration > 0:
		obj["seconds"] = strconv.FormatFloat(st.Duration, 'f', -1, 64)
	case f.Seconds != "":
		obj["seconds"] = f.Seconds
	}
	// an Ark task's own fields: content (video_url, and last_frame_url
	// when return_last_frame asked for it), usage, resolution, ratio,
	// duration or frames, framespersecond, seed, generate_audio, draft,
	// tools, output_format and the rest (axelburks on Discord)
	for k, v := range st.Ark {
		if !slices.Contains(arkOwnFields, k) {
			obj[k] = v
		}
	}
	if status == "failed" {
		code, msg := st.Error.Code, st.Error.Message
		switch {
		case st.Status == "expired" && st.Ark != nil:
			// Ark's expired is a task that ran out of time unfinished
			// (execution_expires_after, 48 hours unless the request set it)
			code, msg = "expired", "the task timed out: Volcengine Ark ended it unfinished once its execution_expires_after had passed"
		case st.Status == "expired":
			code, msg = "expired", "the vendor no longer keeps this video"
		case st.Status == "cancelled":
			code, msg = "cancelled", "the video was cancelled"
		}
		if msg == "" {
			msg = "the video failed"
		}
		obj["error"] = map[string]string{"code": code, "message": msg}
	}
	return obj
}

// videoAPIOf is the videos API p makes its videos at, nil when it makes
// none here: a WorkBuddy plan's, whose models the gateway reads from the
// account's config, else a vendor's (videogen.APIOf).
func videoAPIOf(p provider.Provider) *videogen.API {
	if media.FilmsWorkBuddy(p) {
		a := wbVideos
		return &a
	}
	return videogen.APIOf(p)
}

// videoMaker is the provider a video's id names, when it makes videos,
// on the key or account it is asked after on, and the videos API it is
// asked at (videoAPIOf).
func videoMaker(id string) (p provider.Provider, api *videogen.API, vendorID string, started time.Time, err error) {
	pid, vendorID, started, by, ok := parseVideoID(id)
	if !ok {
		return p, nil, "", started, fmt.Errorf("%q isn't the id of a video magpie is making", id)
	}
	found, ferr := provider.Find(pid)
	if ferr == nil {
		api = videoAPIOf(*found)
	}
	if api == nil {
		return p, nil, "", started, fmt.Errorf("no provider %q makes videos here", pid)
	}
	if !api.Keyed {
		// the account signed in now started it, or it is asked after on
		// another
		if videogen.Signer(*found) != by {
			return p, nil, "", started, fmt.Errorf("this video was started with another %s account than the one signed in now: sign back in to it to get the video", found.Name)
		}
		return *found, api, vendorID, started, nil
	}
	// the vendor keeps it for the key or account that started it: asked on that one
	q, ok := markedKey(*found, by)
	if !ok {
		what := "a key of " + found.Name
		if media.FilmsWorkBuddy(*found) {
			what = "a " + found.Name + " account"
			return p, nil, "", started, fmt.Errorf("this video was started with %s that is no longer signed in or on: turn it back on to get the video", what)
		}
		return p, nil, "", started, fmt.Errorf("this video was started with %s that is no longer on: turn it back on to get the video", what)
	}
	return q, api, vendorID, started, nil
}

// asOurs is another magpie's video object with this magpie's id for it and
// name for its model.
func asOurs(b []byte, p provider.Provider, id string) (map[string]any, error) {
	var obj map[string]any
	if err := json.Unmarshal(b, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("%s's answer isn't a video's: %v", p.Name, err)
	}
	obj["id"] = id
	if m, _ := obj["model"].(string); m != "" {
		obj["model"] = p.ID + "/" + m
	}
	return obj, nil
}

// remoteVideoURL is where another magpie, or a provider's OpenAI-shaped
// videos API, answers for a video, with suffix ("" or "/content").
func remoteVideoURL(p provider.Provider, vendorID, suffix string) string {
	return videogen.Base(p) + "/videos/" + url.PathEscape(videogen.TheirID(vendorID)) + suffix
}

// videosCreate starts a video and answers with its id.
func (s *Server) videosCreate(w http.ResponseWriter, r *http.Request) {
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
	f, err := readFilming(r)
	if err != nil {
		writeError(w, provider.Chat, 400, err.Error())
		return
	}
	who := callerOf(r)
	call := Call{Time: start, From: provider.Chat, Agent: who.agent, Via: who.via, Model: f.Model, headers: headerLogOf(r.Context())}
	usage.Saw(agentOf(r))
	fail := func(code int, msg string) {
		call.Status, call.Error, call.Millis = code, msg, time.Since(start).Milliseconds()
		writeError(w, provider.Chat, code, msg)
		s.record(call)
	}
	named := f.Model != "" // a gateway key's models hold one the caller names (#882)
	if f.Model == "" {
		m, ok := videomaker()
		if !ok {
			fail(400, "no model to make videos with: sign in to a Grok subscription or set up a provider that makes videos (a MiniMax API key makes them with MiniMax-H3), and leave Video generation on in Extensions → MCP → Built-in tools, or name one")
			return
		}
		f.Model, call.Model = m, m
	}
	p, model, ok := mediaGroupFirst(f.Model, provider.KindVideo)
	if !ok {
		p, model, ok = provider.Resolve(f.Model)
	}
	if !ok {
		p, model, ok = bareVideomaker(f.Model)
	}
	if !ok {
		if off, isOff := provider.SwitchedOff(f.Model); isOff && nameTold(r, f.Model) {
			fail(404, switchedOff(off, f.Model))
			return
		}
		fail(404, fmt.Sprintf("magpie knows no model %q to make videos with", f.Model))
		return
	}
	g, ms, isGroup := mediaMembers(f.Model, provider.KindVideo)
	if !isGroup {
		g, ms, isGroup = groupToMake(f.Model, p, model, func(ref string) (provider.Group, []provider.Member, bool) {
			return mediaMembers(ref, provider.KindVideo)
		})
	}
	if isGroup {
		r = heldByGroup(r, g) // held to the group's accounts, if it is
	}
	keyWho, keyHeld := keyHolds(r)
	if named && (isGroup && !groupGiven(r, keyWho, keyHeld, g, ms) || keyHeld && !isGroup && !modelAllowed(keyWho, p, model)) {
		// a group's limit spent is its image (video) members', which a
		// chat's FindGroup leaves out (provider.MakesOnly)
		if isGroup && !groupBarred(keyWho, g) {
			fail(keyGroupRefusal(w, keyWho, f.Model, ms))
			return
		}
		fail(keyModelRefusal(w, keyWho, f.Model))
		return
	}
	if msg, off := modelOff(p, model, f.Model); off { // disabled by the user (#1867)
		fail(403, msg)
		return
	}
	// the models to start the video on, the next asked while one fails: a
	// routing group's members in its routing's order, as a drawing's
	// (#2005), else the one
	tries := []provider.Member{{Provider: p, Model: model}}
	if isGroup {
		var paused []provider.Paused
		if ms, paused = provider.PausedOut(g.Live(), ms, ruleAgentOf(r), "", ruleClock()); len(ms) == 0 && len(paused) > 0 {
			fail(503, pausedError(f.Model, paused))
			return
		}
		var keeps map[string]bool
		if keyHeld {
			keeps = groupKeeps(keyWho, g, ms)
		}
		t := s.drawingTries(keyRouted(access.Caller(r.Context()), g), ms, keeps, servesKind(provider.KindVideo))
		if len(t) == 0 && keeps != nil {
			fail(keyGroupRefusal(w, keyWho, f.Model, ms))
			return
		}
		if len(t) > 0 {
			tries = t
		}
	}
	call.To = provider.Chat
	prompt := f.Prompt
	var hits, extra maskHits
	// masked unless every model it may start on is a provider the user
	// set to go unmasked (unmaskedMembers), as a chat's is
	if !unmaskedMembers(tries) {
		var unmask func()
		w, f.Prompt, unmask, hits, err = redactedPromptHits(r.Context(), w, f.Prompt)
		defer unmask()
		// the fields passed on as they came are masked as the prompt is: a
		// negative_prompt is the user's text all the same
		if err == nil {
			err = maskStrings(r.Context(), f.Extra, &extra)
		}
		if err != nil { // fails closed
			fail(maskStatus(err), err.Error())
			return
		}
	}
	n := extra.n
	hits.add(extra)
	sent := f.Prompt
	if b, e := json.Marshal(f.Extra); e == nil && extra.n > 0 {
		sent += " " + string(b)
	}
	// the record names the member that had it last (noteMaskedUntil)
	// the Routing page lists it as it does a chat, each member asked a
	// try of its one route (sideRoute); its polls and download are the
	// same video, and add none
	var grp *GroupRef
	if isGroup {
		grp = groupRef(g, ms)
	}
	side := s.beginSide(r, start, call.Model, p.ID, grp)
	masked, noted := noteMaskedUntil(r, "video", hits, sent, side.id(), cmp.Or(call.Provider, p.ID), call.Model)
	noteRulesAlone(r, hits)
	side.masked(masked)
	defer func() { noted(call.Provider, model) }()
	if n > 0 && f.Prompt == prompt { // the prompt's mask wraps w already
		var done func()
		w, done = restoring(w)
		defer done()
	}
	ctx, cancel := imagegen.DrawWithin(r.Context(), videoTimeout())
	defer cancel()
	var (
		v       videoStart
		code    int
		skipped []string
	)
	var heard heardHeaders
	for i, m := range tries {
		model = m.Model
		at := time.Now()
		heard.put(nil)
		tryCtx := withReplySink(ctx, m.Provider.ID, heard.put)
		v, code, err = s.startVideo(tryCtx, memberOn(r, g, m), m.Provider, m.Model, f)
		p, call.Provider = v.p, v.p.ID
		side.tryAt(candidateOf(v.p, m.Model), at)(code, err)
		// a group's next member is asked as a chat's would be: while this
		// one can't make videos, its vendor fails, is out of quota or
		// doesn't serve the model; a refusal of the request is the request's
		if err == nil || ctx.Err() != nil || i+1 == len(tries) || !v.unfit && !retryable(code, []byte(err.Error())) {
			break
		}
		skipped = append(skipped, m.Provider.ID+"/"+m.Model+": "+err.Error())
	}
	heard.into(w.Header())
	call.Fallback = strings.Join(skipped, "; ")
	if err != nil && !v.asked {
		// turned away before any vendor was asked: nothing was spent
		msg := err.Error()
		if len(skipped) > 0 {
			msg += " (tried first: " + call.Fallback + ")"
		}
		side.end(p, model, code, errors.New(msg), ir.Usage{}, "", nil)
		fail(code, msg)
		return
	}
	b, field := v.answer, v.field
	call.Millis, call.Status = time.Since(start).Milliseconds(), code
	var started map[string]any
	theirs := ""
	if err == nil {
		json.Unmarshal(b, &started)
		if theirs, _ = started[field].(string); theirs == "" {
			code, err = 502, fmt.Errorf("%s started no video: its answer had no %s", p.Name, field)
			call.Status = code
		}
	}
	var cost *float64
	if err == nil && code >= 200 && code < 300 {
		cost = mediaCost(p, model, model, "", start, videoMediaUse(model, f))
	}
	providerKeyID, providerKeyName := "", ""
	if p.Account == nil && p.Key != "" {
		providerKeyID, providerKeyName = provider.KeyID(p.Key), p.KeyName
	}
	side.end(p, model, call.Status, err, ir.Usage{}, "", cost)
	appendUsage(r, usage.Record{RouteID: side.id(), Operation: "generate_content", Time: start, Agent: call.Agent, Via: call.Via, Provider: p.ID, Host: p.Where(), Model: model, Requested: call.Model, ProviderKeyID: providerKeyID, ProviderKeyName: providerKeyName, ProviderAccount: accountOf(p),
		OwnCost: cost, Millis: call.Millis, Status: call.Status, Session: sessionOf(r.Header)})
	if err != nil {
		call.Error = err.Error()
		s.record(call)
		msg := err.Error()
		if len(skipped) > 0 {
			msg += " (tried first: " + call.Fallback + ")"
		}
		writeError(w, provider.Chat, code, msg)
		return
	}
	s.record(call)
	// magpie's id for it, which says where it is asked after
	ours := v.api.IDOf(p, theirs, start)
	keepVideoModel(ours, model)
	if v.api.Passes {
		// another magpie's answer, or a relay's OpenAI-shaped one, as it came
		obj, _ := asOurs(b, p, ours)
		if _, ok := obj["model"]; !ok && !p.IsRemoteMagpie() {
			obj["model"] = p.ID + "/" + model
		}
		writeJSON(w, 200, obj)
		return
	}
	writeJSON(w, 200, videoObject(ours, p.ID+"/"+model, start, videogen.State{}, f))
}

// videoStart is how starting a video on one model went: the key or
// account it went out on, and where and how its answer is read.
type videoStart struct {
	p      provider.Provider
	api    *videogen.API // the videos API it started at
	answer []byte
	field  string // the answer's field naming the vendor's video
	asked  bool   // a vendor was asked: what it answered is recorded
	unfit  bool   // the model makes no videos: none was asked
}

// startVideo starts f's video on p's model: at another magpie's videos
// API, a provider's OpenAI-shaped one, Volcengine's tasks or Grok's. A
// failure before any vendor is asked (the model makes no videos, a key may
// use none of the provider's keys) has asked unset.
func (s *Server) startVideo(ctx context.Context, r *http.Request, p provider.Provider, model string, f videogen.Filming) (videoStart, int, error) {
	// the headers the user gave the video model
	ctx = provider.WithModel(ctx, p.ID, model)
	v := videoStart{p: p}
	api := videoAPIOf(p)
	if api == nil || !api.Makes(p, model) {
		v.unfit = true
		return v, 400, unfitVideo(p, model)
	}
	v.api = api
	if msg := f.ArkOnly(); msg != "" && !api.ArkFields {
		return v, 400, errors.New(msg)
	}
	// the key or account it starts on, and the provider's others to hand
	// it to while one doesn't serve the model
	var keys []candidate
	switch {
	case api.Pick == videogen.PickKeys && (!api.KeysIfListed || videogen.FilmsCustom(p, model)):
		// on the first key a chat for the model would go to (#1657), never
		// one whose own list of models leaves it out, nor one the calling
		// key may not use (#905)
		cs, code, msg := s.onKeys(r, p, model, f.Model)
		if code != 0 {
			return v, code, errors.New(msg)
		}
		p, keys = cs[0].p, cs[1:]
	case api.Pick == videogen.PickAccounts:
		// on the plan's accounts as it draws (drawingAccounts): an
		// account's own list of chat models never names its video models
		if p.Account != nil || p.Key != "" {
			cs, code, _, msg := s.drawingAccounts(r, p, model, f.Model)
			if code != 0 {
				return v, code, errors.New(msg)
			}
			p, keys = cs[0].p, cs[1:]
		}
	case !p.IsRemoteMagpie() && p.PlansMixed():
		// keys on plans of their own (KeyAccount.Plan): a key whose plan
		// makes the model, the Agent Plan's Seedance on the Agent Plan's
		// key, never a pay-as-you-go key beside it
		cs, code, msg := s.onKeys(r, p, model, f.Model)
		if code != 0 {
			return v, code, errors.New(msg)
		}
		p = cs[0].p
	default:
		if keyWho, held := accountHolds(r); held {
			// held to some accounts (#905): a key the calling key may use,
			// of those in use, or none, refused
			var ok bool
			if p, ok = allowedKey(keyWho, p, model); !ok {
				return v, 403, errors.New(keyAccountsError(keyWho, f.Model))
			}
		}
	}
	v.p = p
	if api.Run != nil {
		id, err := api.Run(ctx, s.media(), p, model, f)
		if err != nil {
			return v, 400, err
		}
		v.field, v.asked = "id", true
		v.answer, _ = json.Marshal(map[string]string{"id": id})
		return v, 200, nil
	}
	req, err := api.Start(ctx, s.media(), p, model, f)
	if errors.Is(err, videogen.ErrUnfit) {
		v.unfit = true
		return v, 400, unfitVideo(p, model)
	}
	if err != nil {
		var vf videogen.Fail
		if errors.As(err, &vf) {
			return v, vf.Code, vf.Err
		}
		return v, 400, err
	}
	v.field, v.asked = req.Field, true
	// a key that doesn't serve the model, as any vendor or this one says
	lacks := func(code int, b []byte, err error) bool {
		return keyLacksModel(code, err) || api.Lacks != nil && api.Lacks(code, b, err)
	}
	heardReply(ctx, p, nil)
	b, code, err := s.sendWith(ctx, p, http.MethodPost, req.At, "application/json", req.Body, true, req.Header)
	// a key answering that it doesn't serve the model hands it to the next
	// (#1657), as a drawing does; the id names the key that started it
	for ; err != nil && len(keys) > 0 && ctx.Err() == nil && lacks(code, b, err); keys = keys[1:] {
		p = keys[0].p
		heardReply(ctx, p, nil)
		b, code, err = s.sendWith(ctx, p, http.MethodPost, req.At, "application/json", req.Body, true, req.Header)
	}
	if api.Accept != nil {
		b, code, err = api.Accept(p, model, b, code, err)
	}
	v.p, v.answer = p, b
	return v, code, err
}

// videoAsker is p on a key or account the calling key may use, to ask
// after a video (#905), as starting one is held: a video at the
// OpenAI-shaped videos API of a provider set up with a base URL, or at an
// Ark key's tasks, on the key that started it, which the calling key must
// be allowed; any other on the
// first key or account it may use, as videosCreate picks. What the calling
// key is told when it may use none, else "".
func videoAsker(r *http.Request, p provider.Provider, api *videogen.API) (provider.Provider, string) {
	who, held := accountHolds(r)
	if !held {
		return p, ""
	}
	if api.Keyed {
		// asked on the key or account that started it, which the calling
		// key must be allowed
		if p.Key == "" && p.Account == nil || accountAllowed(who, candidate{p: p}) {
			return p, ""
		}
		return p, keyAccountsError(who, p.ID)
	}
	q, ok := allowedKey(who, p, "")
	if !ok {
		return p, keyAccountsError(who, p.ID)
	}
	return q, ""
}

// videoModelHeld is what the calling key is told when its models hold it
// from a video of p's model (#882), as they hold it from starting one: ""
// when they don't. A video whose model the vendor doesn't say is held.
func videoModelHeld(r *http.Request, p provider.Provider, model string) string {
	who, held := keyHolds(r)
	if !held || model != "" && modelAllowed(who, p, model) {
		return ""
	}
	if model == "" {
		return fmt.Sprintf("The gateway key %q may not ask after this video: %s didn't say which model makes it.", who.KeyName, p.Name)
	}
	return keyModelError(who, p.ID+"/"+model)
}

// openAIVideo is how a video at an OpenAI-shaped videos API (another
// magpie's, a provider's) is going, with this magpie's id for it, and the
// model making it as that API names it.
func (s *Server) openAIVideo(ctx context.Context, p provider.Provider, vendorID, id string) (map[string]any, string, int, error) {
	b, code, err := s.sendAs(ctx, p, http.MethodGet, remoteVideoURL(p, vendorID, ""), "", nil, true)
	if err != nil {
		return nil, "", code, err
	}
	obj, err := asOurs(b, p, id)
	if err != nil {
		return nil, "", 502, err
	}
	model, _ := obj["model"].(string)
	return obj, strings.TrimPrefix(model, p.ID+"/"), 200, nil
}

// videosGet answers how a video is going.
func (s *Server) videosGet(w http.ResponseWriter, r *http.Request) {
	// A later poll can echo the prompt masked when the video was created.
	w, done := restoring(w)
	defer done()
	id := r.PathValue("id")
	p, api, vendorID, started, err := videoMaker(id)
	if err != nil {
		writeError(w, provider.Chat, 404, err.Error())
		return
	}
	p, held := videoAsker(r, p, api)
	if held != "" {
		writeError(w, provider.Chat, 403, held)
		return
	}
	if wait := s.videoHolds.held(id, time.Now()); wait > 0 {
		// the vendor asked to wait, and isn't asked again before
		retryAfterOn(w, wait)
		writeError(w, provider.Chat, http.StatusTooManyRequests, fmt.Sprintf("%s asked to wait before this video is asked after again; it is still being made: ask again in %d s", p.Name, waitSeconds(wait)))
		return
	}
	ctx, cancel := imagegen.DrawWithin(r.Context(), videoTimeout())
	defer cancel()
	// asked after through the proxy its model's start went through
	ctx = provider.WithModel(ctx, p.ID, videoModelOf(id))
	var heard heardHeaders
	var said time.Duration
	ctx = withWaitSink(withReplySink(ctx, p.ID, heard.put), &said)
	failed := func(code int, err error) {
		if imagegen.Busy(code, said) {
			// a busy vendor hasn't failed the video (WorkBuddy's 429)
			wait := s.videoHolds.busy(id, said, time.Now())
			retryAfterOn(w, wait)
			writeError(w, provider.Chat, http.StatusTooManyRequests, fmt.Sprintf("%s; the video is still being made: ask again in %d s", err, waitSeconds(wait)))
			return
		}
		writeError(w, provider.Chat, code, err.Error())
	}
	if api.Passes {
		obj, model, code, err := s.openAIVideo(ctx, p, vendorID, id)
		heard.into(w.Header())
		if err != nil {
			failed(code, err)
			return
		}
		s.videoHolds.answered(id)
		if held := videoModelHeld(r, p, model); held != "" {
			writeError(w, provider.Chat, 403, held)
			return
		}
		writeJSON(w, 200, obj)
		return
	}
	st, code, err := api.Status(ctx, s.media(), p, api.VendorIDOf(vendorID))
	heard.into(w.Header())
	if err != nil {
		failed(code, err)
		return
	}
	s.videoHolds.answered(id)
	model := cmp.Or(st.Model, videoModelOf(id), api.Model)
	if held := videoModelHeld(r, p, model); held != "" {
		writeError(w, provider.Chat, 403, held)
		return
	}
	writeJSON(w, 200, videoObject(id, p.ID+"/"+model, started, st, videogen.Filming{}))
}

// videosContent sends the video's bytes once it is made.
func (s *Server) videosContent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, api, vendorID, _, err := videoMaker(id)
	if err != nil {
		writeError(w, provider.Chat, 404, err.Error())
		return
	}
	p, held := videoAsker(r, p, api)
	if held != "" {
		writeError(w, provider.Chat, 403, held)
		return
	}
	ctx, cancel := imagegen.DrawWithin(r.Context(), videoTimeout())
	defer cancel()
	// its bytes fetched through the proxy its model's start went through
	ctx = provider.WithModel(ctx, p.ID, videoModelOf(id))
	var heard heardHeaders
	ctx = withReplySink(ctx, p.ID, heard.put)
	if api.Passes {
		if _, models := keyHolds(r); models {
			// the bytes say no model: the video's own answer does
			_, model, code, err := s.openAIVideo(ctx, p, vendorID, id)
			if err != nil {
				heard.into(w.Header())
				writeError(w, provider.Chat, code, err.Error())
				return
			}
			if held := videoModelHeld(r, p, model); held != "" {
				heard.into(w.Header())
				writeError(w, provider.Chat, 403, held)
				return
			}
		}
		s.videoBytesAt(ctx, w, p, remoteVideoURL(p, vendorID, "/content"))
		return
	}
	their := api.VendorIDOf(vendorID)
	st, code, err := api.Status(ctx, s.media(), p, their)
	heard.into(w.Header())
	if err != nil {
		writeError(w, provider.Chat, code, err.Error())
		return
	}
	if held := videoModelHeld(r, p, cmp.Or(st.Model, videoModelOf(id), api.Model)); held != "" {
		writeError(w, provider.Chat, 403, held)
		return
	}
	if st.Status != "done" && st.Status != "succeeded" {
		obj := videoObject(id, "", time.Time{}, st, videogen.Filming{})
		msg := fmt.Sprintf("the video isn't ready: it is %v", obj["status"])
		if e, ok := obj["error"].(map[string]string); ok {
			msg += ": " + e["message"]
		}
		writeError(w, provider.Chat, 409, msg)
		return
	}
	if api.Content != nil {
		// at the vendor's own API, asked as its other requests are
		s.videoBytesAt(ctx, w, p, api.Content(p, their, st))
		return
	}
	if len(st.Data) > 0 {
		// the bytes came in its answer (Vertex AI's Veo)
		w.Header().Set("Content-Type", cmp.Or(st.Mime, "video/mp4"))
		w.Header().Set("Content-Length", strconv.Itoa(len(st.Data)))
		w.WriteHeader(200)
		w.Write(st.Data)
		return
	}
	if st.Video.URL == "" {
		st.Video.URL = st.Content.VideoURL
	}
	if st.Video.URL == "" {
		writeError(w, provider.Chat, 502, p.Name+" made the video but gave no URL for it")
		return
	}
	req, err := http.NewRequestWithContext(p.Via(provider.WithModel(ctx, p.ID, cmp.Or(videoModelOf(id), st.Model))), http.MethodGet, st.Video.URL, nil)
	if err != nil {
		writeError(w, provider.Chat, 502, err.Error())
		return
	}
	// the URL is in the vendor's answer, so it is fetched as one a caller
	// names is: public addresses, or the vendor's own host (vendorClient)
	res, err := vendorClient(p).Do(req)
	if err != nil {
		writeError(w, provider.Chat, 502, fmt.Sprintf("the video couldn't be fetched: %v", err))
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		writeError(w, provider.Chat, 502, fmt.Sprintf("the video couldn't be fetched: %d %s", res.StatusCode, http.StatusText(res.StatusCode)))
		return
	}
	body := bufio.NewReaderSize(res.Body, 512)
	head, _ := body.Peek(12)
	w.Header().Set("Content-Type", videoType(head, res.Header.Get("Content-Type"), st.Ark))
	if res.ContentLength > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(res.ContentLength, 10))
	}
	w.WriteHeader(200)
	io.Copy(w, io.LimitReader(body, maxVideoBytes))
}

// videoType is the media type of a video whose bytes begin with head:
// QuickTime's when its ftyp box names the "qt  " brand (Seedance 2.5's
// output_format "mov", axelburks on Discord), whatever the vendor's host
// said; else the video type the host said, or the task's output_format;
// else MP4, which every vendor makes by default.
func videoType(head []byte, said string, ark map[string]any) string {
	if len(head) >= 12 && string(head[4:8]) == "ftyp" && string(head[8:12]) == "qt  " {
		return "video/quicktime"
	}
	if mt, _, err := mime.ParseMediaType(said); err == nil && strings.HasPrefix(mt, "video/") {
		return mt
	}
	if f, _ := ark["output_format"].(string); strings.EqualFold(f, "mov") {
		return "video/quicktime"
	}
	return "video/mp4"
}

// videoBytesAt passes on the bytes of a video at at, one of the vendor's
// own URLs, asked as its other requests are (signed): another magpie's,
// an OpenAI-shaped videos API's /content, OpenRouter's; or what it says of
// one it hasn't made.
func (s *Server) videoBytesAt(ctx context.Context, w http.ResponseWriter, p provider.Provider, at string) {
	ctx = p.Via(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		writeError(w, provider.Chat, 502, err.Error())
		return
	}
	// magpie's, or the agent's own where the provider passes it on (#1851)
	stampUA(ctx, p, req.Header)
	if p.IsRemoteMagpie() {
		// vendors are told no caller
		req.Header.Set("User-Agent", "magpie/"+Version)
		passOnCaller(ctx, req)
		passOnUA(req, callerUA(ctx))
		if err := passOnHold(ctx, req, p); err != nil {
			writeError(w, provider.Chat, http.StatusForbidden, err.Error())
			return
		}
	}
	if err := p.Sign(ctx, req, provider.Chat, nil); err != nil {
		writeError(w, provider.Chat, 502, err.Error())
		return
	}
	res, err := p.Do(s.client, req)
	if err != nil {
		writeError(w, provider.Chat, 502, fmt.Sprintf("the video couldn't be fetched: %v", err))
		return
	}
	defer res.Body.Close()
	passReplyHeaders(w.Header(), p, res)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		said, ok := provider.Unsaid(b)
		if !ok {
			said = imagegen.VendorMessage(b)
		}
		writeError(w, provider.Chat, res.StatusCode, media.NameOnce(p, said))
		return
	}
	w.Header().Set("Content-Type", cmp.Or(res.Header.Get("Content-Type"), "video/mp4"))
	if res.ContentLength > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(res.ContentLength, 10))
	}
	w.WriteHeader(200)
	io.Copy(w, io.LimitReader(res.Body, maxVideoBytes))
}

// maskStrings masks every string in v (a decoded JSON value) in place as a
// prompt is masked, adding what it swapped to h; an error when it can't
// (fail closed).
func maskStrings(ctx context.Context, v any, h *maskHits) error {
	one := func(str string) (string, error) {
		_, m, got, err := maskTextHits(ctx, str)
		h.add(got)
		return m, err
	}
	var err error
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if str, ok := e.(string); ok {
				x[k], err = one(str)
			} else {
				err = maskStrings(ctx, e, h)
			}
			if err != nil {
				return err
			}
		}
	case []any:
		for i, e := range x {
			if str, ok := e.(string); ok {
				x[i], err = one(str)
			} else {
				err = maskStrings(ctx, e, h)
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// unfitVideo is why p can't make model's videos: what magpie makes them with
func unfitVideo(p provider.Provider, model string) error {
	return fmt.Errorf(`%s/%s can't make videos: magpie makes videos with a Grok subscription's or an xAI API key's grok-imagine-video, Volcengine Agent Plan's or an Ark key's Seedance models, a MiniMax API key's H3 and Hailuo models, Alibaba's Wan, HappyHorse and HappyWan models (Token Plan or pay-as-you-go), Zhipu's and Z.ai's CogVideoX and Vidu, SiliconFlow's Wan, Together AI's video models, Vertex AI's Veo, a Gemini API key's Gemini Omni, a WorkBuddy plan's video models its config lists (%s), the video models OpenRouter and AIHubMix list, another magpie's, and a provider's models its own model list marks "kind": "video" or that you mark a Video model (right-click the model in the provider's editor: Makes…)`, p.ID, model, wbVideoNames(wbVideomakers(p)))
}
