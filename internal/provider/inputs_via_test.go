package provider

import (
	"slices"
	"testing"
)

// Cursor's bridge carries text and images alone: its Gemini, listed as
// taking video, is not offered a video it would never see.
func TestInputsViaCursorLeavesOutVideo(t *testing.T) {
	p := &Provider{Account: &Account{Agent: "cursor"}}
	if got := inputsVia(p, []string{"text", "image", "video", "audio"}); !slices.Equal(got, []string{"text", "image"}) {
		t.Fatalf("cursor inputs = %v", got)
	}
	ins := []string{"text", "image", "video"}
	if got := inputsVia(&Provider{Account: &Account{Agent: "codex"}}, ins); !slices.Equal(got, ins) {
		t.Fatalf("codex inputs = %v", got)
	}
}
