package store

import "time"

// GrokCarry is what a read of a Grok Build session's updates carries on
// with: where it read to, what of its summary the updates were counted
// under, and its first prompt as far as it was read.
type GrokCarry struct {
	Tail     *Tail     `json:"tail,omitempty"`
	Created  time.Time `json:"created,omitzero"`
	Since    time.Time `json:"since,omitzero"`
	Model    string    `json:"model,omitempty"`
	Prompt   string    `json:"prompt,omitempty"`
	InPrompt bool      `json:"in_prompt,omitempty"`
	// the first prompt, before it is told from a tag
	Title string `json:"title,omitempty"`
}
