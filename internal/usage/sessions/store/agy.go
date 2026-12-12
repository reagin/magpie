package store

import "time"

// AgySummary is what conversation_summaries.db says of a conversation.
type AgySummary struct {
	Title, Preview, Cwd string
	// Last is last_modified_time: the time of a conversation that has
	// no transcript to read it from
	Last time.Time
	// Parent is the conversation that started this one as its subagent
	// (agyFold), "" for one the user started; Kind is its agent_name
	Parent string `json:",omitempty"`
	Kind   string `json:",omitempty"`
}

// AgyCarry is what a read of a transcript carries on with: where it read
// to, the highest step counted, and the model steps' tokens by their index,
// so a step written again (as the call reader allows) counts once. Sub is
// a read of a subagent's conversation (agyFold): its prompts are its
// parent's asking, and its time runs beside its parent's.
type AgyCarry struct {
	Tail  *Tail              `json:"tail,omitempty"`
	Last  int                `json:"last"`
	Steps map[int]AgyCounted `json:"steps,omitempty"`
	Sub   bool               `json:"sub,omitempty"`
}

type AgyCounted struct {
	Date   string `json:"d"`
	Tokens Tokens `json:"t"`
	// Model is the model the step's tokens are counted under, "" for
	// agyModel
	Model string `json:"m,omitempty"`
}
