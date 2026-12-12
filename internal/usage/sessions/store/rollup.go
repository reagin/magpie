package store

// Spent is the tokens a Rollup counts: input and output, as the app does.
func (t Tokens) Spent() int { return t.Input + t.Output }
