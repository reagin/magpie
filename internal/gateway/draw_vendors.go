package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
)

// imagesVendor is a vendor's own images API, which magpie asks in its
// shape: whether p's model draws there, and how. drawImages asks the first
// that does, OpenAI's images API where none does.
type imagesVendor struct {
	draws func(p provider.Provider, model string) bool
	draw  func(s *Server, ctx context.Context, p provider.Provider, model string, d drawing) (drawn, int, error)
}

// imagesVendors are the vendors' images APIs magpie speaks, each in its
// own file but those here.
var imagesVendors = []imagesVendor{
	{func(p provider.Provider, _ string) bool { return isOpenRouter(p) }, (*Server).drawOpenRouterImages},
	{func(p provider.Provider, _ string) bool { return isModelScope(p) }, (*Server).drawModelScope},
	{func(p provider.Provider, _ string) bool { return media.ArkMedia(p) }, (*Server).drawArk},
	{dashScopeDraws, (*Server).drawDashScope},
	{drawsMiniMax, (*Server).drawMiniMax},
	{func(p provider.Provider, _ string) bool { return media.DrawsGrok(p) || media.XAIHost(p) }, (*Server).drawGrokImages},
	{func(p provider.Provider, _ string) bool { return media.SiliconFlowKey(p) }, (*Server).drawSiliconFlowImages},
	{func(p provider.Provider, _ string) bool { return media.TogetherKey(p) }, (*Server).drawTogetherImages},
	{func(p provider.Provider, _ string) bool { return media.ZhipuKey(p) }, (*Server).drawZhipuImages},
}

// drawGrokImages asks xAI's Imagine API to draw, a Grok subscription's or
// an xAI key's: an aspect ratio and a resolution, not a size or a
// quality; an edit as JSON, each image a URL (docs.x.ai image generation
// and editing).
func (s *Server) drawGrokImages(ctx context.Context, p provider.Provider, model string, d drawing) (drawn, int, error) {
	req := grokImagesReq(model, d)
	req["model"] = provider.UpstreamName(p, model)
	url := imagesBase(p) + "/images/generations"
	if len(d.Images) > 0 {
		var imgs []map[string]string
		for _, pic := range d.Images {
			imgs = append(imgs, map[string]string{"url": pic.DataURL(), "type": "image_url"})
		}
		req["images"] = imgs
		url = imagesBase(p) + "/images/edits"
	}
	return s.drawJSON(ctx, p, url, req)
}

// drawJSON posts req to an images API at url and reads its answer.
func (s *Server) drawJSON(ctx context.Context, p provider.Provider, url string, req map[string]any) (drawn, int, error) {
	body, _ := json.Marshal(req)
	b, code, err := s.send(ctx, p, url, "application/json", body, true)
	if err != nil {
		return drawn{}, code, err
	}
	return readImagesAnswer(p, url, b, code)
}

// withExtra is req with the drawing's fields magpie doesn't read, as they
// came, where req has none of its own: a vendor's own fields (seed,
// negative_prompt, steps…).
func withExtra(req map[string]any, d drawing, text ...string) map[string]any {
	for k, v := range d.Extra {
		if _, set := req[k]; !set {
			if d.Form {
				v = media.FormValue(k, v, text)
			}
			req[k] = v
		}
	}
	return req
}

// pixelsOf is a WIDTHxHEIGHT size's width and height; ok false for any
// other.
func pixelsOf(size string) (w, h int, ok bool) {
	a, b, found := strings.Cut(strings.ToLower(strings.TrimSpace(size)), "x")
	if !found {
		return 0, 0, false
	}
	w, err1 := strconv.Atoi(a)
	h, err2 := strconv.Atoi(b)
	return w, h, err1 == nil && err2 == nil && w > 0 && h > 0
}

// drawSiliconFlowImages asks SiliconFlow's images API to draw
// (docs.siliconflow.com images-generations): its image_size and
// batch_size in place of OpenAI's size and n, the images to edit as image,
// image2 and image3 (Qwen-Image-Edit), and its answer's images: [{"url"}],
// kept an hour.
func (s *Server) drawSiliconFlowImages(ctx context.Context, p provider.Provider, model string, d drawing) (drawn, int, error) {
	if len(d.Images) > 3 {
		return drawn{}, 400, fmt.Errorf("SiliconFlow edits at most 3 images, not %d", len(d.Images))
	}
	req := map[string]any{"model": provider.UpstreamName(p, model), "prompt": d.Prompt}
	if _, _, ok := pixelsOf(imagesAPISize(p, model, d)); ok {
		req["image_size"] = strings.ToLower(imagesAPISize(p, model, d))
	}
	if d.N > 1 {
		req["batch_size"] = d.N
	}
	for i, pic := range d.Images {
		field := "image"
		if i > 0 {
			field += strconv.Itoa(i + 1)
		}
		req[field] = pic.DataURL()
	}
	return s.drawJSON(ctx, p, media.SiliconFlowRoot(p)+"/images/generations", withExtra(req, d, "negative_prompt"))
}

// drawTogetherImages asks Together AI's images API to draw
// (docs.together.ai images): the size as width and height, an image to
// draw from as image_url (FLUX Kontext), base64 when asked for it, at
// /v1/images/generations alone: it has no edits.
func (s *Server) drawTogetherImages(ctx context.Context, p provider.Provider, model string, d drawing) (drawn, int, error) {
	if len(d.Images) > 1 {
		return drawn{}, 400, errors.New("Together AI draws from one image at most")
	}
	req := map[string]any{"model": provider.UpstreamName(p, model), "prompt": d.Prompt, "n": d.N}
	if w, h, ok := pixelsOf(imagesAPISize(p, model, d)); ok {
		req["width"], req["height"] = w, h
	}
	if len(d.Images) == 1 {
		req["image_url"] = d.Images[0].DataURL()
	}
	if inline(d.Want) {
		req["response_format"] = "base64"
	}
	return s.drawJSON(ctx, p, media.TogetherRoot(p)+"/v1/images/generations", withExtra(req, d, "negative_prompt", "output_format"))
}

// zhipuQuality is a quality as Zhipu's images API takes it: hd for
// OpenAI's high, standard for the rest; "" for the model's own.
func zhipuQuality(q string) string {
	switch strings.ToLower(q) {
	case "":
		return ""
	case "high", "hd":
		return "hd"
	}
	return "standard"
}

// drawZhipuImages asks Zhipu's or Z.ai's images API to draw (GLM-Image,
// CogView; docs.bigmodel.cn 图像生成): a size and a quality of its own,
// from text alone, at its pay-as-you-go API.
func (s *Server) drawZhipuImages(ctx context.Context, p provider.Provider, model string, d drawing) (drawn, int, error) {
	if len(d.Images) > 0 {
		return drawn{}, 400, errors.New("Zhipu's images API draws from text alone: it edits no image")
	}
	req := map[string]any{"model": provider.UpstreamName(p, model), "prompt": d.Prompt}
	if _, _, ok := pixelsOf(imagesAPISize(p, model, d)); ok {
		req["size"] = strings.ToLower(imagesAPISize(p, model, d))
	}
	if q := zhipuQuality(d.Quality); q != "" {
		req["quality"] = q
	}
	return s.drawJSON(ctx, p, media.ZhipuRoot(p)+"/images/generations", withExtra(req, d, "user_id"))
}
