package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"math"
	"strconv"
	"strings"
	"time"
)

type HermesDB struct {
	Db                        *sql.DB         `json:"-"`
	Sessions, Messages, Usage map[string]bool `json:"-"`
	Revision                  string          `json:"-"`
}

// Fingerprints is, for each session, what parseHermes reads of it in a few
// values: its sessions row, and over its messages and usage rows a count,
// the ids, and the sums of every read column's values or byte lengths. A
// row added, removed or rewritten in place (active and compacted flipped
// by a rewind or a compaction, a tool call's content filled in later)
// moves it. Any write moves the whole store's revision, and parsing every
// session again on each one read, de-duplicated and decoded every message
// Hermes ever kept, again and again while it ran (#2776); this reads only
// the tables' pages, in SQLite. A rewrite to text of the very same length,
// with no other column moving, is the one change it can miss. nil when any
// of it could not be read.
func (h *HermesDB) Fingerprints() map[string]string {
	if !h.Sessions["id"] {
		return nil
	}
	tx, err := h.Db.BeginTx(context.Background(), nil)
	if err != nil {
		return nil
	}
	defer tx.Rollback()
	parts := map[string][]string{}
	read := func(table, query string) bool {
		rows, err := tx.Query(query)
		if err != nil {
			return false
		}
		defer rows.Close()
		cols, err := rows.Columns()
		if err != nil {
			return false
		}
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for rows.Next() {
			if rows.Scan(ptrs...) != nil {
				return false
			}
			var b strings.Builder
			b.WriteString(table)
			b.WriteByte(':')
			for _, v := range vals[1:] {
				if v.Valid {
					b.WriteString(strconv.Quote(v.String))
				} else {
					b.WriteString("~")
				}
				b.WriteByte(',')
			}
			parts[vals[0].String] = append(parts[vals[0].String], b.String())
		}
		return rows.Err() == nil
	}
	// metadata()'s columns, as it reads them
	if !read("s", "SELECT id, "+HermesSelect(h.Sessions, []string{"title", "cwd", "model", "billing_provider"}, "''")+", "+
		HermesSelect(h.Sessions, []string{"started_at", "ended_at", "last_activity_at", "input_tokens", "output_tokens",
			"cache_read_tokens", "cache_write_tokens", "reasoning_tokens", "api_call_count"}, "0")+" FROM sessions") {
		return nil
	}
	column := func(cols map[string]bool, name string) string {
		if cols[name] {
			return name
		}
		return "NULL"
	}
	if h.Messages["session_id"] {
		q := []string{"session_id", "count(*)", "max(" + HermesExpr(h.Messages, "id", "rowid") + ")", "total(" + HermesExpr(h.Messages, "id", "rowid") + ")"}
		for _, c := range []string{"timestamp", "active", "compacted"} {
			q = append(q, "total("+column(h.Messages, c)+")")
		}
		for _, c := range []string{"role", "content", "tool_calls", "tool_call_id", "tool_name", "display_kind", "display_metadata"} {
			q = append(q, "total(octet_length("+column(h.Messages, c)+"))")
		}
		if !read("m", "SELECT "+strings.Join(q, ", ")+" FROM messages GROUP BY session_id") {
			return nil
		}
	}
	if h.Usage["session_id"] {
		q := []string{"session_id", "count(*)"}
		for _, c := range []string{"input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", "reasoning_tokens", "api_call_count", "last_seen"} {
			q = append(q, "total("+column(h.Usage, c)+")")
		}
		for _, c := range []string{"model", "billing_provider", "task"} {
			q = append(q, "total(octet_length("+column(h.Usage, c)+"))", "max("+column(h.Usage, c)+")", "min("+column(h.Usage, c)+")")
		}
		if !read("u", "SELECT "+strings.Join(q, ", ")+" FROM session_model_usage GROUP BY session_id") {
			return nil
		}
	}
	out := make(map[string]string, len(parts))
	for sid, p := range parts {
		sum := sha256.Sum256([]byte(strings.Join(p, "|")))
		out[sid] = "fp1:" + hex.EncodeToString(sum[:16])
	}
	return out
}

type hermesQuery interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func HermesExpr(cols map[string]bool, name, fallback string) string {
	if cols[name] {
		return "COALESCE(" + name + ", " + fallback + ")"
	}
	return fallback
}

func HermesSelect(cols map[string]bool, names []string, fallback string) string {
	parts := make([]string, len(names))
	for i, name := range names {
		parts[i] = HermesExpr(cols, name, fallback)
	}
	return strings.Join(parts, ", ")
}

func HermesTime(seconds float64) time.Time {
	if seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return time.Time{}
	}
	whole, fraction := math.Modf(seconds)
	return time.Unix(int64(whole), int64(fraction*1e9))
}

type hermesUsage struct {
	Model, upstream, task string
	Tokens
	reasoning, calls int
	Last             float64
}

func (h *HermesDB) Usages(q hermesQuery, sid string, fallback hermesUsage) ([]hermesUsage, error) {
	if !h.Usage["session_id"] || !h.Usage["model"] {
		return []hermesUsage{fallback}, nil
	}
	query := "SELECT " + HermesSelect(
		h.Usage,
		[]string{"model", "billing_provider", "task"},
		"''",
	) + ", " + HermesSelect(
		h.Usage,
		[]string{
			"input_tokens",
			"output_tokens",
			"cache_read_tokens",
			"cache_write_tokens",
			"reasoning_tokens",
			"api_call_count",
			"last_seen",
		},
		"0",
	) + " FROM session_model_usage WHERE session_id = ?"
	rows, err := q.Query(query, sid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []hermesUsage
	for rows.Next() {
		var u hermesUsage
		if err := rows.Scan(
			&u.Model,
			&u.upstream,
			&u.task,
			&u.Input,
			&u.Output,
			&u.CacheRead,
			&u.CacheWrite,
			&u.reasoning,
			&u.calls,
			&u.Last,
		); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		out = append(out, fallback)
	} else if h.Usage["task"] {
		// Auxiliary rows (task != '') are not included in Hermes's sessions
		// counters. Reconcile only against main-loop rows so an aux-only set
		// cannot hide the main total, while already attributed main usage is
		// subtracted exactly once.
		var main hermesUsage
		for _, u := range out {
			if u.task == "" {
				main.Tokens.Add(u.Tokens)
				main.reasoning += u.reasoning
				main.calls += u.calls
			}
		}
		residual := fallback
		residual.Input = max(0, fallback.Input-main.Input)
		residual.Output = max(0, fallback.Output-main.Output)
		residual.CacheRead = max(0, fallback.CacheRead-main.CacheRead)
		residual.CacheWrite = max(0, fallback.CacheWrite-main.CacheWrite)
		residual.reasoning = max(0, fallback.reasoning-main.reasoning)
		residual.calls = max(0, fallback.calls-main.calls)
		if !residual.Tokens.Zero() || residual.reasoning != 0 || residual.calls != 0 {
			out = append(out, residual)
		}
	}
	return out, nil
}

func (h *HermesDB) Metadata(q hermesQuery, sid string, s *State) (hermesUsage, error) {
	var u hermesUsage
	var start, end, last float64
	query := "SELECT " + HermesSelect(
		h.Sessions,
		[]string{"title", "cwd", "model", "billing_provider"},
		"''",
	) + ", " + HermesSelect(
		h.Sessions,
		[]string{
			"started_at",
			"ended_at",
			"last_activity_at",
			"input_tokens",
			"output_tokens",
			"cache_read_tokens",
			"cache_write_tokens",
			"reasoning_tokens",
			"api_call_count",
		},
		"0",
	) + " FROM sessions WHERE id = ?"
	err := q.QueryRow(query, sid).Scan(&s.Title, &s.Cwd, &u.Model, &u.upstream, &start, &end, &last, &u.Input, &u.Output, &u.CacheRead, &u.CacheWrite, &u.reasoning, &u.calls)
	s.Title = Title(s.Title)
	s.Start, s.Last = HermesTime(start), HermesTime(max(start, end, last))
	u.Last = max(start, end, last)
	return u, err
}

type HermesMessage struct {
	Role, Content, Tools string
	At                   float64
	ID                   int64
	// toolName and displayKind are the row's; reasoning is read only for
	// a transcript (eachMessageOf with words)
	ToolName, DisplayKind, Reasoning string
}

func (h *HermesDB) EachMessage(q hermesQuery, sid string, fn func(HermesMessage)) error {
	return h.EachMessageOf(q, sid, false, fn)
}

// EachMessageOf is eachMessage reading each assistant row's reasoning too
// when words is set, for a transcript.
func (h *HermesDB) EachMessageOf(q hermesQuery, sid string, words bool, fn func(HermesMessage)) error {
	if !h.Messages["session_id"] || !h.Messages["role"] {
		return nil
	}
	// Match Hermes's display identity, including NULL versus empty tool fields.
	// Content alone would collapse legitimate repeated turns and tool results.
	type identity struct {
		role, content, tools, toolID, toolName sql.NullString
		at                                     float64
	}
	column := func(name string) string {
		if h.Messages[name] {
			return name
		}
		return "NULL"
	}
	reasoning := "NULL"
	if words {
		// Hermes keeps an assistant's reasoning in reasoning, or in
		// reasoning_content where the provider named it so
		switch {
		case h.Messages["reasoning"] && h.Messages["reasoning_content"]:
			reasoning = "COALESCE(NULLIF(reasoning, ''), reasoning_content)"
		case h.Messages["reasoning"]:
			reasoning = "reasoning"
		case h.Messages["reasoning_content"]:
			reasoning = "reasoning_content"
		}
	}
	query := "SELECT " + strings.Join([]string{
		column("role"), column("content"), column("tool_calls"),
		column("tool_call_id"), column("tool_name"), column("display_kind"),
	}, ", ") + ", " + reasoning + ", " + HermesExpr(h.Messages, "timestamp", "0") +
		", " + HermesExpr(h.Messages, "active", "1") +
		", " + HermesExpr(h.Messages, "id", "rowid") +
		" FROM messages WHERE session_id = ?"
	if h.Messages["active"] {
		query += " AND (COALESCE(active, 1) != 0"
		if h.Messages["compacted"] {
			query += " OR COALESCE(compacted, 0) != 0"
		}
		query += ")"
	}
	if h.Messages["display_metadata"] {
		// Native display projections omit model-only scaffolding. Old schemas
		// have no metadata column, and malformed legacy JSON remains visible.
		query += " AND COALESCE(json_extract(CASE WHEN json_valid(display_metadata) THEN display_metadata ELSE '{}' END, '$.model_only'), 0) = 0"
	}
	query += " ORDER BY " + HermesExpr(h.Messages, "id", "rowid")
	rows, err := q.Query(query, sid)
	if err != nil {
		return err
	}
	defer rows.Close()
	type representative struct {
		message HermesMessage
		active  int
	}
	seen := map[identity]int{}
	var messages []representative
	for rows.Next() {
		var key identity
		var m HermesMessage
		var displayKind, thought sql.NullString
		var active int
		if err := rows.Scan(&key.role, &key.content, &key.tools, &key.toolID, &key.toolName, &displayKind, &thought, &key.at, &active, &m.ID); err != nil {
			return err
		}
		m.Role, m.Content, m.Tools, m.At = key.role.String, key.content.String, key.tools.String, key.at
		m.ToolName, m.DisplayKind, m.Reasoning = key.toolName.String, displayKind.String, thought.String
		if m.Role == "user" && key.content.Valid {
			key.content.String = hermesDisplayContent(m.Content, displayKind.String)
		}
		if i, ok := seen[key]; ok {
			current := messages[i]
			if active > current.active || active == current.active && m.ID > current.message.ID {
				messages[i] = representative{m, active}
			}
		} else {
			seen[key] = len(messages)
			messages = append(messages, representative{m, active})
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// A copied tail retains its first row's place, even if its selected live
	// representative was inserted after later turns in another generation.
	for _, r := range messages {
		fn(r.message)
	}
	return nil
}
