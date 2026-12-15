package gateway

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// A sound goes to Codex's ChatGPT backend the way Codex sends one: an
// input_audio part with the recording in audio_url, a data: URL, or a
// file_id (codex-rs protocol/src/models.rs, ContentItem::InputAudio with
// AudioReference flattened into it). A Responses client's part in Chat's
// shape is rewritten to it (codexAudio), and a Chat or Messages client's
// sound, translated, goes so to a Codex model that hears (Request.audioOn).

// codexAudioAccount is whether p is a Codex ChatGPT account, whose backend
// reads input_audio in Codex's shape.
func codexAudioAccount(p provider.Provider) bool {
	return p.Account != nil && p.Account.Agent == "codex"
}

// codexAudio is a Responses body for a Codex account with each input_audio
// part given as Chat Completions writes one ({"input_audio": {"data",
// "format"}}, as an OpenAI SDK user sends it) rewritten in Codex's own
// shape, {"type": "input_audio", "audio_url": "data:audio/<format>;base64,
// …"}. A part already in Codex's shape, and every other part, stays as it
// came; a body with no such part is returned untouched.
func codexAudio(body []byte) []byte {
	if !fastjson.BodyHas(body, `"input_audio"`) {
		return body
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var top struct {
		Input []any `json:"input"`
	}
	if dec.Decode(&top) != nil || len(top.Input) == 0 {
		return body
	}
	changed := false
	for _, it := range top.Input {
		item, ok := it.(map[string]any)
		if !ok {
			continue
		}
		// a message's content, and a tool's output given as parts
		for _, k := range []string{"content", "output"} {
			parts, ok := item[k].([]any)
			if !ok {
				continue
			}
			for i, pt := range parts {
				if a, ok := codexAudioPart(pt); ok {
					parts[i], changed = a, true
				}
			}
		}
	}
	if !changed {
		return body
	}
	return fastjson.WithFields(body, map[string]any{"input": top.Input})
}

// codexAudioPart is pt in Codex's input_audio shape when it is an
// input_audio part in Chat's ({"input_audio": {"data", "format"}}) with
// no audio_url or file_id of its own; false for any other part.
func codexAudioPart(pt any) (map[string]any, bool) {
	o, ok := pt.(map[string]any)
	if !ok || o["type"] != "input_audio" || o["audio_url"] != nil || o["file_id"] != nil {
		return nil, false
	}
	in, ok := o["input_audio"].(map[string]any)
	if !ok {
		return nil, false
	}
	data, _ := in["data"].(string)
	if data == "" {
		return nil, false
	}
	u := data
	if !strings.HasPrefix(data, "data:") {
		format, _ := in["format"].(string)
		u = "data:" + wire.AudioType(format) + ";base64," + data
	}
	out := make(map[string]any, len(o))
	for k, v := range o {
		if k != "input_audio" {
			out[k] = v
		}
	}
	out["audio_url"] = u
	return out, true
}
