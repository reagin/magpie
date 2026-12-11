package catalog

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// PublicCatalogs are vendors whose /models, asked with a key, leaves out
// the image models the key can use: AIHubMix lists only its Gemini image
// models there, while gpt-image-2 and the rest draw with the same key. Its
// public catalog, by the host of the vendor's base URL, has them.
// OpenRouter's /models lists only the models that answer in text, so of
// its image models only those that chat (Nano Banana, GPT-5 Image) were
// there; FLUX, Seedream, Riverflow, Recraft, GPT Image and the rest, which
// answer with an image alone, are listed by its Image API's own
// /images/models (iwinux on Discord). They draw at its /images, as the
// gateway asks it. That list leaves out a model's variants, though:
// recraft/recraft-v4.1-flash-v2:free is listed by /models asked for image
// output alone (AllenH__ on X), which lists every model /images/models
// does as well, each row with the endpoints it is asked at.
var PublicCatalogs = map[string]string{
	"aihubmix.com":  "https://aihubmix.com/api/v1/models",
	"openrouter.ai": "https://openrouter.ai/api/v1/models?output_modalities=image",
}

// PublicDrawers are the image models the public catalog for base's host
// lists, marked as drawing; nil when there is none or it can't be read.
func PublicDrawers(ctx context.Context, base string) []Model {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return nil
	}
	at, ok := PublicCatalogs[strings.TrimPrefix(u.Hostname(), "www.")]
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "magpie")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	var list struct {
		Data []json.RawMessage `json:"data"`
	}
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	var out []Model
	for _, raw := range list.Data {
		if d, ok := openRouterDrawer(raw); ok {
			if d.ID != "" {
				out = append(out, d)
			}
			continue
		}
		var m struct {
			ID      string `json:"model_id"`
			Name    string `json:"model_name"`
			Types   string `json:"types"`
			Out     string `json:"output_modalities"`
			In      string `json:"input_modalities"`
			Release string `json:"release_date"`
		}
		if json.Unmarshal(raw, &m) != nil || m.ID == "" {
			continue
		}
		// what makes images and is asked the way magpie draws: Ideogram's
		// V_2, DESCRIBE and UPSCALE are the vendor's own tasks
		if !strings.Contains(m.Types, "image_generation") && !strings.Contains(m.Out, "image") || !DrawsID(m.ID) {
			continue
		}
		d := Model{ID: m.ID, Name: m.Name, Draws: true, Released: m.Release}
		if d.Name == "" {
			d.Name = m.ID
		}
		if slices.Contains(strings.Split(m.In, ","), "image") {
			d.Images, d.ImageInput = true, imageInputOf(true)
		}
		out = append(out, d)
	}
	return out
}

// openRouterDrawer reads a row of OpenRouter's /models?output_modalities=image
// or /images/models: {"id", "name": "Black Forest Labs: FLUX.2 Pro",
// "created": <unix seconds>, "architecture": {"input_modalities",
// "output_modalities"}, "endpoints"}. One whose output has no image isn't
// kept, nor, when its endpoints are a list (/models'), one not asked at
// /api/v1/images: openrouter/auto, a router that may answer with an image.
// ok is false for a row of another shape (AIHubMix's model_id), and a
// row of OpenRouter's that isn't kept is ok with no ID.
func openRouterDrawer(raw json.RawMessage) (Model, bool) {
	var m struct {
		ID           string  `json:"id"`
		Name         string  `json:"name"`
		Created      float64 `json:"created"`
		Architecture *struct {
			In  []string `json:"input_modalities"`
			Out []string `json:"output_modalities"`
		} `json:"architecture"`
		// /images/models' is the URL of the model's endpoints, a string
		Endpoints json.RawMessage `json:"endpoints"`
	}
	if json.Unmarshal(raw, &m) != nil || m.ID == "" || m.Architecture == nil || !slices.Contains(m.Architecture.Out, "image") {
		return Model{}, false
	}
	var at []string
	if json.Unmarshal(m.Endpoints, &at) == nil && at != nil && !slices.Contains(at, "/api/v1/images") {
		return Model{}, true
	}
	d := Model{ID: m.ID, Name: m.Name, Draws: true, OutputModalities: Kinds(m.Architecture.Out)}
	// the vendor's prefix ("Black Forest Labs: ") is the provider's to say
	if _, rest, ok := strings.Cut(d.Name, ": "); ok && rest != "" {
		d.Name = rest
	}
	if d.Name == "" {
		d.Name = m.ID
	}
	if m.Created > 0 {
		d.Released = time.Unix(int64(m.Created), 0).UTC().Format("2006-01-02")
	}
	if slices.Contains(m.Architecture.In, "image") {
		d.Images, d.ImageInput = true, imageInputOf(true)
	}
	return d, true
}

// WithDrawers adds the drawers not already in ms.
func WithDrawers(ms, drawers []Model) []Model {
	for _, d := range drawers {
		if !slices.ContainsFunc(ms, func(m Model) bool { return m.ID == d.ID }) {
			ms = append(ms, d)
		}
	}
	return ms
}

func imageInputOf(b bool) *bool { return &b }

// PublicVideoCatalogs are vendors whose video models are listed apart from
// /models, by the host of the vendor's base URL: OpenRouter's /models never
// lists them, its videos API's own /videos/models does (OpenRouter's Video
// Generation guide), so its editor had no Video models row at all;
// AIHubMix's public model list does, asked for its video models.
var PublicVideoCatalogs = map[string]string{
	"openrouter.ai": "https://openrouter.ai/api/v1/videos/models",
	"aihubmix.com":  "https://aihubmix.com/api/v1/models?type=video",
}

// PublicVideomakers are the video models the public video catalog for
// base's host lists, marked as making videos; nil when there is none or it
// can't be read.
func PublicVideomakers(ctx context.Context, base string) []Model {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return nil
	}
	at, ok := PublicVideoCatalogs[strings.TrimPrefix(u.Hostname(), "www.")]
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "magpie")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	return parseVideoCatalog(b)
}

// parseVideoCatalog reads a video catalog: OpenRouter's /videos/models,
// each model its id and name and its inputs as typed descriptors
// ({"type": "image"}), or AIHubMix's list, each its model_id and
// model_name, its inputs in one string ("text,image") and the day it came
// out (release_date, "2026-12-8").
func parseVideoCatalog(b []byte) []Model {
	var list struct {
		Data []struct {
			ID          string          `json:"id"`
			ModelID     string          `json:"model_id"`
			Name        string          `json:"name"`
			ModelName   string          `json:"model_name"`
			Created     float64         `json:"created"`
			ReleaseDate string          `json:"release_date"`
			In          json.RawMessage `json:"input_modalities"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	var out []Model
	for _, m := range list.Data {
		id := cmp.Or(m.ID, m.ModelID)
		if id == "" {
			continue
		}
		v := Model{ID: id, Name: cmp.Or(m.Name, m.ModelName), Films: true, OutputModalities: []string{"video"}}
		// the vendor's prefix ("Google: ") is the provider's to say, as a drawer's
		if _, rest, ok := strings.Cut(v.Name, ": "); ok && rest != "" {
			v.Name = rest
		}
		if v.Name == "" {
			v.Name = id
		}
		if m.Created > 0 {
			v.Released = time.Unix(int64(m.Created), 0).UTC().Format("2006-01-02")
		} else if t, err := time.Parse("2006-1-2", strings.TrimSpace(m.ReleaseDate)); err == nil {
			v.Released = t.Format("2006-01-02")
		}
		v.InputModalities = Kinds(videoInputs(m.In))
		out = append(out, v)
	}
	return out
}

// videoInputs are the input kinds a video catalog gives a model, as typed
// descriptors, strings, or one comma-separated string.
func videoInputs(raw json.RawMessage) []string {
	var typed []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &typed) == nil {
		var ins []string
		for _, in := range typed {
			ins = append(ins, in.Type)
		}
		return ins
	}
	var ins []string
	if json.Unmarshal(raw, &ins) == nil {
		return ins
	}
	var joined string
	if json.Unmarshal(raw, &joined) == nil {
		for in := range strings.SplitSeq(joined, ",") {
			if in = strings.TrimSpace(in); in != "" {
				ins = append(ins, in)
			}
		}
	}
	return ins
}

// WithVideomakers is ms with a video catalog's models (PublicVideomakers):
// one ms lists already, to talk to, is marked as making videos too
// (FilmsToo) and stays; the rest are added.
func WithVideomakers(ms, vids []Model) []Model {
	for _, v := range vids {
		if i := slices.IndexFunc(ms, func(m Model) bool { return m.ID == v.ID }); i >= 0 {
			if !ms[i].Films {
				ms[i].FilmsToo = true
			}
			continue
		}
		ms = append(ms, v)
	}
	return ms
}
