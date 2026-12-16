package gateway

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/media/imagegen"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// drawGemini asks Gemini at Google on its own API, which answers with
// images where its OpenAI-compatible one doesn't.
func (s *Server) drawGemini(ctx context.Context, p provider.Provider, model string, d imagegen.Drawing) (imagegen.Drawn, int, error) {
	parts := []map[string]any{{"text": drawPrompt(d)}}
	for _, pic := range d.Images {
		if pic.URL != "" {
			b, mt, err := s.fetchPicture(ctx, pic.URL)
			if err != nil {
				return imagegen.Drawn{}, 400, err
			}
			pic = media.Picture{Mime: mt, Data: b}
		}
		parts = append(parts, map[string]any{"inlineData": map[string]string{"mimeType": pic.Mime, "data": base64.StdEncoding.EncodeToString(pic.Data)}})
	}
	cfg := map[string]any{"responseModalities": []string{"TEXT", "IMAGE"}}
	if c := imageConfigOf(model, d.Shape(), d.Tier); c != nil {
		cfg["imageConfig"] = c
	}
	body, _ := json.Marshal(map[string]any{"contents": []map[string]any{{"role": "user", "parts": parts}}, "generationConfig": cfg})
	base := strings.TrimSuffix(strings.TrimRight(p.Base(provider.Chat), "/"), "/openai")
	sent := provider.UpstreamName(p, model)
	url := base + "/models/" + provider.GeminiModelPath(sent) + ":generateContent"
	sign := false // AI Studio's key, in x-goog-api-key
	if _, ok := vertexGeminiDrawer(p, model); ok {
		// Vertex AI's project (or express mode's global endpoint), signed
		// as its chat is: a Google token, or the express key in
		// x-goog-api-key (#7263)
		bare := strings.TrimPrefix(strings.TrimPrefix(sent, "google/"), "models/")
		url, sign = p.Base(provider.Gemini)+provider.VertexWholePath(bare), true
	}
	out, code, err := s.eachDrawing(ctx, d.N, func(ctx context.Context) (imagegen.Drawn, int, error) {
		b, code, err := s.send(ctx, p, url, "application/json", body, sign)
		if err != nil {
			return imagegen.Drawn{}, code, err
		}
		var res struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text       string `json:"text"`
						Thought    bool   `json:"thought"`
						InlineData *struct {
							MimeType string `json:"mimeType"`
							Data     string `json:"data"`
						} `json:"inlineData"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
			Usage struct {
				Prompt     int `json:"promptTokenCount"`
				Candidates int `json:"candidatesTokenCount"`
			} `json:"usageMetadata"`
		}
		if err := json.Unmarshal(b, &res); err != nil {
			return imagegen.Drawn{}, 502, fmt.Errorf("%s's answer isn't Gemini's: %v", p.Name, err)
		}
		out := imagegen.Drawn{Input: res.Usage.Prompt, Output: res.Usage.Candidates}
		for _, c := range res.Candidates {
			for _, part := range c.Content.Parts {
				switch {
				case part.InlineData != nil && !part.Thought:
					data, err := base64.StdEncoding.DecodeString(part.InlineData.Data)
					if err != nil {
						return out, 502, fmt.Errorf("%s's image isn't base64: %v", p.Name, err)
					}
					out.Images = append(out.Images, media.Picture{Mime: part.InlineData.MimeType, Data: data})
				case part.Text != "" && !part.Thought:
					out.Text += part.Text
				}
			}
		}
		out.Text = strings.TrimSpace(out.Text)
		return out, code, nil
	})
	out.SentModel = sent
	return out, code, err
}

// pluginDrawsGemini is whether model is one p, a plugin, speaks Gemini's
// generateContent to (its npm @ai-sdk/google) and isn't an Imagen, which
// draws on :predict: such a model draws through the plugin's fetch as a
// Google sign-in's draws, on drawCodeAssist.
func pluginDrawsGemini(p provider.Provider, model string) bool {
	return p.IsPlugin() && !catalog.ImagesAPI(model) && slices.Equal(p.APIs(model), []provider.Protocol{provider.CodeAssist})
}

// drawCodeAssist asks an image model on a Google sign-in to draw, as it is
// asked to chat: on Code Assist, in the account's envelope, which asks for
// images beside text for an image model (buildCodeAssistSent); what it
// draws comes back as the pictures of its reply.
func (s *Server) drawCodeAssist(ctx context.Context, p provider.Provider, model string, d imagegen.Drawing) (imagegen.Drawn, int, error) {
	parts := []ir.Part{{Kind: ir.Text, Text: drawPrompt(d)}}
	for _, pic := range d.Images {
		if pic.URL != "" {
			b, mt, err := s.fetchPicture(ctx, pic.URL)
			if err != nil {
				return imagegen.Drawn{}, 400, err
			}
			pic = media.Picture{Mime: mt, Data: b}
		}
		parts = append(parts, ir.Part{Kind: ir.Image, MediaType: pic.Mime, Data: base64.StdEncoding.EncodeToString(pic.Data)})
	}
	req := &Request{Request: ir.Request{Messages: []ir.Message{{Role: "user", Parts: parts}}}, draws: true}
	if c := imageConfigOf(model, d.Shape(), d.Tier); c != nil {
		// the size and shape the images API asked, in the field a Gemini
		// client's own imageConfig arrives in, which buildCodeAssistSent
		// puts in generationConfig
		b, _ := json.Marshal(c)
		req.ImageConfig = b
	}
	return s.eachDrawing(ctx, d.N, func(ctx context.Context) (imagegen.Drawn, int, error) {
		// one each: the drawings are asked for at once
		ask := s.askTranslated(p, provider.CodeAssist, model, http.Header{}, http.Header{})
		events, code, msg := ask(ctx, req)
		if events == nil {
			return imagegen.Drawn{}, code, errors.New(msg)
		}
		var out imagegen.Drawn
		var failed string
		for ev := range events {
			switch ev.Kind {
			case ir.KImage:
				data, err := base64.StdEncoding.DecodeString(ev.Text)
				if err != nil {
					failed = fmt.Sprintf("%s's image isn't base64: %v", p.Name, err)
					continue
				}
				out.Images = append(out.Images, media.Picture{Mime: cmp.Or(ev.Name, "image/png"), Data: data})
			case ir.KText:
				out.Text += ev.Text
			case ir.KUsage:
				out.Input += ev.Usage.Input + ev.Usage.CacheRead
				out.Output += ev.Usage.Output
			case ir.KError:
				failed = media.NameOnce(p, ev.Text)
			}
		}
		out.Text = strings.TrimSpace(out.Text)
		if failed != "" && len(out.Images) == 0 {
			return out, saidStatus(failed), errors.New(failed)
		}
		return out, 200, nil
	})
}

// imageConfigOf is the imageConfig an images API size asks a Gemini image
// model to draw at: the ratio the size is nearest, with the imageSize
// beside it when a tier is asked, or the size asks past the model's 1K
// default, and the model takes one (imagegen.TakesSize). nil for none.
func imageConfigOf(model, size, tier string) map[string]string {
	c := map[string]string{}
	if r := imagegen.AspectOf(size); r != "" {
		c["aspectRatio"] = r
	}
	if tier == "" {
		tier = imagegen.SizeOf(size)
	}
	if tier != "" && imagegen.TakesSize(model) {
		c["imageSize"] = tier
	}
	if len(c) == 0 {
		return nil
	}
	return c
}
