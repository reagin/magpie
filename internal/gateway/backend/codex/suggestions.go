package codex

import (
	"context"
	"net/http"
)

// MovedCodexSuggestions is the reason Codex's prompt suggestions went on
// the model set for them (provider.CodexSuggestionsModel) rather than the
// one they asked for.
const MovedCodexSuggestions = "codex-suggestions"

type suggestionsAskedKey struct{}

// WithSuggestionsAsked carries the model a prompt-suggestion call asked
// for, put on the model set for them on the ChatGPT backend's route, to
// serve, so the trace and the ledger keep what it asked.
func WithSuggestionsAsked(r *http.Request, asked string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), suggestionsAskedKey{}, asked))
}

func SuggestionsAskedOf(r *http.Request) string {
	s, _ := r.Context().Value(suggestionsAskedKey{}).(string)
	return s
}
