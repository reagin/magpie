package opencode

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// These connections belong to the trace reader, not the Sessions listing cache.
// Updates are read in timestamp/ID order in bounded batches; large histories
// neither hold store.ChangeMu nor force the entire conversation to be re-exported.
type TraceState struct {
	Messages      map[string]TraceMessage
	order         []string
	bytes         int
	sizes         map[string]int
	Message, Part TracePosition
	Turns         map[string]store.TraceSpan
	V2            bool
}

type TracePosition struct {
	At int64
	id string
}

// Soft budgets allow one row's metadata to make progress. LIMIT and the cursor
// ensure an oversized session resumes next tick instead of restarting forever.
func (s *TraceState) ReadRows(db *sql.DB, table, kind, sid string, parts, bodies bool, budget *int64, changed map[string]bool) (bool, bool) {
	pos := &s.Message
	mid := "id"
	if parts {
		pos, mid = &s.Part, "message_id"
	}
	query := fmt.Sprintf(`SELECT id, %s, %s, time_updated, octet_length(data), CASE WHEN octet_length(data) > %d THEN json_remove(data,'$.text','$.content','$.state.input','$.state.output','$.state.content','$.state.error') ELSE data END FROM %s WHERE session_id=? AND (time_updated>? OR (time_updated=? AND id>?)) ORDER BY time_updated,id LIMIT 256`, mid, kind, 8<<20, table)
	rows, err := db.Query(query, sid, pos.At, pos.At, pos.id)
	if err != nil {
		return false, false
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var id, message, typ string
		var at, size int64
		var raw []byte
		if rows.Scan(&id, &message, &typ, &at, &size, &raw) != nil {
			return true, false
		}
		*budget -= int64(len(raw))
		*pos = TracePosition{At: at, id: id}
		n++
		if parts {
			m, exists := s.Messages[message]
			if !exists {
				// Fetch outside the active rows cursor after it is closed.
				changed[message] = true
				// Missing messages are hydrated in a second pass below.
				m.ID = message
			}
			var p TracePart
			if json.Unmarshal(raw, &p) == nil {
				p.ID = id
				if !bodies {
					stripOCPart(&p)
				}
				found := false
				for i := range m.Content {
					if m.Content[i].ID == id {
						m.Content[i], found = p, true
						break
					}
				}
				if !found && len(m.Content) < 4096 {
					m.Content = append(m.Content, p)
				}
				s.Put(m)
				changed[message] = true
			}
		} else {
			var m TraceMessage
			if json.Unmarshal(raw, &m) == nil {
				m.ID = id
				if m.Role == "" {
					m.Role = typ
				}
				NormalizeMessage(&m, bodies)
				if table == "message" {
					m.Content = s.Messages[id].Content
				}
				s.Put(m)
				changed[id] = true
			}
		}
		if *budget <= 0 {
			return true, true
		}
	}
	if rows.Err() != nil {
		return true, false
	}
	rows.Close()
	return n == 256, true
}

func NormalizeMessage(m *TraceMessage, bodies bool) {
	if m.Role == "" {
		m.Role = m.Type
	}
	if m.Model.ID != "" {
		m.ModelID, m.ProviderID = m.Model.ID, m.Model.ProviderID
	}
	if !bodies {
		m.Text = ""
		for i := range m.Content {
			stripOCPart(&m.Content[i])
		}
		if len(m.Error) > 0 && string(m.Error) != "null" {
			m.Error = json.RawMessage(`true`)
		}
	}
}

func stripOCPart(p *TracePart) {
	p.Text = ""
	p.State.Input = nil
	p.State.Output = nil
	p.State.Content = nil
	p.State.Error = nil
}

func (s *TraceState) Put(m TraceMessage) {
	for i, id := range s.order {
		if id == m.ID {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	s.order = append(s.order, m.ID)
	if s.sizes == nil {
		s.sizes = map[string]int{}
	}
	b, _ := json.Marshal(m)
	s.bytes += len(b) - s.sizes[m.ID]
	s.sizes[m.ID] = len(b)
	s.Messages[m.ID] = m
}

func (s *TraceState) Trim() {
	// Bodies are never retained when disabled; cap both count and bytes when on.
	bytes := 0
	keep := len(s.order)
	for i := len(s.order) - 1; i >= 0; i-- {
		bytes += s.sizes[s.order[i]]
		if len(s.order)-i > 256 || (bytes > 8<<20 && i < len(s.order)-1) {
			keep = len(s.order) - i - 1
			break
		}
	}
	for _, id := range s.order[:len(s.order)-keep] {
		s.bytes -= s.sizes[id]
		delete(s.Messages, id)
		delete(s.sizes, id)
	}
	s.order = append([]string(nil), s.order[len(s.order)-keep:]...)
	if len(s.Turns) > 256 {
		keys := make([]string, 0, len(s.Turns))
		for id := range s.Turns {
			keys = append(keys, id)
		}
		sort.Slice(keys, func(i, j int) bool { return s.Turns[keys[i]].End.After(s.Turns[keys[j]].End) })
		for _, id := range keys[128:] {
			delete(s.Turns, id)
		}
	}
	// Root bodies also retain references; keep the most recent within the bound.
	rootKeys := make([]string, 0, len(s.Turns))
	for id := range s.Turns {
		rootKeys = append(rootKeys, id)
	}
	sort.Slice(rootKeys, func(i, j int) bool { return s.Turns[rootKeys[i]].End.After(s.Turns[rootKeys[j]].End) })
	rootBytes := 0
	for _, id := range rootKeys {
		span := s.Turns[id]
		rootBytes += len(span.Input) + len(span.Output)
		if rootBytes > 8<<20 {
			span.Input, span.Output = "", ""
			s.Turns[id] = span
		}
	}
}

func (s *TraceState) User(db *sql.DB, table, sid string, m TraceMessage, bodies bool, budget *int64) TraceMessage {
	if user, ok := s.Messages[m.ParentID]; ok && user.Role == "user" {
		return user
	}
	var id string
	var raw []byte
	doc := `CASE WHEN octet_length(data)>8388608 THEN json_remove(data,'$.text','$.content') ELSE data END`
	if !bodies || *budget <= 0 {
		doc = `json_remove(data,'$.text','$.content')`
	}
	if m.ParentID != "" {
		if db.QueryRow("SELECT id,"+doc+" FROM "+table+" WHERE id=?", m.ParentID).Scan(&id, &raw) != nil {
			return TraceMessage{}
		}
	} else {
		role := `json_extract(data,'$.role')`
		if table == "session_message" {
			role = "type"
		}
		// V2 has no parentID; pick the preceding user in this session only.
		if db.QueryRow("SELECT id,"+doc+" FROM "+table+" WHERE session_id=? AND "+role+"='user' AND time_created<=? ORDER BY time_created DESC,id DESC LIMIT 1", sid, m.Time.Created).Scan(&id, &raw) != nil {
			return TraceMessage{}
		}
	}
	*budget -= int64(len(raw))
	var user TraceMessage
	if json.Unmarshal(raw, &user) != nil {
		return user
	}
	user.ID, user.Role = id, "user"
	NormalizeMessage(&user, bodies)
	if table == "message" && bodies && *budget > 0 {
		rows, err := db.Query(`SELECT id,CASE WHEN octet_length(data)>8388608 THEN json_remove(data,'$.text','$.state.input','$.state.output','$.state.content','$.state.error') ELSE data END FROM part WHERE message_id=? LIMIT 4096`, id)
		if err == nil {
			defer rows.Close()
			for *budget > 0 && rows.Next() {
				var pid string
				var b []byte
				if rows.Scan(&pid, &b) == nil {
					*budget -= int64(len(b))
					var p TracePart
					if json.Unmarshal(b, &p) == nil {
						p.ID = pid
						user.Content = append(user.Content, p)
					}
				}
			}
		}
	}
	s.Put(user)
	return user
}

func SortTraceFiles(files []store.File) {
	sort.Slice(files, func(i, j int) bool { return files[i].Mod.After(files[j].Mod) })
}
