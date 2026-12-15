package gateway

import (
	"encoding/json"
	"reflect"
	"slices"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
)

// deferredToolsOffered is the set of names the rebuilt request offers.
// A nil set means the upstream doesn't use the original deferred blocks.
func deferredToolsOffered(r *Request) map[string]bool {
	if !r.asSent {
		return nil
	}
	names := make(map[string]bool, len(r.Tools)+2)
	for _, tool := range r.Tools {
		names[tool.Name] = true
	}
	if r.placeholder != nil {
		names[gjson.GetBytes(r.placeholder, "name").String()] = true
	}
	if r.WebSearch {
		names["web_search"] = true
	}
	return names
}

// deferredTool is the name a standalone tool addition, removal or reference
// needs to resolve. A block with its own definition needs no declared tool.
func deferredTool(raw json.RawMessage) string {
	b := gjson.ParseBytes(raw)
	if t := b.Get("tool"); t.Exists() {
		if t.Get("type").String() == "tool_definition" {
			return ""
		}
		return t.Get("name").String()
	}
	if name := b.Get("name").String(); name != "" {
		return name
	}
	return b.Get("tool_name").String()
}

// deferredResult keeps ToolSearch's original content when the referenced
// tools are still present and rebuilding did not change the result.
func deferredResult(offered map[string]bool, part ir.Part) json.RawMessage {
	if offered == nil || part.SealedBy != ir.SealDeferred {
		return nil
	}
	for _, name := range part.Loads {
		if !offered[name] {
			return nil
		}
	}
	text, images, audio := toolOutput(part.Sealed)
	if text != part.Text || !reflect.DeepEqual(images, part.Images) || !reflect.DeepEqual(audio, part.Audio) {
		return nil
	}
	return part.Sealed
}

func withoutBlockMark(raw json.RawMessage) json.RawMessage {
	if !gjson.GetBytes(raw, "cache_control").Exists() {
		return raw
	}
	var block map[string]json.RawMessage
	if json.Unmarshal(raw, &block) != nil {
		return raw
	}
	delete(block, "cache_control")
	out, _ := fastjson.MarshalPlain(block)
	return out
}

// rebuildSystem keeps the original system boundaries, including the client's
// valid cache marks. If the gateway rewrote the text, only the known billing
// line removal can safely retain the original blocks.
func rebuildSystem(r *Request, mark map[string]string) json.RawMessage {
	if !r.asSent || len(r.systemAsSent) == 0 || r.System == "" {
		return nil
	}
	system := r.systemAsSent
	if r.System != r.systemSaid {
		if r.System != claude.WithoutBillingHeader(r.systemSaid) {
			return nil
		}
		body := append(append([]byte(`{"system":`), system...), '}')
		system = json.RawMessage(fastjson.TopGet(withoutBillingLine(body), "system").Raw)
		if stringOrText(system) != r.System {
			return nil
		}
	}
	if c := r.clientCache; c != nil && c.Count > 0 {
		return system
	}
	var blocks []json.RawMessage
	if json.Unmarshal(system, &blocks) != nil || len(blocks) == 0 {
		return nil
	}
	for i, block := range blocks {
		blocks[i] = withoutBlockMark(block)
	}
	var last map[string]json.RawMessage
	if json.Unmarshal(blocks[len(blocks)-1], &last) != nil || last == nil {
		return nil
	}
	last["cache_control"], _ = json.Marshal(mark)
	blocks[len(blocks)-1], _ = fastjson.MarshalPlain(last)
	out, _ := fastjson.MarshalPlain(blocks)
	return out
}

func addAdvisorTool(r *Request) {
	tool := advisorToolDef()
	if !r.asSent || r.advisorAt < 0 || r.advisorAt > len(r.Tools) {
		r.Tools = append(r.Tools, tool)
		return
	}
	tool.Deferred = r.advisorDeferred
	r.Tools = slices.Insert(r.Tools, r.advisorAt, tool)
}
