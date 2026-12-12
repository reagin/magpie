package store

// Part is one thing said in a call.
type Part struct {
	Role string `json:"role"`           // user, assistant or tool
	Kind string `json:"kind"`           // text, thinking, tool_use, tool_result, context or image
	Name string `json:"name,omitempty"` // the tool's, of its call
	Text string `json:"text"`
	Cut  int    `json:"cut,omitempty"` // the characters left off its end
	// Model is the model an assistant part's own line names (#2253):
	// Claude Code's message.model, the model the reply came back from,
	// and Codex's turn_context.model, the one its turn was sent to. ""
	// where the file names none; never one guessed from elsewhere.
	Model string `json:"model,omitempty"`
	// By is what wrote a user part when the agent's file says a program
	// did, not a person, in the file's own word (speaker.go): "sdk-cli",
	// "scheduled", "peer", "exec"... "" is a person, or a file that
	// doesn't say (#9006)
	By string `json:"by,omitempty"`
}
