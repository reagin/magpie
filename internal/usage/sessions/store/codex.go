package store

import (
	"bytes"
	"encoding/json"
)

type CxUsage struct {
	Input      int   `json:"input_tokens"`
	Cached     int   `json:"cached_input_tokens"`
	CacheWrite int   `json:"cache_write_input_tokens"`
	Output     int   `json:"output_tokens"`
	Reasoning  int   `json:"reasoning_output_tokens"`
	Known      uint8 `json:"known,omitempty"`
}

// Raw is the usage in Codex's own terms, input with the cache in it.
func (u CxUsage) Raw() Tokens {
	return Tokens{Input: u.Input, Output: u.Output, CacheRead: u.Cached, CacheWrite: u.CacheWrite}
}

var (
	CxMeta             = []byte(`"type":"session_meta"`)
	CxTurn             = []byte(`"type":"turn_context"`)
	CxRecord           = []byte(`"type":"token_usage_record"`)
	CxCompacted        = []byte(`"type":"compacted"`)
	CxCount            = []byte(`"type":"token_count"`)
	CxSettings         = []byte(`"type":"thread_settings_applied"`)
	CxUserMsg          = []byte(`"type":"user_message"`)
	CxUserRole         = []byte(`"role":"user"`)
	CxRole             = []byte(`"role":"`)
	CxType             = []byte(`"type":"`)
	CxPayload          = []byte(`"payload":{"type":"`)
	CxText             = []byte(`,"text":"`)
	CxSpawnAgent       = []byte(`"name":"spawn_agent"`)
	CxSubAgentActivity = []byte(`"type":"SubAgentActivity"`)
	CxSubAgentEvent    = []byte(`"type":"sub_agent_activity"`)
	CxStartedKind      = []byte(`"kind":"started"`)
)

// CodexAgentStarted notes that the spawn call id started the child thread.
func (s *State) CodexAgentStarted(id, thread string) {
	if id == "" || thread == "" {
		return
	}
	if s.More().CodexAgentIDs == nil {
		s.Own().CodexAgentIDs = map[string]string{}
	}
	if old, ok := s.More().CodexAgentIDs[id]; ok && old != thread {
		if s.More().CodexAgentConflicts == nil {
			s.Own().CodexAgentConflicts = map[string]bool{}
		}
		s.Own().CodexAgentConflicts[id] = true
	} else {
		s.Own().CodexAgentIDs[id] = thread
	}
}

// typeAfter is the word in quotes after the first key in b, or "".
func TypeAfterBytes(b, key []byte) []byte {
	i := bytes.Index(b, key)
	if i < 0 {
		return nil
	}
	rest := b[i+len(key):]
	j := bytes.IndexByte(rest, '"')
	if j < 0 {
		return nil
	}
	return rest[:j]
}

var (
	CxTotal = []byte(`"total_token_usage":{`)
	CxLast  = []byte(`"last_token_usage":{`)
	CxInfo  = []byte(`"info":null`)
)

// CxUsageIn reads the usage object after key in b, which holds no other
// object, without decoding the rest of the line.
func CxUsageIn(b, key []byte) (*CxUsage, bool) {
	i := bytes.Index(b, key)
	if i < 0 {
		return nil, false
	}
	obj := b[i+len(key)-1:]
	j := bytes.IndexByte(obj, '}')
	if j < 0 {
		return nil, false
	}
	var u CxUsage
	if json.Unmarshal(obj[:j+1], &u) != nil {
		return nil, false
	}
	return &u, true
}
