package devin

import (
	"encoding/json"
	"time"
)

// Chat is a chat_message, what a session's read needs.
type Chat struct {
	ID      string          `json:"message_id"`
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
	Tools   []struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"arguments"`
	} `json:"tool_calls"`
	Metadata struct {
		UserInput bool   `json:"is_user_input"`
		CreatedAt string `json:"created_at"`
		Model     string `json:"generation_model"`
	} `json:"metadata"`
}

// Text is what the message says: content when it is words.
func (m Chat) Text() string {
	var s string
	if json.Unmarshal(m.Content, &s) != nil {
		return ""
	}
	return s
}

func (m Chat) At() time.Time {
	t, _ := time.Parse(time.RFC3339Nano, m.Metadata.CreatedAt)
	return t
}

// Each calls fn with each message of msgs once, by its message_id,
// in their order.
func Each(msgs [][]byte, fn func(m Chat, raw []byte) bool) {
	seen := map[string]bool{}
	for _, b := range msgs {
		var m Chat
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		if m.ID != "" {
			if seen[m.ID] {
				continue
			}
			seen[m.ID] = true
		}
		if !fn(m, b) {
			return
		}
	}
}
