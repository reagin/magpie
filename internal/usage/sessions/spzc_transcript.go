package sessions

import (
	"encoding/json"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/zcode"
)

// zcodeTranscriptRows reads one session's messages and parts from ZCode's
// rows, in the order the conversation was had. A message's id is its
// column's, not its data's; sorting by time would put copied messages (a
// fork keeps the original's time) back in the wrong place, and a fork
// copies rows after its own, so rowid is not the order either: sequence
// is.
func zcodeTranscriptRows(zc zcode.DBStore, sid string, add func(bool, store.Part) bool) error {
	order := zcode.OrderBy(zc.DB, "message")
	rows, err := zc.DB.Query(`SELECT id, data FROM message WHERE session_id = ? ORDER BY `+order, sid)
	if err != nil {
		return err
	}
	type message struct {
		id, model string
		role      string
		said      bool
	}
	var messages []message
	for rows.Next() {
		var m message
		var data []byte
		if err := rows.Scan(&m.id, &data); err != nil {
			// a row that can't be read is skipped, as opencode.DBStore.rows skips it:
			// one bad row must not close the whole conversation
			continue
		}
		var doc opencode.Message
		if json.Unmarshal(data, &doc) != nil {
			// no role to give its parts: the whole message goes, as a
			// part that doesn't parse does
			continue
		}
		m.role, m.model = doc.Role, doc.ModelID
		// only a prompt the user typed is a turn; the agent's own
		// reminders and context are user rows as well (see the said note below)
		m.said = m.role == "user" && doc.Semantics != nil && doc.Semantics.Origin == "real_user"
		messages = append(messages, m)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	parts := zcode.OrderBy(zc.DB, "part")
	const chunkSz = 128
	for start := 0; start < len(messages); start += chunkSz {
		chunk := messages[start:min(start+chunkSz, len(messages))]
		args := make([]any, 1, 1+len(chunk))
		args[0] = zcode.MaxPart
		seen := make(map[string]struct{}, len(chunk))
		for _, m := range chunk {
			if _, dup := seen[m.id]; !dup {
				seen[m.id] = struct{}{}
				args = append(args, m.id)
			}
		}
		q := `SELECT message_id, CASE WHEN octet_length(data) > ? THEN NULL ELSE data END FROM part WHERE message_id IN (?` +
			strings.Repeat(",?", len(args)-2) + `) ORDER BY ` + parts
		rows, err := zc.DB.Query(q, args...)
		if err != nil {
			return err
		}
		byMsg := make(map[string][][]byte, len(seen))
		for rows.Next() {
			var mid string
			var raw []byte
			if err := rows.Scan(&mid, &raw); err != nil {
				// skipped as a message row is: the rest still reads
				continue
			}
			if len(raw) == 0 || len(raw) > zcode.MaxPart {
				continue
			}
			byMsg[mid] = append(byMsg[mid], append([]byte(nil), raw...))
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, m := range chunk {
			for _, raw := range byMsg[m.id] {
				if !opencode.TranscriptPart(m.role, m.model, raw, func(input bool, part store.Part) bool {
					// a user row the agent filled itself, not the user: its
					// words are context, which search skips and memdistill
					// leaves out, and the sheet still shows them folded
					if part.Role == "user" && part.Kind == "text" && !m.said {
						part.Kind = "context"
					}
					return add(input, part)
				}) {
					return nil
				}
			}
		}
	}
	return nil
}
