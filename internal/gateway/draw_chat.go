package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yetone/magpie/internal/gateway/media/imagegen"
	"github.com/yetone/magpie/internal/provider"
)

// drawPrompt is the prompt with what an images API takes as parameters
// said in words, for a model asked in chat.
func drawPrompt(d imagegen.Drawing) string {
	var b strings.Builder
	b.WriteString(d.Prompt)
	if r := imagegen.AspectOf(d.Shape()); r != "" {
		fmt.Fprintf(&b, "\n\nAspect ratio: %s.", r)
	}
	if d.Background == "transparent" {
		b.WriteString(" Transparent background.")
	}
	return b.String()
}

// drawChat asks a chat model to answer with an image, once for each image
// asked for.
func (s *Server) drawChat(ctx context.Context, p provider.Provider, model string, d imagegen.Drawing) (imagegen.Drawn, int, error) {
	content := []map[string]any{{"type": "text", "text": drawPrompt(d)}}
	for _, pic := range d.Images {
		content = append(content, map[string]any{"type": "image_url", "image_url": map[string]string{"url": pic.DataURL()}})
	}
	sent := provider.UpstreamName(p, model)
	req := map[string]any{"model": sent, "stream": false, "modalities": []string{"image", "text"},
		"messages": []map[string]any{{"role": "user", "content": content}}}
	if c := imagegen.ChatImageConfig(model, d); c != nil {
		req["image_config"] = c
	}
	body, _ := json.Marshal(req)
	url := strings.TrimRight(p.Base(provider.Chat), "/") + "/chat/completions"
	out, code, err := s.eachDrawing(ctx, d.N, func(ctx context.Context) (imagegen.Drawn, int, error) {
		b, code, err := s.send(ctx, p, url, "application/json", p.Prepare(body), true)
		if err != nil {
			return imagegen.Drawn{}, code, err
		}
		var res struct {
			Choices []struct {
				Message struct {
					Content json.RawMessage `json:"content"`
					Images  []struct {
						ImageURL struct {
							URL string `json:"url"`
						} `json:"image_url"`
					} `json:"images"`
					// AIHubMix's Gemini: the parts as Gemini gives them
					MultiMod []struct {
						InlineData struct {
							Data     string `json:"data"`
							MimeType string `json:"mime_type"`
						} `json:"inline_data"`
					} `json:"multi_mod_content"`
				} `json:"message"`
			} `json:"choices"`
			Usage struct {
				Prompt     int `json:"prompt_tokens"`
				Completion int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(b, &res); err != nil {
			return imagegen.Drawn{}, 502, fmt.Errorf("%s's answer isn't chat completions': %v", p.Name, err)
		}
		out := imagegen.Drawn{Input: res.Usage.Prompt, Output: res.Usage.Completion}
		if len(res.Choices) == 0 {
			return out, code, nil
		}
		msg := res.Choices[0].Message
		var srcs []string
		for _, im := range msg.Images {
			srcs = append(srcs, im.ImageURL.URL)
		}
		for _, part := range msg.MultiMod {
			if in := part.InlineData; in.Data != "" {
				srcs = append(srcs, "data:"+cmp.Or(in.MimeType, "image/png")+";base64,"+in.Data)
			}
		}
		var text string
		if json.Unmarshal(msg.Content, &text) != nil {
			var parts []struct {
				Type     string          `json:"type"`
				Text     string          `json:"text"`
				ImageURL json.RawMessage `json:"image_url"`
			}
			json.Unmarshal(msg.Content, &parts)
			for _, part := range parts {
				text += part.Text
				srcs = append(srcs, imageSources(part.ImageURL)...)
			}
		}
		out.Text = strings.TrimSpace(text)
		// a model that puts the image in its text, as markdown
		if len(srcs) == 0 {
			for _, f := range strings.Split(text, "(data:image/")[1:] {
				if end := strings.IndexByte(f, ')'); end > 0 {
					srcs = append(srcs, "data:image/"+f[:end])
				}
			}
		}
		for _, src := range srcs {
			pic, err := pictureOf(src)
			if err != nil {
				return out, 502, fmt.Errorf("%s's image: %v", p.Name, err)
			}
			out.Images = append(out.Images, pic)
		}
		return out, code, nil
	})
	out.SentModel = sent
	return out, code, err
}
