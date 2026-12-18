package gateway

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// generate_image's own arguments go on to the images API: the file's
// format to the vendor that takes it, a mask with the image it marks; a
// seed and a negative prompt only to the vendors that take them, which
// OpenAI's images API isn't. What can't be drawn as asked is the tool's
// error, and nothing is drawn.
func TestImageToolArgsReachTheImagesAPI(t *testing.T) {
	s, e := easeled(t)
	t.Cleanup(s.mediaStore.Running.Wait)
	h := lanGuard(s.Handler())
	const here = "127.0.0.1:5000"
	call := func(args map[string]any) imageReply {
		return readImageReply(t, imagePost(h, here, imageToolCall(mcpserver.GenerateImageTool, args)))
	}

	if m := call(map[string]any{"prompt": "a magpie", "output_format": "webp", "seed": 7, "negative_prompt": "blur"}); m.Result.IsError {
		t.Fatalf("drawn: %+v", m)
	}
	sent := e.got("/v1/images/generations")
	if len(sent) != 1 || !strings.Contains(sent[0], `"output_format":"webp"`) || strings.Contains(sent[0], "seed") || strings.Contains(sent[0], "negative_prompt") {
		t.Fatalf("vendor was sent %v", sent)
	}

	png := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
	if m := call(map[string]any{"prompt": "a hat on it", "reference_images": []string{png}, "mask": png}); m.Result.IsError {
		t.Fatalf("an edit with a mask: %+v", m)
	}
	if edits := e.got("/v1/images/edits"); len(edits) != 1 || !strings.Contains(edits[0], `name="mask"`) {
		t.Fatalf("edit sent %v", edits)
	}

	for _, bad := range []map[string]any{
		{"prompt": "a hat", "mask": png},
		{"prompt": "a magpie", "output_format": "gif"},
	} {
		if m := call(bad); !m.Result.IsError {
			t.Fatalf("%v: %+v", bad, m)
		}
	}
	if n := len(e.got("/v1/images/generations")) + len(e.got("/v1/images/edits")); n != 2 {
		t.Fatalf("the vendor was asked %d times", n)
	}
}

// analyze_image takes the model to look with, of those that see images
// the key may use, by its whole or bare id, and how hard it thinks; one
// that doesn't see, or an effort it hasn't, is the tool's error and no
// model is asked.
func TestVisionToolTakesModelAndEffort(t *testing.T) {
	s, u := eyed(t)
	h := lanGuard(s.Handler())
	const here = "127.0.0.1:50000"

	var list struct {
		Result struct {
			Tools []struct {
				Name        string
				InputSchema struct {
					Properties map[string]struct {
						Enum []string
					}
				}
			}
		}
	}
	json.Unmarshal(visionPost(h, here, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`).Body.Bytes(), &list)
	if len(list.Result.Tools) != 2 {
		t.Fatalf("tools %+v", list)
	}
	props := list.Result.Tools[0].InputSchema.Properties
	if !slices.Equal(props["model"].Enum, []string{"probe/eye"}) || !slices.Contains(props["effort"].Enum, "high") {
		t.Fatalf("properties %+v", props)
	}

	ask := func(args map[string]any) string {
		args["image"] = "data:image/png;base64,aGVsbG8="
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "analyze_image", "arguments": args}})
		m := readMCP(t, visionPost(h, here, string(b)))
		if m.Result.IsError {
			return "error: " + m.Result.Content[0].Text
		}
		return m.Result.Content[0].Text
	}
	if said := ask(map[string]any{"model": "eye", "effort": "high"}); strings.HasPrefix(said, "error") {
		t.Fatalf("by its bare id: %s", said)
	}
	if n := len(u.sent("eye")); n != 1 {
		t.Fatalf("the model was asked %d times", n)
	}
	if said := ask(map[string]any{"model": "probe/text"}); !strings.Contains(said, "probe/eye") {
		t.Fatalf("a model that doesn't see: %s", said)
	}
	if said := ask(map[string]any{"effort": "hardest"}); !strings.Contains(said, "effort is one of") {
		t.Fatalf("an unknown effort: %s", said)
	}
	if n := len(u.sent("eye")) + len(u.sent("text")); n != 1 {
		t.Fatalf("models were asked %d times", n)
	}
}
