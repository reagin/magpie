package provider

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/settings"
)

func TestOpenRouterImageModelProbeUsesImagesAPI(t *testing.T) {
	p := Provider{Chat: "https://openrouter.ai/api/v1"}
	if !p.drawsOnImages("openai/gpt-image-2") {
		t.Fatal("OpenRouter gpt-image model is not probed on its images API")
	}
	if p.drawsOnImages("openai/gpt-5-image") {
		t.Fatal("OpenRouter chat image model should stay on chat completions")
	}
	url, body := tinyDrawing(p, "openai/gpt-image-2")
	if url != "https://openrouter.ai/api/v1/images" {
		t.Fatalf("image probe URL %q", url)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got["model"] != "openai/gpt-image-2" || got["prompt"] != "a dot" || got["n"] != float64(1) || got["quality"] != "low" {
		t.Fatalf("image probe body %s", body)
	}
	other := Provider{Chat: "https://relay.example/v1"}
	if !other.drawsOnImages("gpt-image-2") {
		t.Fatal("OpenAI-compatible image model is not probed on its images API")
	}
	if url, _ := tinyDrawing(other, "gpt-image-2"); url != "https://relay.example/v1/images/generations" {
		t.Fatalf("other provider image probe URL %q", url)
	}
}

// A model the user said draws is tested on the images API whatever its
// name, as the gateway draws with it there; one they said makes videos is
// not sent a chat test.
func TestMarkedImageModelProbeUsesImagesAPI(t *testing.T) {
	isolate(t)
	if err := settings.Edit(func(s *settings.Settings) error {
		s.ModelKinds = map[string]string{"relay/odd-painter": KindImage, "relay/odd-film": KindVideo}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p := Provider{ID: "relay", Chat: "https://relay.example/v1"}
	if !p.drawsOnImages("odd-painter") {
		t.Fatal("a model marked as drawing is not probed on its images API")
	}
	if p.drawsOnImages("odd-chat") {
		t.Fatal("an unmarked chat model was sent to the images API")
	}
	if r := p.testOne(context.Background(), "odd-film"); r.OK || !strings.Contains(r.Error, "video model") {
		t.Fatalf("a model marked as making videos: %+v", r)
	}
}
