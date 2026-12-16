package imagegen

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
)

// DrawOpenRouter asks OpenRouter's dedicated Images API, which accepts
// reference images as input_references rather than OpenAI's edits multipart.
func DrawOpenRouter(ctx context.Context, tr Transport, p provider.Provider, model string, d Drawing) (Drawn, int, error) {
	if d.Mask != nil {
		return Drawn{}, http.StatusBadRequest, errors.New("OpenRouter's images API does not support mask edits")
	}
	if d.Markup != nil {
		return Drawn{}, http.StatusBadRequest, errors.New("OpenRouter's images API does not support a markup layer")
	}
	body, _ := json.Marshal(OpenRouterReq(model, d))
	sent := provider.UpstreamName(p, model)
	body = fastjson.WithModel(body, sent)
	url := strings.TrimRight(p.Base(provider.Chat), "/") + "/images"
	b, code, err := tr.Send(ctx, p, http.MethodPost, url, "application/json", body, true, nil)
	if err != nil {
		return Drawn{}, code, err
	}
	out, code, err := ReadAnswer(tr, p, url, b, code)
	out.SentModel = sent
	return out, code, err
}

// OpenRouterReq is d as OpenRouter's Image API takes it.
func OpenRouterReq(model string, d Drawing) map[string]any {
	req := map[string]any{"model": model, "prompt": d.Prompt, "n": d.N}
	for k, v := range map[string]string{"quality": d.Quality, "background": d.Background, "output_format": d.Format} {
		if v != "" {
			req[k] = v
		}
	}
	OpenRouterSize(req, model, d.Shape())
	if d.Tier != "" && TakesSize(model) {
		// OpenRouter's own field for it (512 to 4K); a model that draws at
		// 1K alone is asked at its own
		req["resolution"] = d.Tier
	}
	if len(d.Images) > 0 {
		refs := make([]map[string]any, 0, len(d.Images))
		for _, pic := range d.Images {
			refs = append(refs, map[string]any{"type": "image_url", "image_url": map[string]string{"url": pic.DataURL()}})
		}
		req["input_references"] = refs
	}
	return req
}

// OpenRouterSize puts an images API size into req as OpenRouter's Image API
// takes it. Pixels ("1536x1024") go as aspect_ratio, and as resolution
// when they ask for more than 1K: no endpoint of its /images/models lists
// size among what it takes, and Sourceful's Riverflow V2 and xAI's answer
// a pixel size with 400 "does not support explicit pixel sizes. Use
// resolution and aspect_ratio instead." A ratio ("16:9") is an
// aspect_ratio, and a tier ("2K", "auto") goes as the size it is. A
// model that draws at 1K alone (takesImageSize) is sent no resolution.
func OpenRouterSize(req map[string]any, model, size string) {
	size = strings.TrimSpace(size)
	if size == "" {
		return
	}
	if strings.Contains(size, ":") {
		req["aspect_ratio"] = size
		return
	}
	r := media.AspectAmong(size, []string{"1:1", "2:3", "3:2", "3:4", "4:3", "9:16", "16:9", "21:9"})
	if r == "" {
		req["size"] = size
		return
	}
	req["aspect_ratio"] = r
	if t := SizeOf(size); t != "" && TakesSize(model) {
		req["resolution"] = t
	}
}
