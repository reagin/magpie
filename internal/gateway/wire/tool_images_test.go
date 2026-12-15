package wire

import (
	"strings"
	"testing"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/provider"
)

// Each API's tool images are moved, headed with the tool that gave them,
// and the output keeps its text; a user's own image stays where it is.
func TestToolImagesAsUserTurn(t *testing.T) {
	resp := `{"input":[{"type":"function_call","call_id":"c1","name":"view_image","arguments":"{}"},` +
		`{"type":"custom_tool_call","call_id":"c2","name":"shot","input":"x"},` +
		`{"type":"function_call_output","call_id":"c1","output":[{"type":"input_text","text":"here"},{"type":"input_image","image_url":"data:image/png;base64,aGVsbG8="}]},` +
		`{"type":"custom_tool_call_output","call_id":"c2","output":[{"type":"input_image","file_id":"file-1"}]},` +
		`{"role":"user","content":[{"type":"input_text","text":"next"}]}]}`
	out := string(ToolImagesAsUserTurn(provider.Responses, []byte(resp)))
	items := gjson.Get(out, "input").Array()
	if len(items) != 6 {
		t.Fatalf("%d items: %s", len(items), out)
	}
	if o := items[2].Get("output"); o.Type != gjson.String || !strings.HasPrefix(o.Str, "here\n\n[The tool returned an image") {
		t.Fatalf("function_call_output: %s", items[2].Raw)
	}
	if o := items[3].Get("output"); o.Type != gjson.String || strings.Contains(items[3].Raw, "file-1") {
		t.Fatalf("custom_tool_call_output: %s", items[3].Raw)
	}
	u := items[4]
	if u.Get("role").Str != "user" || !strings.Contains(u.Raw, "[From the result of view_image (tool call c1):]") ||
		!strings.Contains(u.Raw, "[From the result of shot (tool call c2):]") || !strings.Contains(u.Raw, "aGVsbG8=") || !strings.Contains(u.Raw, `"file_id":"file-1"`) {
		t.Fatalf("user turn: %s", u.Raw)
	}
	if items[5].Get("content.0.text").Str != "next" {
		t.Fatalf("the user's own turn moved: %s", out)
	}

	anth := `{"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Read","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"png"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"aGVsbG8="}}]},{"type":"text","text":"go on"}]}]}`
	out = string(ToolImagesAsUserTurn(provider.Anthropic, []byte(anth)))
	blocks := gjson.Get(out, "messages.1.content").Array()
	if len(blocks) != 4 || blocks[0].Get("type").Str != "tool_result" || strings.Contains(blocks[0].Raw, `"image"`) ||
		!strings.Contains(blocks[0].Raw, "png") || blocks[2].Get("text").Str != "[From the result of Read (tool call t1):]" || blocks[3].Get("type").Str != "image" {
		t.Fatalf("anthropic: %s", out)
	}

	gem := `{"contents":[{"role":"model","parts":[{"functionCall":{"name":"shot","args":{}}}]},` +
		`{"role":"user","parts":[{"functionResponse":{"name":"shot","response":{"ok":true},"parts":[{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}}]}}]}]}`
	out = string(ToolImagesAsUserTurn(provider.Gemini, []byte(gem)))
	cs := gjson.Get(out, "contents").Array()
	if len(cs) != 3 || cs[1].Get("parts.0.functionResponse.parts").Exists() || cs[2].Get("role").Str != "user" ||
		cs[2].Get("parts.0.text").Str != "[From the result of shot:]" || cs[2].Get("parts.1.inlineData.data").Str != "aGVsbG8=" {
		t.Fatalf("gemini: %s", out)
	}

	for proto, b := range map[provider.Protocol]string{
		provider.Responses: `{"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,aGVsbG8="}]}]}`,
		provider.Anthropic: `{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"aGVsbG8="}}]}]}`,
	} {
		if got := string(ToolImagesAsUserTurn(proto, []byte(b))); got != b {
			t.Fatalf("%s: a user's own image moved: %s", proto, got)
		}
	}
}
