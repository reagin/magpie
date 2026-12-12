package grok

import (
	"encoding/json"
	"os"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

type Summary struct {
	Info struct {
		ID  string `json:"id"`
		Cwd string `json:"cwd"`
	} `json:"info"`
	CreatedAt      string `json:"created_at"`
	GeneratedTitle string `json:"generated_title"`
	SessionSummary string `json:"session_summary"`
	CurrentModel   string `json:"current_model_id"`
	Parent         string `json:"parent_session_id"`
	Kind           string `json:"session_kind"`
}

// SummaryHook, when a test sets it, is told each time a summary.json
// is read.
var SummaryHook func(path string)

func ReadSummary(path string) (Summary, bool) {
	if SummaryHook != nil {
		SummaryHook(path)
	}
	var s Summary
	b, err := os.ReadFile(path)
	return s, err == nil && json.Unmarshal(b, &s) == nil
}

// Kind is what a listing needs of a session's summary.json: whether it
// is a subagent's, and whose.
type Kind struct{ Kind, Parent string }

type Usage struct {
	Input      int `json:"inputTokens"`
	Output     int `json:"outputTokens"`
	CacheRead  int `json:"cachedReadTokens"`
	CacheWrite int `json:"cacheCreationTokens"`
}

// Tokens are Grok's counts as magpie keeps them: input without the cache.
func (u Usage) Tokens() store.Tokens {
	return store.Tokens{Input: max(0, u.Input-u.CacheRead-u.CacheWrite), Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite}
}

type Line struct {
	Params struct {
		Update struct {
			SessionUpdate string `json:"sessionUpdate"`
			Content       struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Meta struct {
				HostTurn bool `json:"hostTurn"`
			} `json:"_meta"`
			Usage *struct {
				Usage
				ModelUsage map[string]Usage `json:"modelUsage"`
			} `json:"usage"`
		} `json:"update"`
	} `json:"params"`
}

var (
	Turn = []byte(`"turn_completed"`)
	User = []byte(`"user_message_chunk"`)
	Call = []byte(`"sessionUpdate":"tool_call"`)
	Hook = []byte(`"sessionUpdate":"hook_execution"`)
)

// SkillName is a name a /<name> prompt can call a skill up by.
var SkillName = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

var TsKey = []byte(`"timestamp":`)
