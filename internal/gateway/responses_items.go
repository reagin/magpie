package gateway

import (
	"encoding/json"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/wire"
)

// asFunctionCall is data, an event of a Responses stream, as the
// function_call events the decoder reads, when it is of a
// custom_tool_call or of Codex's tool_search_call: an upstream that knows
// those (one that serves Codex's apply_patch as OpenAI does, through a
// plugin) answers with them though the request offered functions. A
// custom call's input becomes its arguments, {"input":"…"}, streamed as
// it streams; the encoder gives a Codex client back the custom_tool_call
// it ran (callTo), and any other client the function it was offered. ok
// is false for every other event, which goes on as it came; ok with no
// lines is an event read and done with.
func (d *responsesDecoder) asFunctionCall(data string) (lines []string, ok bool) {
	if !strings.Contains(data, "custom_tool_call") && !strings.Contains(data, "tool_search_call") {
		return nil, false
	}
	var ev struct {
		Type        string `json:"type"`
		ItemID      string `json:"item_id"`
		OutputIndex *int   `json:"output_index"`
		Delta       string `json:"delta"`
		Input       string `json:"input"`
		Item        struct {
			Type      string          `json:"type"`
			ID        string          `json:"id"`
			CallID    string          `json:"call_id"`
			Name      string          `json:"name"`
			Namespace string          `json:"namespace"`
			Input     string          `json:"input"`
			Arguments json.RawMessage `json:"arguments"`
			Execution string          `json:"execution"`
			Status    string          `json:"status"`
		} `json:"item"`
	}
	if fastjson.Decode([]byte(data), &ev) != nil {
		return nil, false
	}
	line := func(typ string, fields map[string]any) string {
		fields["type"] = typ
		if ev.OutputIndex != nil {
			fields["output_index"] = *ev.OutputIndex
		}
		b, _ := json.Marshal(fields)
		return string(b)
	}
	item := func(args string) map[string]any {
		it := ev.Item
		name := it.Name
		if it.Namespace != "" {
			name = wire.FlatName(it.Namespace, it.Name)
		}
		if it.Type == "tool_search_call" {
			name = wire.ToolSearch
		}
		m := map[string]any{"type": "function_call", "call_id": it.CallID, "name": name, "arguments": args}
		if it.ID != "" {
			m["id"] = it.ID
		}
		if it.Status != "" {
			m["status"] = it.Status
		}
		return m
	}
	switch ev.Type {
	case "response.output_item.added", "response.output_item.done":
		switch {
		case ev.Item.Type == "custom_tool_call":
			c := d.customOf(ev.Item.ID, ev.OutputIndex)
			if ev.Type == "response.output_item.added" {
				if c == nil {
					c = &wire.CustomCall{ItemID: ev.Item.ID, Index: ev.OutputIndex}
					d.customs = append(d.customs, c)
				}
				lines = append(lines, line(ev.Type, map[string]any{"item": item("")}))
				if ev.Item.Input != "" {
					lines = append(lines, d.customDelta(c, ev.Item.Input))
				}
				return lines, true
			}
			input := ev.Item.Input
			if c != nil {
				if input == "" {
					input = c.Input.String()
				}
				d.dropCustom(c)
			}
			return []string{line(ev.Type, map[string]any{"item": item(wire.CustomArgs(input))})}, true
		case ev.Item.Type == "tool_search_call" && ev.Item.Execution != "server":
			args := ""
			if ev.Type == "response.output_item.done" {
				args = string(wire.ResponsesArgsOf(ev.Item.Arguments))
			}
			return []string{line(ev.Type, map[string]any{"item": item(args)})}, true
		}
	case "response.custom_tool_call_input.delta":
		c := d.customOf(ev.ItemID, ev.OutputIndex)
		if c == nil || ev.Delta == "" {
			return nil, true
		}
		return []string{d.customDelta(c, ev.Delta)}, true
	case "response.custom_tool_call_input.done":
		c := d.customOf(ev.ItemID, ev.OutputIndex)
		if c == nil {
			return nil, true
		}
		input := ev.Input
		if input == "" {
			input = c.Input.String()
		}
		return []string{line("response.function_call_arguments.done", map[string]any{"item_id": c.ItemID, "arguments": wire.CustomArgs(input)})}, true
	}
	return nil, false
}

// customDelta is a piece of c's input as its arguments' delta.
func (d *responsesDecoder) customDelta(c *wire.CustomCall, piece string) string {
	c.Input.WriteString(piece)
	delta := fastjson.Inner(piece)
	if !c.Begun {
		c.Begun = true
		delta = wire.CustomArgsHead + delta
	}
	fields := map[string]any{"type": "response.function_call_arguments.delta", "item_id": c.ItemID, "delta": delta}
	if c.Index != nil {
		fields["output_index"] = *c.Index
	}
	b, _ := json.Marshal(fields)
	return string(b)
}

// customOf is the custom call an event names, by item_id, else by
// output_index (an upstream whose ids change per event, as Copilot's do,
// #2974), else the one open when the event names neither.
func (d *responsesDecoder) customOf(itemID string, index *int) *wire.CustomCall {
	for _, c := range d.customs {
		if itemID != "" && c.ItemID == itemID {
			return c
		}
	}
	for _, c := range d.customs {
		if index != nil && c.Index != nil && *c.Index == *index {
			return c
		}
	}
	if itemID == "" && index == nil && len(d.customs) == 1 {
		return d.customs[0]
	}
	return nil
}

func (d *responsesDecoder) dropCustom(c *wire.CustomCall) {
	for i, o := range d.customs {
		if o == c {
			d.customs = append(d.customs[:i], d.customs[i+1:]...)
			return
		}
	}
}

// noteItem notes an output item the reply had, by its fate: one left out
// that the client had to run, or one of a kind magpie doesn't know.
func (d *responsesDecoder) noteItem(typ string) {
	switch wire.ResponsesItemFate[typ] {
	case wire.ItemGiven, wire.ItemServer:
	case wire.ItemClientOnly:
		d.dropped = append(d.dropped, typ)
	default:
		if typ != "" {
			d.unknown = append(d.unknown, typ)
		}
	}
}

// unrun is why a reply that is otherwise whole can't end as one: a call
// the client had to run was left out, or the reply was only items magpie
// can't give. "" when it can.
func (d *responsesDecoder) unrun() string {
	if len(d.dropped) > 0 {
		return "the model called " + wire.KindsSaid(d.dropped) + ", which magpie can't hand to this client; the turn would end with the call never run"
	}
	if len(d.unknown) > 0 && !d.gave {
		return "the model answered with " + wire.KindsSaid(d.unknown) + " alone, which magpie can't hand to this client"
	}
	return ""
}
