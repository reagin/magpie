package sessions

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

func (r *TraceReader) pollOpenCodeDB(path string, bodies bool, budget *int64) ([]store.TraceSpan, bool) {
	db, err := provider.OpenReadOnly(path)
	if err != nil {
		return nil, true
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	parent := map[string]string{}
	const q = `SELECT id, COALESCE(parent_id, ''), time_updated, 0, 0 FROM %s %s`
	var files []store.File
	if opencode.HasTable(db, "session_v2") {
		files = ocDBRows(db, fmt.Sprintf(q, "session_v2", ""), "opencode", path, ocV2DB{db}, parent)
	}
	if opencode.HasTable(db, "session") && !opencode.Migrated(db) {
		where := ""
		if len(files) > 0 {
			where = `WHERE id NOT IN (SELECT id FROM session_v2)`
		}
		files = append(files, ocDBRows(db, fmt.Sprintf(q, "session", where), "opencode", path, opencode.DBStore{DB: db}, parent)...)
	}
	files = traceOpenCodeWindow(opencode.Roots(files, parent))
	var out []store.TraceSpan
	pending := false
	seen := map[string]bool{}
	resumeSaved := false
	start := 0
	if len(files) > 0 {
		start = r.ocNext % len(files)
	}
	r.ocNext = 0
	for n := 0; n < len(files); n++ {
		i := (start + n) % len(files)
		f := files[i]
		key := "opencode:" + f.Path
		seen[key] = true
		if !f.Main {
			continue
		}
		if *budget <= 0 {
			pending = true
			if !resumeSaved {
				r.ocNext = i
				resumeSaved = true
			}
			continue
		}
		snap := r.snapshot(key)
		v2 := false
		if _, ok := f.M().Oc.(ocV2DB); ok {
			v2 = true
		}
		if snap.oc == nil || snap.oc.V2 != v2 {
			// Older prompts are fetched on demand as ancestry, never exported.
			snap.oc = &opencode.TraceState{V2: v2, Messages: map[string]opencode.TraceMessage{}, Turns: map[string]store.TraceSpan{}, Message: opencode.TracePosition{At: r.Since.UnixMilli() - 1}, Part: opencode.TracePosition{At: r.Since.UnixMilli() - 1}}
		}
		state := snap.oc
		changed := map[string]bool{}
		table, kind := "message", "''"
		if v2 {
			table, kind = "session_message", "type"
		}
		// A row too large for the retained body window is read as metadata;
		// body export is bounded independently from traversal progress.
		more, ok := state.ReadRows(db, table, kind, f.M().SID, false, bodies, budget, changed)
		pending = pending || more || !ok
		if !v2 && *budget > 0 {
			more, ok = state.ReadRows(db, "part", "''", f.M().SID, true, bodies, budget, changed)
			pending = pending || more || !ok
		}
		// Part-only updates may refer to messages evicted from the body window.
		// Hydrate their small headers in batches after closing the streaming cursor.
		var missing []string
		for mid, m := range state.Messages {
			if m.Role == "" {
				missing = append(missing, mid)
			}
		}
		const hydrateChunk = 200
		for start := 0; start < len(missing); start += hydrateChunk {
			chunk := missing[start:min(start+hydrateChunk, len(missing))]
			args := make([]any, 1, 1+len(chunk))
			args[0] = f.M().SID
			for _, mid := range chunk {
				args = append(args, mid)
			}
			q := `SELECT id, CASE WHEN octet_length(data)>8388608 THEN json_remove(data,'$.text','$.content') ELSE data END FROM message WHERE session_id=? AND id IN (?` +
				strings.Repeat(",?", len(chunk)-1) + `)`
			rows, err := db.Query(q, args...)
			if err != nil {
				continue
			}
			for rows.Next() {
				var mid string
				var raw []byte
				if rows.Scan(&mid, &raw) != nil {
					continue
				}
				*budget -= int64(len(raw))
				var doc opencode.TraceMessage
				if json.Unmarshal(raw, &doc) == nil {
					doc.ID = mid
					doc.Content = state.Messages[mid].Content
					opencode.NormalizeMessage(&doc, bodies)
					state.Put(doc)
					changed[mid] = true
				}
			}
			rows.Close()
		}
		for id, m := range state.Messages {
			if m.Role == "assistant" && changed[m.ParentID] && state.Messages[m.ParentID].Role == "user" {
				changed[id] = true
			}
		}
		for mid := range changed {
			m, ok := state.Messages[mid]
			if !ok || m.Role != "assistant" {
				continue
			}
			user := state.User(db, table, f.M().SID, m, bodies, budget)
			if user.ID == "" {
				continue
			}
			m.ParentID = user.ID
			spans := traceOpenCode(f.M().SID, []opencode.TraceMessage{user, m}, bodies)
			for i, span := range spans {
				if span.Parent != "" {
					continue
				}
				if prior, exists := state.Turns[user.ID]; exists {
					if prior.End.After(span.End) {
						span.End, span.Output = prior.End, prior.Output
					}
					span.Error = span.Error || prior.Error
				}
				state.Turns[user.ID] = span
				spans[i] = span
			}
			out = append(out, r.observations(snap, spans)...)
		}
		state.Trim()
	}
	for key := range r.snapshots {
		if strings.HasPrefix(key, "opencode:") && !seen[key] {
			delete(r.snapshots, key)
		}
	}
	return out, pending
}
