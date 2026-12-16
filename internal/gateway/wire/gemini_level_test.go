package wire

import (
	"testing"
)

// GeminiGeneration reads the generation from the id however it is
// written; an id that names none, an alias among them, is 0 and keeps its
// budget.
func TestGeminiGeneration(t *testing.T) {
	for id, want := range map[string]int{
		"gemini-4-argon": 4, "models/gemini-4-argon": 4, "gemini-3.8-flash": 3, "gemini-2.5-pro": 2,
		"gemini-10-pro": 10, "gemini-flash-latest": 0, "argon-gemini-3": 0, "gemma-3-27b-it": 0, "claude-sonnet-4-5": 0,
	} {
		if got := GeminiGeneration(id); got != want {
			t.Errorf("%s: %d, want %d", id, got, want)
		}
	}
}
