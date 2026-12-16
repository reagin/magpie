package provider

import (
	"strings"

	"github.com/yetone/magpie/internal/provider/catalog"
)

// planOnly is the models of the plan p is at, when it is one of a preset
// that lists nothing at a region that doesn't either: its models are the
// plan's, and no list is asked for.
func (p Provider) planOnly() ([]catalog.Model, bool) {
	pr := Preset(p.Preset)
	if pr == nil || !pr.NoList || strings.TrimSpace(p.ModelsURL) != "" || p.listRegion(pr) {
		return nil, false
	}
	return p.planModels(nil), true
}

// listRegion reports whether the provider sits at one of its preset's
// regions that serves a model list although the preset as a whole has
// none (Region.Lists): Qianfan's pay as you go at the v2 root answers
// /v2/models, while the plans' /tokenplan/ endpoints answer nothing.
func (p Provider) listRegion(pr *PresetDef) bool {
	for _, r := range pr.Regions {
		if r.Lists && p.atRegion(r) {
			return true
		}
	}
	return false
}

// atRegion reports whether the provider sits at a region's endpoints,
// by path — the host may be another (a mirror, a test).
func (p Provider) atRegion(r Region) bool {
	for _, a := range []string{p.Chat, p.Responses, p.Anthropic} {
		for _, b := range []string{r.Chat, r.Responses, r.Anthropic} {
			if a != "" && b != "" && basePath(a) == basePath(b) {
				return true
			}
		}
	}
	return false
}

// regionOf is the region of pr the provider sits at, or nil: the one most
// of its endpoints are as written first, else the one most share their
// paths with (a mirror, a test). TokenHub's China and global hosts serve
// the same paths, and a GLM Coding Plan its pay as you go's messages
// endpoint: the host and the other endpoints tell them apart.
func (p Provider) regionOf(pr *PresetDef) *Region {
	var best *Region
	top := 0
	for i, r := range pr.Regions {
		n := 0
		for _, e := range [][2]string{{p.Chat, r.Chat}, {p.Responses, r.Responses}, {p.Anthropic, r.Anthropic}} {
			switch {
			case e[0] == "" || e[1] == "":
			case strings.EqualFold(e[0], e[1]):
				n += 4
			case basePath(e[0]) == basePath(e[1]):
				n++
			}
		}
		if n > top {
			best, top = &pr.Regions[i], n
		}
	}
	return best
}

// basePath is a base URL's path, without scheme or host.
func basePath(raw string) string {
	if i := strings.Index(raw, "://"); i >= 0 {
		raw = raw[i+3:]
	}
	if i := strings.IndexAny(raw, "/#?"); i >= 0 {
		return raw[i:]
	}
	return ""
}

// planModels keeps a plan's own models of a vendor's list (PresetDef.Only),
// or gives the plan's when the list has none; a plan with models but no
// Only gives them only when there is no list. Any other provider's list is
// as it came. A region with models of its own (Tencent Cloud's Token Plan,
// or one of Volcengine's plans) is a plan with those.
func (p Provider) planModels(ms []catalog.Model) []catalog.Model {
	pr := Preset(p.Preset)
	if pr == nil {
		return ms
	}
	models := pr.Models
	if r := p.regionOf(pr); r != nil && r.Models != nil {
		models = r.Models
	}
	if p.IsVertex() && p.Vertex != nil {
		models = vertexModels(p.Vertex.Location) // each location serves its own
	}
	if p.VertexExpress() {
		models = vertexExpressModels()
	}
	if pr.Only == "" && (len(models) == 0 || len(ms) > 0) {
		return ms
	}
	var out, free []catalog.Model
	for _, m := range ms {
		switch {
		case strings.HasPrefix(m.ID, pr.Only):
			out = append(out, m)
		case p.IsCline() && (m.Free || isClineFree(m.ID)):
			// Cline's free models, served apart from the plan's quota
			m.Free = true
			free = append(free, m)
		}
	}
	if len(out) == 0 {
		var images map[string]bool
		if r := p.regionOf(pr); r != nil {
			images = r.Images
		}
		for _, id := range models {
			m := catalog.Model{ID: id, Name: id}
			if v, ok := images[id]; ok {
				m.ImageInput, m.Images = &v, v
			}
			if f, ok := pr.Facts[id]; ok {
				// the vendor's docs, as its list would say it
				m.Context, m.Output = f.Context, f.Output
				if f.Images {
					v := true
					m.ImageInput, m.Images = &v, true
				}
			}
			out = append(out, m)
		}
		if p.defaultPlanCatalog() != "" {
			// A plan's own limits precede the all-provider defaults below;
			// the region's explicit image input still has the last word
			out = catalog.Decorate(out, knownCatalogModels(p.Catalogs()))
		}
	}
	if len(free) == 0 && p.IsCline() {
		// as Cline's desktop app last listed them
		for _, m := range clineFree {
			m.Free = true
			free = append(free, m)
		}
	}
	out = append(out, free...)
	for i, m := range out {
		// the vendor's window for its model, as models.dev has it
		id := strings.TrimPrefix(m.ID, pr.Only)
		if m.Free {
			id = m.ID[strings.LastIndex(m.ID, "/")+1:]
		}
		if catalog.Window(m.Context) == 0 {
			out[i].Context = catalog.ContextOf(id)
		}
		if m.Output == 0 {
			out[i].Output = catalog.OutputOf(id)
		}
	}
	return out
}

// PlanEmbeddings are the embedding models explicitly included in the preset
// region's plan. They are resolved by the embeddings API but kept out of
// agents' chat-model lists.
func (p Provider) PlanEmbeddings() []catalog.Model {
	return p.planMedia(func(r *Region) []string { return r.Embeddings }, false, false, catalog.ServesEmbedding)
}

// PlanRerankers are the rerank models the preset names, as PlanEmbeddings
// are its embedding models.
func (p Provider) PlanRerankers() []catalog.Model {
	return p.planMedia(func(r *Region) []string { return r.Rerankers }, false, false, catalog.ServesRerank)
}

// PlanSpeakers are the text-to-speech models the preset names, served on
// /v1/audio/speech.
func (p Provider) PlanSpeakers() []catalog.Model {
	return p.planMedia(func(r *Region) []string { return r.Speakers }, false, false, catalog.ServesSpeech)
}

// PlanTranscribers are the speech-to-text models included in the provider's plan.
func (p Provider) PlanTranscribers() []catalog.Model {
	if p.TranscribesCodex() && !p.ServesNone() {
		return []catalog.Model{{ID: p.ListedModelID(CodexTranscriber), Name: "Dictation", Provider: p.ID, Serves: catalog.ServesTranscription}}
	}
	return p.planMedia(func(r *Region) []string { return r.Transcribers }, false, false, catalog.ServesTranscription)
}

// PlanRetrieval are the plan's models of kind's (catalog.ServesEmbedding,
// ServesRerank, ServesSpeech or ServesTranscription), or its embedding and
// rerank models for "".
func (p Provider) PlanRetrieval(kind string) []catalog.Model {
	switch kind {
	case catalog.ServesEmbedding:
		return p.PlanEmbeddings()
	case catalog.ServesRerank:
		return p.PlanRerankers()
	case catalog.ServesSpeech:
		return p.PlanSpeakers()
	case catalog.ServesTranscription:
		return p.PlanTranscribers()
	case "":
		return append(p.PlanEmbeddings(), p.PlanRerankers()...)
	}
	return nil
}

// PlanDrawers are the image-generation models explicitly included in the
// preset region's plan. They are separate from its chat models.
func (p Provider) PlanDrawers() []catalog.Model {
	return p.planMedia(func(r *Region) []string { return r.Drawers }, true, false, "")
}

// PlanVideos are the video-generation models explicitly included in the
// preset region's plan.
func (p Provider) PlanVideos() []catalog.Model {
	return p.planMedia(func(r *Region) []string { return r.Videos }, false, true, "")
}

func (p Provider) planMedia(ids func(*Region) []string, draws, films bool, serves string) []catalog.Model {
	pr := Preset(p.Preset)
	if pr == nil {
		return nil
	}
	// a preset with no regions names its own (Voyage AI's)
	own := &Region{Embeddings: pr.Embeddings, Rerankers: pr.Rerankers, Drawers: pr.Drawers, Videos: pr.Videos,
		Speakers: pr.Speakers, Transcribers: pr.Transcribers}
	// keys on plans of their own (KeyAccount.Plan): each plan's, once
	views := []Provider{p}
	if p.plansMixed() {
		views = planViews(views)
	}
	var out []catalog.Model
	seen := map[string]bool{}
	for _, v := range views {
		r := v.regionOf(pr)
		if r == nil {
			r = own
		}
		for _, id := range ids(r) {
			if !seen[id] {
				seen[id] = true
				out = append(out, catalog.Model{ID: id, Name: id, Provider: p.ID, Draws: draws, Films: films, Serves: serves})
			}
		}
	}
	return out
}
