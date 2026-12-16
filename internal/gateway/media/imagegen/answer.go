package imagegen

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/provider"
)

// Reading a vendor's images answer, and the words it failed with.

func VendorSaid(text string) string {
	if text = strings.TrimSpace(text); text == "" {
		return ""
	}
	if len(text) > 300 {
		text = text[:300] + "…"
	}
	return ": " + text
}

// VendorMessage is the message of a vendor's error, or its body.
func VendorMessage(b []byte) string {
	var e struct {
		Error  json.RawMessage `json:"error"`
		Errors struct {
			Message string `json:"message"`
		} `json:"errors"` // ModelScope's
		Code json.RawMessage `json:"code"` // WorkBuddy's {code, msg}
		Msg  string          `json:"msg"`
	}
	if json.Unmarshal(b, &e) == nil && e.Errors.Message != "" {
		return e.Errors.Message
	}
	if json.Unmarshal(b, &e) == nil && len(e.Error) == 0 && e.Msg != "" {
		if code := strings.Trim(string(e.Code), `"`); code != "" && code != "0" && code != "null" {
			return e.Msg + " (" + code + ")"
		}
	}
	if json.Unmarshal(b, &e) == nil && len(e.Error) > 0 {
		var m struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(e.Error, &m) == nil && m.Message != "" {
			return m.Message
		}
		var s string
		if json.Unmarshal(e.Error, &s) == nil {
			return s
		}
	}
	// a web page is said for what it is, not as markup
	if said, ok := provider.WebPage(b); ok {
		return said
	}
	return string(b)
}

// ReadAnswer reads an images API's answer to url: its images, as bytes
// or the URLs the vendor keeps them at, and what they cost.
func ReadAnswer(tr Transport, p provider.Provider, url string, b []byte, code int) (Drawn, int, error) {
	type tokenDetails struct {
		Text  *int `json:"text_tokens"`
		Image *int `json:"image_tokens"`
	}
	type image struct {
		B64       string `json:"b64_json"`
		URL       string `json:"url"`
		Revised   string `json:"revised_prompt"`
		MediaType string `json:"media_type"`
	}
	var res struct {
		Data []image `json:"data"`
		// SiliconFlow's, and a relay's that passes its answer on, in
		// images: [{"url"}]
		Images       []image `json:"images"`
		OutputFormat string  `json:"output_format"`
		Usage        struct {
			Input      int           `json:"input_tokens"`
			Output     int           `json:"output_tokens"`
			Prompt     int           `json:"prompt_tokens"`
			Completion int           `json:"completion_tokens"`
			InDetails  *tokenDetails `json:"input_tokens_details"`
			OutDetails *tokenDetails `json:"output_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		return Drawn{}, 502, fmt.Errorf("%s's answer isn't an images API's: %v", p.Name, err)
	}
	input, output := res.Usage.Input, res.Usage.Output
	if input == 0 {
		input = res.Usage.Prompt
	}
	if output == 0 {
		output = res.Usage.Completion
	}
	out := Drawn{Input: input, Output: output}
	if res.Usage.InDetails != nil || res.Usage.OutDetails != nil || output > 0 {
		out.MediaTokens = make(map[string]float64)
		if d := res.Usage.InDetails; d != nil {
			if d.Text != nil {
				out.MediaTokens["text.input"] = float64(*d.Text)
			}
			if d.Image != nil {
				out.MediaTokens["image.input"] = float64(*d.Image)
			}
		}
		if d := res.Usage.OutDetails; d != nil {
			if d.Text != nil {
				out.MediaTokens["text.output"] = float64(*d.Text)
			}
			if d.Image != nil {
				out.MediaTokens["image.output"] = float64(*d.Image)
			}
		} else if output > 0 {
			out.MediaTokens["image.output"] = float64(output)
		}
	}
	for _, e := range append(res.Data, res.Images...) {
		if e.Revised != "" {
			out.Revised = e.Revised
		}
		if e.B64 != "" {
			data, err := base64.StdEncoding.DecodeString(e.B64)
			if err != nil {
				return Drawn{}, 502, fmt.Errorf("%s's image isn't base64: %v", p.Name, err)
			}
			mime := e.MediaType
			if mime == "" {
				mime = http.DetectContentType(data)
			}
			out.Images = append(out.Images, media.Picture{Mime: mime, Data: data})
		} else if e.URL != "" {
			out.Images = append(out.Images, media.Picture{URL: e.URL})
		}
	}
	if len(out.Images) == 0 {
		// an answer with no image says why, or is shown as it came
		return out, tr.StatusOf(VendorMessage(b)), fmt.Errorf("%s answered with no image%s", provider.HostOf(url), VendorSaid(VendorMessage(b)))
	}
	return out, code, nil
}

// Inline says a response_format asks for the image itself.
func Inline(format string) bool { return strings.EqualFold(format, "b64_json") }
