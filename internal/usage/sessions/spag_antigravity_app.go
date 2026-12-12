package sessions

import (
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/agy"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// antigravityTranscriptOf reads the conversation whose database is db from
// its transcript, as agy's; ErrNoTranscript when the app wrote none.
func antigravityTranscriptOf(db string, keep func([]byte) bool, add func(bool, store.Part) bool) error {
	p := agy.Transcript(db)
	if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
		return store.ErrNoTranscript
	}
	return agyTranscript(p, keep, add)
}

// agyToolUse counts the tools and skills of the transcript at path (the
// app's own, as agy writes it: its language server is agy's) on s: each
// model step's tool calls and the skills they read (agy.Tools), and the
// skills a prompt calls up (agy.AskedSkills). A step written again counts
// once. No transcript (an app before 2.30) counts none.
func agyToolUse(s *store.State, path string) {
	seen := map[int]bool{}
	store.ScanAt(path, 0, nil, func(b []byte, _, _ int64) bool {
		var l agy.Line
		if json.Unmarshal(b, &l) != nil || l.Step == nil || seen[*l.Step] {
			return true
		}
		at, err := time.Parse(time.RFC3339Nano, l.CreatedAt)
		if err != nil {
			return true
		}
		seen[*l.Step] = true
		switch {
		case l.Source == "USER_EXPLICIT" && l.Type == "USER_INPUT":
			for _, k := range agy.AskedSkills(l.Content) {
				s.Tool(at, "", k)
			}
		case l.Source == "MODEL" && l.Type == "PLANNER_RESPONSE":
			agy.Tools(s, at, l)
		}
		return true
	})
}
