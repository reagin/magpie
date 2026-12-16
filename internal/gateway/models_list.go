package gateway

import (
	"cmp"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
)

// cindyLevels are the levels Cindy is offered of a model with levels
// efforts: all of them but Codex's Ultra. Cindy's picker offers the
// levels this list gives (parseModelsListResponse) and hands the one
// picked to the Codex it runs, whose catalog for a provider's model is
// Codex's own entry or, for one Codex doesn't know, an entry with no
// levels (catalogWithModels, nativeCodexFallbackModel). Codex sends Ultra
// as the multi-agent effort, max or the highest level of that entry, and
// medium where it has none (ModelInfo::resolve_reasoning_effort), so
// gpt-6.2-astra, which Codex knows from 0.171 and Cindy's runs 0.166 of,
// went out at medium when Ultra was picked (Zanghaihuase6m on X). Max is
// still offered, which is what the gateway sends for Ultra (ir.FitEffort).
func cindyLevels(efforts []string) []string {
	if !slices.Contains(efforts, "ultra") {
		return efforts
	}
	return slices.DeleteFunc(slices.Clone(efforts), func(e string) bool { return e == "ultra" })
}

func modelObject(e provider.Entry) map[string]any {
	type reasoningLevel struct {
		Effort string `json:"effort"`
	}
	levels := make([]reasoningLevel, 0, len(e.Efforts))
	for _, effort := range e.Efforts {
		levels = append(levels, reasoningLevel{Effort: effort})
	}
	// the same levels as plain names, [] when there are none: clients of
	// the Catwalk schema (Crush and kin) read this flat array to know which
	// reasoning efforts a model takes, and drop the effort from requests to
	// a model that names none (#2576). The objects stay for the readers the
	// list already has (catalog.levelsOf reads either)
	flat := append(make([]string, 0, len(e.Efforts)), e.Efforts...)
	m := map[string]any{"id": e.ID, "object": "model", "type": "model", "created": 0, "created_at": "2025-01-01T00:00:00Z",
		"owned_by": e.Provider.ID, "display_name": e.PlainName(), "reasoning": e.Thinks(), "supported_reasoning_levels": levels,
		"reasoning_levels": flat}
	// the window, as the names clients read it by: a group's context
	// (magpie group set … context=) included
	if e.Context > 0 {
		m["context_window"], m["context_length"], m["max_input_tokens"] = e.Context, e.Context, e.Context
		// the most it may be raised to, when its vendor takes more than
		// that window at a higher price (Copilot's gpt-6.2-sol: 272K,
		// 1.05M): another magpie that has this one as its provider keeps
		// it as its own model's MaxContext, so its user can raise the
		// window there too (#7296)
		if e.MaxContext > e.Context {
			m["max_context_window"] = e.MaxContext
		}
	}
	// the reply limit, kept within that window as agents are told it
	// (#1438)
	if out := e.PublishedOutput(); out > 0 {
		m["max_output_tokens"] = out
	}
	// for another magpie that has this one as its provider (remote-magpie):
	// the APIs a request for the model goes on as it is, so it sends each
	// one on an API of these rather than having it translated twice, and
	// whether it takes images
	if native := provider.NativeEndpoints(e); len(native) > 0 {
		m["native_endpoints"] = native
	}
	// what it takes and gives: every kind its source listed, audio, video
	// and pdf too, not image alone (#1595)
	if in, out := e.Modalities(); in != nil || out != nil {
		mod := map[string]any{}
		if in != nil {
			mod["input"] = in
		}
		if out != nil {
			mod["output"] = out
		}
		m["modalities"] = mod
	}
	return m
}

// toolsTold says, in an OpenAI-compatible list, that a chat model takes
// tools, by the names clients read it under: models.dev's tool_call
// (beside its reasoning, which modelObject gives) and OpenRouter's
// supported_parameters, whose "tools" Cline, Kilo and kin read before they
// offer a model their tools. Without either, a client that matches what a
// model can do by its id (psikent on Discord: an SSH client) found none
// for a routing group, whose id is the user's own name, and wouldn't hand
// it a tool. Every chat model magpie lists takes tools — the gateway reads
// one written as text back as a call (textcalls.go) — so a group, all of
// whose members do, says so as well. The decision models and Claude
// Desktop's and Claude Science's lists, shaped for their own readers, are
// left as they were.
func toolsTold(m map[string]any, e provider.Entry) {
	m["tool_call"] = true
	params := []string{"tools", "tool_choice"}
	if e.Thinks() {
		params = append(params, "reasoning")
	}
	m["supported_parameters"] = params
}

// ratesTold adds the credits a model spends of its subscription, as the
// vendor or its plugin states them (Entry.Rate, RateWas, Free) and magpie's
// own pickers show them (rateTag): rate, the rate before a discount as
// rateWas (0 for none), and free. A model with none stated gets none of the
// three, so a client never reads "0" as free (#8433, chenwulue: Claude Code's
// /model list had no discount where magpie's picker showed hy4flash 0.03×).
func ratesTold(m map[string]any, e provider.Entry) {
	if e.Free || e.Rate > 0 || e.RateWas > 0 {
		m["rate"], m["rateWas"], m["free"] = e.Rate, e.RateWas, e.Free
	}
}

// modelRows builds a chat model's row of /v1/models as every client is
// told it: modelObject, the tools it takes (toolsTold), the credits it
// spends of its subscription (ratesTold), the tiers Codex here is offered
// on it, its price for a caller told prices, and its label. listModels
// and AccountsPath's ?models=full both build their rows here, so a plugin
// reading a model from either reads the same fields.
type modelRows struct {
	tiers   map[string][]any
	priceOf func(provider.Entry) (catalog.Price, bool)
	// prices: magpie_price as well, for another magpie that asks
	// (PricesHeader)
	prices bool
}

// newModelRows is modelRows for r's caller over shown, the entries listed:
// the tiers read once for the list, and the settings, groups and
// providers a price is read from once too (EntryPricer). Prices are told
// only to this computer and to one this magpie is shared with by a gateway
// key, as they are the user's own settings.
func newModelRows(r *http.Request, shown []provider.Entry) modelRows {
	told := local(r) || sharedWith(r)
	rs := modelRows{tiers: codexTiersFor(agentOf(r), shown), prices: told && r.Header.Get(provider.PricesHeader) != ""}
	if told {
		rs.priceOf = provider.EntryPricer(settings.Shared(), provider.GroupFinder())
	}
	return rs
}

// row is e's row, label its name as the agents' lists here call it
// (LabelsFor): with its provider's after it unless the user wants it
// plain, so two providers' models of one name are told apart.
func (rs modelRows) row(e provider.Entry, label string) map[string]any {
	m := modelObject(e)
	toolsTold(m, e)
	ratesTold(m, e)
	if ts := rs.tiers[e.ID]; len(ts) > 0 {
		m["service_tiers"] = ts
	}
	if rs.priceOf != nil {
		if pr, ok := rs.priceOf(e); ok {
			m["pricing"] = catalog.OpenRouterPricing(pr)
			if rs.prices {
				m["magpie_price"] = pr
			}
		}
	}
	m["magpie_label"] = label
	return m
}

// pricedModelObject is modelObject with the model's pricing, as the list
// gives it, for the callers the list tells it to.
func pricedModelObject(r *http.Request, e provider.Entry) map[string]any {
	m := modelObject(e)
	toolsTold(m, e)
	ratesTold(m, e)
	if local(r) || sharedWith(r) {
		if pr, ok := provider.EntryPriceIn(settings.Shared(), provider.GroupFinder(), e); ok {
			m["pricing"] = catalog.OpenRouterPricing(pr)
		}
	}
	return m
}

// cursorLocalModel adds what Cursor Private Inference reads of a model
// (#299): api_types, the APIs it may ask it on — those the model is relayed
// on as it is, so a Claude served on Anthropic Messages is asked there and
// keeps its thinking; any, for one translated anyway — and capabilities,
// its window, output and whether it takes images, without which it falls
// back to Chat and limits of its own.
//
// Its picker (cursor-agent-exec, 3.23.12) keeps a row's capabilities only
// when they say it streams, calls tools and writes text (supports_tool_use,
// supports_streaming, output_modalities); without them it shows the model
// with no Reasoning control (mamba on Discord). Which levels it offers it
// decides itself, from the id after its last "/" (claude-opus-4-7, gpt-5.5,
// gemini-*, which needs supports_reasoning), and it sends a Claude's level
// only on Anthropic Messages, so a Claude any API would do is asked there.
func cursorLocalModel(m map[string]any, e provider.Entry) {
	names := map[string]string{"/v1/chat/completions": "chat_completions", "/v1/responses": "responses", "/v1/messages": "anthropic_messages"}
	types := []string{}
	for _, p := range provider.NativeEndpoints(e) {
		types = append(types, names[p])
	}
	if len(types) == 0 {
		types = []string{"chat_completions", "responses", "anthropic_messages"}
	}
	bare := strings.ToLower(e.ID[strings.LastIndex(e.ID, "/")+1:])
	if strings.HasPrefix(bare, "claude-") && slices.Contains(types, "anthropic_messages") {
		types = []string{"anthropic_messages"}
	}
	m["api_types"] = types
	c := map[string]any{"supports_tool_use": true, "supports_streaming": true, "output_modalities": []string{"text"},
		"supports_reasoning": e.Reasoning || len(e.Efforts) > 0}
	if len(e.Efforts) > 0 {
		c["reasoning_effort"] = e.Efforts
	}
	if e.Context > 0 {
		c["context_length"] = e.Context
	}
	if out := e.PublishedOutput(); out > 0 {
		c["max_output_tokens"] = out
	}
	if e.Images {
		c["supports_vision"] = true
	} else if e.ImageInput != nil {
		c["supports_vision"] = false
	}
	m["capabilities"] = c
}

// mediaNamer names an image, video or retrieval model's row for r: its
// display_name and magpie_label, name and "name · provider", or with
// Model IDs as names for the caller (#8645) its provider/model id for
// both, unless the user named it (provider.ShownName). Another magpie is
// told the names, as its own user's switch names the models there.
func mediaNamer(r *http.Request) func(ref, name, pname string) (string, string) {
	set := settings.Shared()
	if r.Header.Get(provider.DrawersHeader) != "" || r.Header.Get(provider.VideomakersHeader) != "" ||
		r.Header.Get(provider.ServingHeader) != "" || provider.SuffixModeFor(agentOf(r)) != provider.SuffixID {
		return func(_, name, pname string) (string, string) { return name, name + " · " + pname }
	}
	set.IDNames = true // the caller's own mode, not every agent's
	return func(ref, name, _ string) (string, string) {
		n := provider.ShownName(set, ref, name)
		return n, n
	}
}

// drawerObjects are the image models magpie draws with, as another magpie
// asks for them in its list (provider.DrawersHeader): "kind": "image",
// which an agent's list never has, so it takes none for a model to chat
// with. A gateway key held to some models is told of those alone, as its
// chat list is: models it names that an account it may use serves (#2579).
//
// "output_modalities" restates the private "kind"/"modalities" pair in the
// field OpenAI-compatible clients read to tell a runner from a chat model,
// so their image pickers see these models without a hand-written list. It
// never names text: a row that advertises text output is a chat model to
// those readers.
func drawerObjects(r *http.Request) []map[string]any {
	who, held := keyListHolds(r)
	named := mediaNamer(r)
	var out []map[string]any
	for _, p := range provider.All() {
		if !p.On() || p.DecideOnly() {
			continue
		}
		// less those unticked in its editor, as Settings › Models › Images lists them
		for _, m := range OfferedDrawers(p) {
			if held && (!modelAllowed(who, p, m.ID) || !accountServes(who, p, m.ID)) {
				continue
			}
			name, label := named(p.ID+"/"+m.ID, cmp.Or(m.Name, m.ID), p.Name)
			o := map[string]any{"id": p.ID + "/" + m.ID, "object": "model", "type": "model", "kind": "image", "created": 0,
				"owned_by": p.ID, "display_name": name, "magpie_label": label,
				"output_modalities": []string{"image"},
				"modalities":        map[string]any{"input": []string{"text"}, "output": []string{"image"}},
				"magpie_via":        catalog.ViaHere(m.Via)}
			// the endpoints it is drawn through, in new-api's words, which
			// Cherry Studio's new-api provider reads its kind from
			// (listModels.ts newApiFetcher): image-generation first
			ends := []string{"image-generation"}
			if m.Images {
				o["modalities"] = map[string]any{"input": []string{"text", "image"}, "output": []string{"image"}}
				ends = append(ends, "image-edit")
			}
			o["supported_endpoint_types"] = ends
			// one Automatic never draws with here (a WorkBuddy plan's,
			// each image its credits), so another magpie's doesn't either
			if media.DrawsWorkBuddy(p) || m.PickedOnly {
				o["magpie_picked_only"] = true
			}
			out = append(out, o)
		}
	}
	return out
}

// videomakerObjects are the video models magpie makes videos with, as
// another magpie asks for them (provider.VideomakersHeader): "kind": "video",
// and "output_modalities" ["video"] as drawerObjects' rows say image (#3057).
// A gateway key held to some models or accounts is told of those alone,
// as its chat list is (#2579).
func videomakerObjects(r *http.Request) []map[string]any {
	who, held := keyListHolds(r)
	named := mediaNamer(r)
	var out []map[string]any
	for _, p := range provider.All() {
		if !p.On() || p.DecideOnly() {
			continue
		}
		for _, m := range OfferedVideomakers(p) {
			if held && (!modelAllowed(who, p, m.ID) || !accountServes(who, p, m.ID)) {
				continue
			}
			name, label := named(p.ID+"/"+m.ID, cmp.Or(m.Name, m.ID), p.Name)
			o := map[string]any{"id": p.ID + "/" + m.ID, "object": "model", "type": "model", "kind": "video", "created": 0,
				"owned_by": p.ID, "display_name": name, "magpie_label": label,
				"output_modalities":        []string{"video"},
				"modalities":               map[string]any{"input": []string{"text", "image"}, "output": []string{"video"}},
				"supported_endpoint_types": []string{"openai-video"},
				"magpie_via":               catalog.ViaHere(m.Via)}
			// as drawerObjects' rows say it
			if media.FilmsWorkBuddy(p) || m.PickedOnly {
				o["magpie_picked_only"] = true
			}
			out = append(out, o)
		}
	}
	return out
}

// retrievalObjects are the models of kind's API other than chat, images
// and video that magpie serves: embedding or rerank models on
// /v1/embeddings or /v1/rerank (RetrievalModels), text-to-speech or
// speech-to-text ones on /v1/audio/speech or /v1/audio/transcriptions
// (provider.AudioModels, those Settings › Models › Speech offers), as a
// client asks for them (?kind=embedding,rerank,speech,transcription,
// listKinds) or another magpie does (provider.ServingHeader): "kind" is
// the API's ("embedding", "rerank", "speech", "transcription"), each
// provider's by "provider/model", the id the route takes.
// supported_endpoint_types is new-api's word for the route, which Cherry
// Studio's new-api provider reads the model's kind from (listModels.ts
// ENDPOINT_TYPE_ALIASES: "embeddings", "jina-rerank"); an audio model's
// has no such word, and says none. Models disabled in magpie are left
// out, and so are those unticked in their provider's editor
// (provider.HiddenAPIModels; a request that names one is still served),
// and a gateway key held to some models or accounts is told of those
// alone, as its chat list is (#2579).
func retrievalObjects(r *http.Request, kind string) []map[string]any {
	who, held := keyListHolds(r)
	if !held {
		who = access.Identity{}
	}
	named := mediaNamer(r)
	path, ends := "/v1/embeddings", []string{"embeddings"}
	switch kind {
	case catalog.ServesRerank:
		path, ends = "/v1/rerank", []string{"jina-rerank"}
	case catalog.ServesSpeech:
		path, ends = "/v1/audio/speech", nil
	case catalog.ServesTranscription:
		path, ends = "/v1/audio/transcriptions", nil
	}
	var out []map[string]any
	for _, p := range provider.All() {
		if !p.On() || p.DecideOnly() {
			continue
		}
		var canEmbed func(string) bool
		if kind == catalog.ServesEmbedding {
			canEmbed = embeddingKeyAllows(p, who)
		}
		for _, m := range servedModels(p, kind) {
			if _, off := modelOff(p, m.ID, p.ID+"/"+m.ID); off || p.APIModelHidden(m.ID) {
				continue
			}
			if held && (!modelAllowed(who, p, m.ID) || !accountServes(who, p, m.ID)) {
				continue
			}
			if canEmbed != nil && !canEmbed(m.ID) {
				continue
			}
			name, label := named(p.ID+"/"+m.ID, cmp.Or(m.Name, m.ID), p.Name)
			o := map[string]any{"id": p.ID + "/" + m.ID, "object": "model", "type": "model", "kind": kind, "created": 0,
				"owned_by": p.ID, "display_name": name, "magpie_label": label,
				"native_endpoints": []string{path},
				"magpie_via":       catalog.ViaHere(m.Via)}
			if ends != nil {
				o["supported_endpoint_types"] = ends
			}
			if m.Context > 0 {
				o["context_window"] = m.Context
			}
			out = append(out, o)
		}
	}
	return out
}

// servedModels are p's models of kind's API as retrievalObjects lists
// them: its speech or transcription models as Settings › Models › Speech
// offers them (AudioModels: the user's own, a plugin's own list's, the
// vendor's list's and the preset's), its embedding or rerank models as
// their routes take them (RetrievalModels).
func servedModels(p provider.Provider, kind string) []catalog.Model {
	if kind != catalog.ServesSpeech && kind != catalog.ServesTranscription {
		return RetrievalModels(p, kind)
	}
	if p.ServesNone() {
		return nil
	}
	var out []catalog.Model
	for _, m := range p.AudioModels() {
		if m.Serves == kind {
			out = append(out, m)
		}
	}
	return out
}

// viaOf is the magpies e's model passes through after this one, as the
// remote magpie serving it listed them; nil for a provider's own model.
// A routing group's are those of the remote magpies' groups in it
// together: a group with a remote magpie's group in it (two magpies each
// the other's remote, each with an auto/ group of the model) reaches every
// magpie that one does (catalog's magpie_via.go). A remote's model in it
// adds nothing: the request for it ends at a provider there or beyond,
// and the peer leaves out, on its own row, one that comes back to it, so
// one such member no longer withholds the whole group from the peer
// (#8889).
func viaOf(e provider.Entry) []string {
	if e.Group == "" {
		return e.Provider.RemoteVia(e.Model)
	}
	_, ms, _ := provider.FindGroup(e.ID)
	var via []string
	for _, m := range ms {
		if !m.Provider.RemoteGroupModel(m.Model) {
			continue
		}
		for _, v := range m.Provider.RemoteVia(m.Model) {
			if !slices.Contains(via, v) {
				via = append(via, v)
			}
		}
	}
	return via
}

// catalogFor is the catalog as the agent asking is shown it.
func catalogFor(r *http.Request) []provider.Entry {
	agent := agentOf(r)
	shown, _ := provider.CatalogFor(agent)
	return keyListed(r, shown, provider.ModelOff(agent))
}

// listKinds is which of magpie's models a /v1/models call lists: its chat
// models alone, unless it names the kinds it wants in ?kind= (chat, image,
// video, embedding, rerank, speech, transcription, comma separated; all
// for every one). The others are listed only when asked for, each marked
// "kind" (drawerObjects, videomakerObjects, retrievalObjects): OpenAI's own list
// puts gpt-image and sora among its chat models with nothing to tell them
// apart, and the clients and agents that offer every id this list gives
// as a model to chat with (OpenCode's, Cherry Studio's, ZCode's pasted
// ?format=text) would offer an image or embedding model in their chat
// pickers (axelburks on Discord asked for image and video models here,
// @rfiacne on X for embedding ones). A kind it doesn't know is refused,
// not read as none.
//
// Cherry Studio is the exception: it can't ask, and it tells an image
// model from a chat one itself. Its provider of magpie (an
// OpenAI-compatible one) reads only each id, then looks the id's last
// segment up in its own model registry (provider-registry's models.json,
// by normalizeModelId), which marks gpt-image-2, dall-e-3, the
// gemini-*-image, imagen, seedream and grok-imagine models as image
// generation: those go to its Paintings page, not its chat picker
// (isNonChatModel), and its embedding and rerank models (text-embedding-3,
// bge-m3, Qwen3-Embedding, bge-reranker) to its knowledge bases. Without
// them listed, Paintings had no model of magpie's (pingqipai3 on X). So it
// is listed every kind, and so is a gateway key its owner set to be
// (access.Key.Kinds) for an app of theirs that tells them apart the same
// way.
func listKinds(r *http.Request) (k listKind, err error) {
	q, ok := r.URL.Query()["kind"]
	if !ok {
		// a list of ids pasted somewhere (?format=text) stays chat models
		// and so is a key its owner let list them (access.Key.Kinds,
		// hanzai on Discord: an app of theirs that can't ask)
		media := (cherryStudio(r) || access.Caller(r.Context()).Kinds) && r.URL.Query().Get("format") != "text"
		return listKind{chat: true, image: media, video: media, embedding: media, rerank: media}, nil
	}
	for _, v := range q {
		for kind := range strings.SplitSeq(v, ",") {
			switch strings.ToLower(strings.TrimSpace(kind)) {
			case "chat":
				k.chat = true
			case "image":
				k.image = true
			case "video":
				k.video = true
			case "embedding":
				k.embedding = true
			case "rerank":
				k.rerank = true
			case "speech":
				k.speech = true
			case "transcription":
				k.transcription = true
			case "all":
				k = listKind{chat: true, image: true, video: true, embedding: true, rerank: true, speech: true, transcription: true}
			default:
				return listKind{}, fmt.Errorf("kind %q: /v1/models lists the kinds chat, image, video, embedding, rerank, speech and transcription (or all), comma separated", kind)
			}
		}
	}
	return k, nil
}

// listKind is which kinds of model a /v1/models call lists (listKinds).
type listKind struct {
	chat, image, video, embedding, rerank, speech, transcription bool
}

// cherryStudio is a request of Cherry Studio's: with the key magpie's link
// gives it (agentOf), or a key the user typed in by hand, by its User-Agent,
// Electron's own with the app's name in it ("Mozilla/5.0 (…)
// CherryStudio/2.1.2 Chrome/… Electron/…").
func cherryStudio(r *http.Request) bool {
	return agentOf(r) == "cherrystudio" || strings.Contains(r.Header.Get("User-Agent"), "CherryStudio/")
}

func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	// Antigravity's app's catalog, each model with its window (antigravity_models.go)
	if r.URL.Query().Get("format") == AntigravityFormat {
		antigravityModels(w, r)
		return
	}
	if waitsForList(r) {
		// another magpie waiting for the list to change (models_wait.go)
		s.modelsOnceChanged(w, r)
		return
	}
	s.listModelsTagged(w, r)
}

func (s *Server) listModels(w http.ResponseWriter, r *http.Request) {
	data := []map[string]any{}
	kinds, err := listKinds(r)
	chat, images, videos := kinds.chat, kinds.image, kinds.video
	if err != nil {
		writeError(w, provider.Chat, 400, err.Error())
		return
	}
	// its chat models, unless ?kind= asks for image or video models alone
	if chat {
		shown := catalogFor(r)
		if agent := agentOf(r); agent == "claude-desktop" {
			data = desktopModels(shown, desktopKnowsMythos(r.Header.Get("User-Agent")))
			data = append(data, DesktopTierRows(shown, data)...)
		} else if agent == ScienceID {
			data = scienceModels(shown)
		} else {
			labels := provider.LabelsFor(agent, shown)
			// for another magpie: how it searches the web for each model
			magpie := r.Header.Get(provider.DrawersHeader) != ""
			searches := magpie && canSearch()
			// for another magpie, what each model costs here, so its usage
			// there is counted at the same price: told only to this computer
			// and to one this magpie is shared with by a gateway key, as the
			// prices are the user's own settings
			//
			// and to any client, OpenRouter's pricing for each model it knows
			// a price of (cleary5779 on Discord: an agent built on magpie
			// shows what a call costs), told to the same callers: the price is
			// what the Usage page counts the model at, the user's own included.
			// The settings, groups and providers are read once for the list
			// (EntryPricer), not once a model
			//
			// the tiers Codex here is offered on each model (#1234), for every
			// client: another magpie offers them to its own Codex, and Cindy
			// shows its Fast switch on a model whose tiers hold priority
			// (#1914). A model with none says nothing (modelRows)
			rs := newModelRows(r, shown)
			// each routing group's members, looked up once a list, for
			// another magpie's magpie_prefers
			var membersOf func(string) []provider.Member
			if magpie {
				find := provider.FoundOnce(provider.GroupFinder())
				membersOf = func(id string) []provider.Member { _, ms, _ := find(id); return ms }
			}
			// each model by its bare id as well, after the provider/model ids,
			// when the user asked for it (settings.BareModelIDs): a client
			// moved from another proxy asks for gpt-5.6-sol (love1sbug on X).
			// Never for another magpie, whose provider would list each twice.
			// Each row is the entry the bare id reaches, its label that one's.
			//
			// Or by its bare id alone, in place of the provider/model ids
			// it stands for, when the user asked for that
			// (settings.BareModelIDsOnly): a client of a Docker magpie
			// listed every model twice, and a gateway has no Agents page
			// to pick its models on (qQianye on X)
			rows, ids, only := slices.Clip(shown), map[int]string{}, false
			if !magpie && provider.BareModelIDs() {
				bares := provider.BareEntries(shown)
				if only = provider.BareOnly(); only {
					at, bare := provider.OnlyBare(shown, bares)
					was := labels
					rows, labels = make([]provider.Entry, len(at)), make([]string, len(at))
					// Cindy files a row under the maker its id names
					// (wH in its app: the part before the slash, else
					// deepseek-*, gpt-* …, else a nameless 对话), so a
					// routing group listed by a bare id, basic or the
					// deepseek-v4-pro of auto/deepseek-v4-pro, sat among
					// one maker's models and no row read as a group
					// (jnetuuuuu on X). There it keeps the id it is
					// routed by, group/basic or auto/deepseek-v4-pro,
					// which a request reaches the group by too, and
					// still stands for the rows the bare id stood for
					keepGroups := agent == "cindy"
					for i, j := range at {
						rows[i], labels[i] = shown[j], was[j]
						if bare[i] != "" && !(keepGroups && shown[j].Group != "") {
							ids[i] = bare[i]
						}
					}
				} else {
					labels = slices.Clip(labels)
					for _, b := range bares {
						ids[len(rows)] = b.ID
						rows = append(rows, shown[b.Of])
						labels = append(labels, labels[b.Of])
					}
				}
			}
			// for Claude Code's Gateway Model Discovery: an id it keeps
			// (claude_discovery.go)
			discovers, who := !magpie && claudeCodeDiscovers(r), access.Caller(r.Context())
			// with Model IDs as names for the caller (its own mode, or
			// every agent's), display_name is the id its label is, as
			// magpie's own window names the model (#8645, imty42); with
			// the provider before the names, that label, so a client's
			// picker sorting by name keeps each provider's together
			// (Sinian__ on X). Not for another magpie: its user's switch
			// names the models there
			mode := provider.SuffixModeFor(agent)
			labelled := !magpie && (mode == provider.SuffixID || mode == provider.SuffixFirst)
			// Cursor's runtime picks each model's API and limits from
			// these fields (cursorLocalModel), Grok Build's agent host
			// on its own key too (#8838)
			cursorRuntime := cursorUA(r.Header.Get("User-Agent"))
			for i, e := range rows {
				if agent == "cindy" {
					e.Efforts = cindyLevels(e.Efforts)
				}
				m := rs.row(e, labels[i])
				id, bare := ids[i]
				if bare {
					m["id"] = id
				}
				if discovers {
					// with bare ids alone, a bare row is the model's only one
					if m["id"] = claudeCodeListed(who, e, m["id"].(string), bare && !only); m["id"] == "" {
						continue
					}
				}
				if magpie {
					if how := webSearchOf(e, searches); how != "" {
						m["web_search"] = how
					}
					// the magpies it goes through, this one last, so a
					// magpie that is this one's remote too doesn't take
					// back its own models (catalog's magpie_via.go)
					m["magpie_via"] = catalog.ViaHere(viaOf(e))
					// the provider serving it, the first in a chain of
					// magpies, for one that names its models by it
					// (provider.UpstreamNames, lcc580 on X)
					m["magpie_by"] = e.ServedBy()
					// the logo of the server on the user's computer that
					// runs it (Ollama's), so that magpie draws its models
					// apart from this one's others (maohy915 on X)
					if lg := e.LocalServer(); lg != "" {
						m["magpie_local"] = lg
					}
					// the API it is best asked on here, which
					// native_endpoints' order doesn't say: that magpie's
					// agents are wired to it (OoopsHh on X)
					if pe := provider.PreferredEndpoint(e, membersOf); pe != "" {
						m["magpie_prefers"] = pe
					}
					// a routing group's members' providers, as this
					// magpie's quota cards go by, for one that shows the
					// cards of the models it is ticked for (huige545 on
					// X: a group ticked there showed none of its Codex)
					if cards, ok := provider.GroupCards(e, membersOf); ok {
						m["magpie_cards"] = cards
					}
				}
				// for DeepSeek Harness: the same name as its name. Its
				// Models page's model discovery (llm-pi-ai's readListing)
				// names a row by name, then display_name, and display_name
				// is the name alone, so two providers' models of one name
				// read the same there, Kimi-K3.1-Pro of WorkBuddy and of
				// Qoder CN (LeiWang_2000 on X), where the route magpie
				// writes for it names them as its list does (dshKindConfig)
				if isDshAgent(agent) {
					m["name"] = labels[i]
				}
				// for Cindy: the same name as its display_name, which its
				// model discovery (parseModelsListResponse) names a row by
				// before name, so magpie's GLM-5.3-Flash of three providers
				// read three times the same in its picker (cdredfox on X);
				// for Dim alpha: its built-in Magpie provider's list
				// (provider.refresh) names each model by display_name,
				// which its Models page and search show, so two
				// providers' DeepSeek read the same there (T_t__biu on X);
				// and for Claude Code's discovery, whose /model names a row
				// by display_name alone
				if agent == "cindy" || agent == "dim" || discovers || labelled {
					m["display_name"] = labels[i]
				}
				if agent == "cursor-local" || cursorRuntime {
					cursorLocalModel(m, e)
				}
				data = append(data, m)
			}
		}
	}
	if images || r.Header.Get(provider.DrawersHeader) != "" {
		data = append(data, drawerObjects(r)...)
	}
	if videos || r.Header.Get(provider.VideomakersHeader) != "" {
		data = append(data, videomakerObjects(r)...)
	}
	// another magpie asks for the models of every other API at once
	// (provider.ServingHeader), so its Remote magpie provider has them for
	// those routes and their pickers, as it has the image and video ones
	serving := r.Header.Get(provider.ServingHeader) != ""
	if kinds.embedding || serving {
		data = append(data, retrievalObjects(r, catalog.ServesEmbedding)...)
	}
	if kinds.rerank || serving {
		data = append(data, retrievalObjects(r, catalog.ServesRerank)...)
	}
	if kinds.speech || serving {
		data = append(data, retrievalObjects(r, catalog.ServesSpeech)...)
	}
	if kinds.transcription || serving {
		data = append(data, retrievalObjects(r, catalog.ServesTranscription)...)
	}
	if r.Header.Get(provider.DecidersHeader) != "" {
		// the decision models its own pickers offer: of a provider with
		// picks (OpenRouter's twenty-odd), the picked ones, so another
		// magpie lists what its Gateway page shows (GokoShiki on Discord)
		deciders := keyAllowed(r, provider.OfferedDeciders(nil))
		for i := range deciders {
			deciders[i].Name = cmp.Or(deciders[i].Name, deciders[i].Model)
		}
		labels := provider.LabelsFor(agentOf(r), deciders)
		for i, e := range deciders {
			m := modelObject(e)
			m["kind"], m["magpie_label"] = "decision", labels[i]
			m["native_endpoints"] = []string{"/v1/systemone"}
			m["magpie_via"] = catalog.ViaHere(viaOf(e))
			m["magpie_by"] = e.ServedBy()
			data = append(data, m)
		}
	}
	// a caller the gateway is shared with is told each in the fields
	// clients read alone (models_told.go)
	toldModels(r, data...)
	// the names the calling key gives models, where the models were
	aliasNames(r, data)
	// ?format=text: the ids one a line, to paste into a client that takes
	// its models typed by hand, one a line, and asks no list of its own
	// (ZCode's custom provider), from a browser on another computer with
	// the gateway key as ?key=
	if r.URL.Query().Get("format") == "text" {
		var b strings.Builder
		for _, m := range data {
			fmt.Fprintln(&b, m["id"])
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, b.String())
		return
	}
	out := map[string]any{"object": "list", "data": data, "has_more": false}
	if len(data) > 0 {
		out["first_id"], out["last_id"] = data[0]["id"], data[len(data)-1]["id"]
	}
	writeJSON(w, 200, out)
}

func (s *Server) model(w http.ResponseWriter, r *http.Request) {
	id := unprefixed(r.PathValue("id"))
	// the catalog the agent asking is listed from (/v1/models): Codex's
	// own ChatGPT models a group listing alone keeps out of Catalog are
	// still in Codex's, and found here too
	shown := keyListed(r, provider.CatalogOf(agentOf(r)), nil)
	for _, e := range shown {
		if e.ID == id || e.Group != "" && provider.SameRef(e.ID, id) {
			if agentOf(r) == ScienceID {
				// by the alias it asked by, which it keeps what it reads
				// under
				o := scienceObject(e, provider.LabelsFor(ScienceID, []provider.Entry{e})[0])
				toldModels(r, o)
				writeJSON(w, 200, o)
				return
			}
			o := pricedModelObject(r, e)
			if name, ok := access.Caller(r.Context()).AliasOf(e.ID); ok {
				o["id"] = name
			}
			toldModels(r, o)
			writeJSON(w, 200, o)
			return
		}
	}
	// by its bare id, as the list gives it with that setting on
	if provider.BareModelIDs() {
		if e, ok := provider.BareEntry(shown, id); ok {
			o := pricedModelObject(r, e)
			toldModels(r, o)
			writeJSON(w, 200, o)
			return
		}
	}
	// an image, video, embedding, rerank, speech or transcription model,
	// as /v1/models?kind= lists it, of those the key may use: a client
	// that looks a model up by the id it was given found none and took
	// it for gone (hanzai on Discord)
	if o, ok := otherKindModel(r, id); ok {
		toldModels(r, o)
		writeJSON(w, 200, o)
		return
	}
	writeError(w, provider.Chat, 404, "unknown model "+id)
}

// otherKindModel is the row /v1/models?kind=all lists for id among its
// models that aren't chat models, each list already held to what the
// calling key may use.
func otherKindModel(r *http.Request, id string) (map[string]any, bool) {
	for _, list := range []func() []map[string]any{
		func() []map[string]any { return drawerObjects(r) },
		func() []map[string]any { return videomakerObjects(r) },
		func() []map[string]any { return retrievalObjects(r, catalog.ServesEmbedding) },
		func() []map[string]any { return retrievalObjects(r, catalog.ServesRerank) },
		func() []map[string]any { return retrievalObjects(r, catalog.ServesSpeech) },
		func() []map[string]any { return retrievalObjects(r, catalog.ServesTranscription) },
	} {
		for _, o := range list() {
			if o["id"] == id {
				return o, true
			}
		}
	}
	return nil, false
}
