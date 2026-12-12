package gateway

import (
	"encoding/json"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
)

// stringOrText reads a JSON value that is either a string or an array of
// {type:"text", text} blocks (Anthropic's system, tool results…).
func stringOrText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if fastjson.Decode(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ToolName string `json:"tool_name"`
	}
	if fastjson.Decode(raw, &blocks) == nil {
		var b strings.Builder
		for _, x := range blocks {
			switch x.Type {
			case "text", "input_text", "output_text":
				b.WriteString(x.Text)
			case "tool_reference":
				// Claude Code's ToolSearch loads a deferred tool by naming
				// it; every tool is already offered to a model elsewhere, so
				// it is told the tool is there, not handed an empty result
				if b.Len() > 0 {
					b.WriteString("\n")
				}
				b.WriteString(wire.ToolLoadedText(x.ToolName))
			}
		}
		return b.String()
	}
	return ""
}

// toolOutput reads a tool's result: its text, as stringOrText reads it,
// the images in it and the recordings. Anthropic's tool_result holds image
// blocks, a Responses function_call_output input_image parts and a Chat
// tool message, from clients that send them, image_url and input_audio
// parts. An image named only by a vendor's file id has nothing to carry and
// is left out. Each recording is also told of at the end of the text
// ("[attachment audio/wav]", as a Chat user's input_audio is told of to an
// upstream that can't hear it), so an upstream given the text alone knows
// the tool returned one; a Gemini upstream is given the recording too.
func toolOutput(raw json.RawMessage) (string, []ir.Part, []ir.Part) {
	text := stringOrText(raw)
	var blocks []struct {
		Type   string `json:"type"`
		Source *struct {
			MediaType string `json:"media_type"`
			Data      string `json:"data"`
			URL       string `json:"url"`
		} `json:"source"`
		ImageURL   json.RawMessage `json:"image_url"`
		Detail     string          `json:"detail"` // a Responses input_image's
		InputAudio struct {
			Data   string `json:"data"`
			Format string `json:"format"`
		} `json:"input_audio"`
	}
	if len(raw) == 0 || raw[0] != '[' || fastjson.Decode(raw, &blocks) != nil {
		return text, nil, nil
	}
	var images, audio []ir.Part
	for _, b := range blocks {
		switch b.Type {
		case "image":
			if s := b.Source; s != nil && s.Data != "" {
				images = append(images, ir.Part{Kind: ir.Image, MediaType: s.MediaType, Data: s.Data})
			} else if s != nil && s.URL != "" {
				images = append(images, ir.Part{Kind: ir.Image, URL: s.URL})
			}
		case "input_image", "image_url":
			var u string
			detail := b.Detail
			if fastjson.Decode(b.ImageURL, &u) != nil {
				var o struct {
					URL    string `json:"url"`
					Detail string `json:"detail"`
				}
				fastjson.Decode(b.ImageURL, &o)
				u, detail = o.URL, o.Detail
			}
			if u != "" {
				im := wire.ImagePart(u)
				im.Detail = detail
				images = append(images, im)
			}
		case "input_audio":
			// a tool's recording, as a Chat user's input_audio is read
			// (chatParts): left out before, so Gemini answered without
			// it (Parlevent_ on X)
			if b.InputAudio.Data != "" {
				audio = append(audio, ir.Part{Kind: ir.File, MediaType: wire.AudioType(b.InputAudio.Format), Data: b.InputAudio.Data})
			}
		}
	}
	for _, a := range audio {
		if text != "" {
			text += "\n"
		}
		text += ir.AttachmentText(a)
	}
	return text, images, audio
}
