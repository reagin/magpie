package wire

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

// A tool's images moved out of its output into a user turn after it.
//
// A model may see an image the user gives it and still take a tool's
// output as text alone: "Only text tool outputs are supported" on a
// screenshot a tool returned, every later turn failing the same way with
// the screenshot in its history. Such a model is sent each tool's images
// in user content after the output, where it sees them, the output saying
// in text that they follow. A relayed Chat request has the move for every
// provider (ToolImagesFollowToolMessages), a translated one to a Chat API
// too; ToolImagesAsUserTurn is the same move in the client's own API, so a
// translated request carries it to any API.

// ToolImagesAsUserTurn is body with every image a tool gave back moved out
// of the tool's output into user content after it, each tool's headed
// "[From the result of <tool> (tool call <id>):]", and the output saying
// in text that it follows. Responses and Gemini get a user turn of their
// own after each run of tool outputs; Anthropic's go at the end of the
// user message holding the tool_result blocks, as tool results come first
// there; Chat's are ToolImagesFollowToolMessages'. A body with no tool
// image, or one it can't read, comes back as it was. The body is decoded
// whole: the caller asks only for one a tool's image is known to be in.
func ToolImagesAsUserTurn(proto provider.Protocol, body []byte) []byte {
	switch proto {
	case provider.Responses:
		return responsesToolImagesOut(body)
	case provider.Anthropic:
		return anthropicToolImagesOut(body)
	case provider.Gemini:
		return geminiToolImagesOut(body)
	case provider.Chat:
		return ToolImagesFollowToolMessages(body)
	}
	return body
}

// toolImagesNote is what a tool output says in place of its n images.
func toolImagesNote(n int) string {
	if n > 1 {
		return fmt.Sprintf("[The tool returned %d images; they follow in the next message.]", n)
	}
	return "[The tool returned an image; it follows in the next message.]"
}

// toolImagesHead heads a tool's images where they are moved to.
func toolImagesHead(name, id string) string {
	of := "tool call " + id
	switch {
	case id == "" && name == "":
		of = "a tool call"
	case id == "":
		of = name
	case name != "":
		of = name + " (" + of + ")"
	}
	return "[From the result of " + of + ":]"
}

// withTurns is the request with its turns under key replaced, or body
// when it can't be written.
func withTurns(request map[string]json.RawMessage, key string, turns []json.RawMessage, body []byte) []byte {
	raw, err := fastjson.MarshalPlain(turns)
	if err != nil {
		return body
	}
	request[key] = raw
	out, err := fastjson.MarshalPlain(request)
	if err != nil {
		return body
	}
	return out
}

func responsesToolImagesOut(body []byte) []byte {
	var request map[string]json.RawMessage
	if fastjson.DecodeView(body, &request) != nil {
		return body
	}
	var items []json.RawMessage
	if fastjson.DecodeView(request["input"], &items) != nil {
		return body
	}
	names := map[string]string{}
	out := make([]json.RawMessage, 0, len(items)+1)
	var moved []json.RawMessage
	changed := false
	flush := func() {
		if len(moved) == 0 {
			return
		}
		if u, err := fastjson.MarshalPlain(map[string]any{"type": "message", "role": "user", "content": moved}); err == nil {
			out = append(out, u)
		}
		moved = nil
	}
	for _, raw := range items {
		var item map[string]json.RawMessage
		if fastjson.DecodeView(raw, &item) != nil {
			flush()
			out = append(out, raw)
			continue
		}
		var kind, call string
		fastjson.Decode(item["type"], &kind)
		fastjson.Decode(item["call_id"], &call)
		if kind == "function_call" || kind == "custom_tool_call" {
			var name string
			fastjson.Decode(item["name"], &name)
			names[call] = name
		}
		if kind != "function_call_output" && kind != "custom_tool_call_output" {
			flush()
			out = append(out, raw)
			continue
		}
		output, images, ok := responsesOutputImagesOut(item["output"])
		if !ok {
			out = append(out, raw)
			continue
		}
		item["output"] = output
		b, err := fastjson.MarshalPlain(item)
		head, herr := fastjson.MarshalPlain(map[string]string{"type": "input_text", "text": toolImagesHead(names[call], call)})
		if err != nil || herr != nil {
			out = append(out, raw)
			continue
		}
		out = append(out, b)
		moved = append(moved, head)
		moved = append(moved, images...)
		changed = true
	}
	flush()
	if !changed {
		return body
	}
	return withTurns(request, "input", out, body)
}

// responsesOutputImagesOut is a tool output list with its input_image
// parts taken out, and those parts; the output is a string when the rest
// is plain input_text. ok is false for an output with no image.
func responsesOutputImagesOut(raw json.RawMessage) (json.RawMessage, []json.RawMessage, bool) {
	var parts []json.RawMessage
	if fastjson.DecodeView(raw, &parts) != nil {
		return raw, nil, false
	}
	var kept, images []json.RawMessage
	var texts []string
	plain := true
	for _, p := range parts {
		var part map[string]json.RawMessage
		if fastjson.DecodeView(p, &part) != nil {
			kept, plain = append(kept, p), false
			continue
		}
		var kind, text string
		fastjson.Decode(part["type"], &kind)
		switch {
		case kind == "input_image":
			images = append(images, p)
			continue
		case kind == "input_text" && len(part) == 2 && fastjson.Decode(part["text"], &text) == nil:
			texts = append(texts, text)
		default:
			plain = false
		}
		kept = append(kept, p)
	}
	if len(images) == 0 {
		return raw, nil, false
	}
	note := toolImagesNote(len(images))
	if plain {
		text := strings.Join(texts, "\n")
		if strings.TrimSpace(text) != "" {
			text += "\n\n"
		}
		s, err := fastjson.MarshalPlain(text + note)
		if err != nil {
			return raw, nil, false
		}
		return s, images, true
	}
	n, err := fastjson.MarshalPlain(map[string]string{"type": "input_text", "text": note})
	if err != nil {
		return raw, nil, false
	}
	s, err := fastjson.MarshalPlain(append(kept, n))
	if err != nil {
		return raw, nil, false
	}
	return s, images, true
}

func anthropicToolImagesOut(body []byte) []byte {
	var request map[string]json.RawMessage
	if fastjson.DecodeView(body, &request) != nil {
		return body
	}
	var turns []json.RawMessage
	if fastjson.DecodeView(request["messages"], &turns) != nil {
		return body
	}
	names := map[string]string{}
	changed := false
	for i, raw := range turns {
		var turn map[string]json.RawMessage
		if fastjson.DecodeView(raw, &turn) != nil {
			continue
		}
		var blocks []json.RawMessage
		if fastjson.DecodeView(turn["content"], &blocks) != nil {
			continue
		}
		var moved []json.RawMessage
		for j, rawBlock := range blocks {
			var block map[string]json.RawMessage
			if fastjson.DecodeView(rawBlock, &block) != nil {
				continue
			}
			var kind string
			fastjson.Decode(block["type"], &kind)
			if kind == "tool_use" {
				var id, name string
				fastjson.Decode(block["id"], &id)
				fastjson.Decode(block["name"], &name)
				names[id] = name
				continue
			}
			if kind != "tool_result" {
				continue
			}
			var inner []json.RawMessage
			if fastjson.DecodeView(block["content"], &inner) != nil {
				continue
			}
			var kept, images []json.RawMessage
			for _, b := range inner {
				var ib map[string]json.RawMessage
				var ik string
				if fastjson.DecodeView(b, &ib) == nil {
					fastjson.Decode(ib["type"], &ik)
				}
				if ik == "image" {
					images = append(images, b)
					continue
				}
				kept = append(kept, b)
			}
			if len(images) == 0 {
				continue
			}
			var id string
			fastjson.Decode(block["tool_use_id"], &id)
			note, err := fastjson.MarshalPlain(map[string]string{"type": "text", "text": toolImagesNote(len(images))})
			head, herr := fastjson.MarshalPlain(map[string]string{"type": "text", "text": toolImagesHead(names[id], id)})
			content, cerr := fastjson.MarshalPlain(append(kept, note))
			if err != nil || herr != nil || cerr != nil {
				continue
			}
			block["content"] = content
			b, err := fastjson.MarshalPlain(block)
			if err != nil {
				continue
			}
			blocks[j] = b
			moved = append(moved, head)
			moved = append(moved, images...)
		}
		if len(moved) == 0 {
			continue
		}
		content, err := fastjson.MarshalPlain(append(blocks, moved...))
		if err != nil {
			continue
		}
		turn["content"] = content
		b, err := fastjson.MarshalPlain(turn)
		if err != nil {
			continue
		}
		turns[i] = b
		changed = true
	}
	if !changed {
		return body
	}
	return withTurns(request, "messages", turns, body)
}

func geminiToolImagesOut(body []byte) []byte {
	var request map[string]json.RawMessage
	if fastjson.DecodeView(body, &request) != nil {
		return body
	}
	var turns []json.RawMessage
	if fastjson.DecodeView(request["contents"], &turns) != nil {
		return body
	}
	out := make([]json.RawMessage, 0, len(turns)+1)
	changed := false
	for _, raw := range turns {
		var turn map[string]json.RawMessage
		var parts []json.RawMessage
		if fastjson.DecodeView(raw, &turn) != nil || fastjson.DecodeView(turn["parts"], &parts) != nil {
			out = append(out, raw)
			continue
		}
		var moved []json.RawMessage
		for j, rawPart := range parts {
			var part, fr map[string]json.RawMessage
			if fastjson.DecodeView(rawPart, &part) != nil || len(part["functionResponse"]) == 0 || fastjson.DecodeView(part["functionResponse"], &fr) != nil {
				continue
			}
			var inner []json.RawMessage
			if fastjson.DecodeView(fr["parts"], &inner) != nil {
				continue
			}
			var kept, images []json.RawMessage
			for _, b := range inner {
				if geminiImagePart(b) {
					images = append(images, b)
					continue
				}
				kept = append(kept, b)
			}
			if len(images) == 0 {
				continue
			}
			var name, id string
			fastjson.Decode(fr["name"], &name)
			fastjson.Decode(fr["id"], &id)
			if len(kept) == 0 {
				delete(fr, "parts")
			} else if k, err := fastjson.MarshalPlain(kept); err == nil {
				fr["parts"] = k
			} else {
				continue
			}
			f, err := fastjson.MarshalPlain(fr)
			head, herr := fastjson.MarshalPlain(map[string]string{"text": toolImagesHead(name, id)})
			if err != nil || herr != nil {
				continue
			}
			part["functionResponse"] = f
			p, err := fastjson.MarshalPlain(part)
			if err != nil {
				continue
			}
			parts[j] = p
			moved = append(moved, head)
			moved = append(moved, images...)
		}
		if len(moved) == 0 {
			out = append(out, raw)
			continue
		}
		ps, err := fastjson.MarshalPlain(parts)
		if err != nil {
			out = append(out, raw)
			continue
		}
		turn["parts"] = ps
		t, err := fastjson.MarshalPlain(turn)
		u, uerr := fastjson.MarshalPlain(map[string]any{"role": "user", "parts": moved})
		if err != nil || uerr != nil {
			out = append(out, raw)
			continue
		}
		out = append(out, t, u)
		changed = true
	}
	if !changed {
		return body
	}
	return withTurns(request, "contents", out, body)
}

// geminiImagePart is whether a Gemini part is an image: inline data of an
// image type, or a file whose type is an image's or unsaid.
func geminiImagePart(raw json.RawMessage) bool {
	var part struct {
		InlineData *struct {
			MimeType string `json:"mimeType"`
		} `json:"inlineData"`
		FileData *struct {
			MimeType string `json:"mimeType"`
		} `json:"fileData"`
	}
	if fastjson.Decode(raw, &part) != nil {
		return false
	}
	switch {
	case part.InlineData != nil:
		return strings.HasPrefix(part.InlineData.MimeType, "image/")
	case part.FileData != nil:
		return part.FileData.MimeType == "" || strings.HasPrefix(part.FileData.MimeType, "image/")
	}
	return false
}
