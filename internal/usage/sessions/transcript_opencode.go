package sessions

import (
	"encoding/json"
	"sort"

	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/zcode"
)

// openCodeTranscript reads the conversation in message order from the same
// store the listing chose, including while a v1 to v2 migration is underway.
func openCodeTranscript(s store.Session, add func(bool, store.Part) bool) error {
	return openCodeTranscriptOf("opencode", s, add)
}

// openCodeTranscriptOf is openCodeTranscript for the agent named: OpenCode
// reads its own database, ZCode the OpenCode-shaped one it keeps beside it.
// The two share the store walk and the part decoder; only where the store
// comes from differs, and ZCode's messages are read from its own rows
// (zcode/transcript.go).
func openCodeTranscriptOf(agent string, s store.Session, add func(bool, store.Part) bool) error {
	store.ChangeMu.RLock()
	defer store.ChangeMu.RUnlock()
	// the store handles are shared with the reads that hold mu: they are
	// opened and given back under it, and read from without it
	store.Mu.Lock()
	release := store.UseDBs()
	var files []store.File
	if agent == "zcode" {
		// the listing's join counts every message of every session, and
		// took ~20s on a large database (zcode/titles.go): a transcript
		// needs the one session's rows
		f, ok := zcode.FileOf(s)
		if ok {
			files = []store.File{f}
		}
	} else {
		files = openCodeFiles()
	}
	store.Mu.Unlock()
	defer func() {
		store.Mu.Lock()
		release()
		store.Mu.Unlock()
	}()
	for _, f := range files {
		if f.M().SID != s.ID {
			continue
		}
		if agent == "zcode" {
			if z, ok := f.M().Oc.(zcode.DBStore); ok {
				return zcode.TranscriptRows(z, s.ID, add)
			}
			return store.ErrNoTranscript
		}
		if v, ok := f.M().Oc.(ocV2DB); ok {
			rows, err := v.db.Query("SELECT type,data FROM session_message WHERE session_id=? AND type IN ('user','assistant') ORDER BY seq", s.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var role string
				var raw []byte
				if err := rows.Scan(&role, &raw); err != nil {
					return err
				}
				var m struct {
					Text    string            `json:"text"`
					Content []json.RawMessage `json:"content"`
					Model   struct {
						ID string `json:"id"`
					} `json:"model"`
				}
				if err := json.Unmarshal(raw, &m); err != nil {
					return err
				}
				if role == "user" {
					if !add(true, store.TextPart(role, m.Text)) {
						return nil
					}
					continue
				}
				for _, p := range m.Content {
					if !opencode.TranscriptPart(role, m.Model.ID, p, add) {
						return nil
					}
				}
			}
			return rows.Err()
		}
		var messages []opencode.Message
		for _, b := range f.M().Oc.Messages(f.M().SID) {
			var m opencode.Message
			if json.Unmarshal(b, &m) == nil {
				messages = append(messages, m)
			}
		}
		sort.SliceStable(messages, func(i, j int) bool {
			if messages[i].Time.Created != messages[j].Time.Created {
				return messages[i].Time.Created < messages[j].Time.Created
			}
			return messages[i].ID < messages[j].ID
		})
		for _, m := range messages {
			for _, p := range f.M().Oc.Parts(m.ID) {
				if !opencode.TranscriptPart(m.Role, m.ModelID, p, add) {
					return nil
				}
			}
		}
		return nil
	}
	return store.ErrNoTranscript
}
