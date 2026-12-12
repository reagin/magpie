package zcode

import "database/sql"

// ZCode keeps its conversations in OpenCode's tables, but reads its own
// database, and writes a message's id in the row and not in its JSON. Its
// parts are ordered by sequence, not by the time they were written, and a
// user message says where it came from (semantics.origin): a reminder the
// agent put in its own turn is a user row too, but not something the user
// said. This reader is the transcript half of what calls_zcode.go does for
// calls: the part decoder is opencode.TranscriptPart's, the rows here are
// ZCode's.

// A message's said is whether it was typed by the user, as opposed to one
// the agent put in its own turn: a todo reminder, a skill's listing, the
// environment, or the model's name. Every user row ZCode writes says where
// it came from (in one library: 34,348 real_user, 171,162 agent_runtime,
// 27 system, none without one), and only real_user is a turn. Every
// agent_runtime text part is synthetic as well, which the shared decoder
// already drops; the origin check is the belt-and-braces for a row that
// isn't, so an agent's words are never learned as the user's. A row with
// no semantics at all counts as not said: hiding a real prompt costs a
// turn, learning an injected one corrupts memory.

// MaxPart is the largest part's row decoded: a tool output or an
// inline image can be tens of megabytes, and the transcript's 400,000
// character budget is spent after decoding, so a row past this is read as
// nothing rather than allocated whole. OpenCode's file reader skips a line
// past maxLine for the same reason; a row this size never holds words a
// conversation needs.
const MaxPart = 8 << 20

// OrderBy is the column ZCode orders a table by: sequence, the order
// the conversation was had, then rowid as a tie-break (a fork can copy two
// rows with one sequence). It is sequence where the table has the column:
// ZCode's own tables do, and transcript_zcode_test.go adds it to the
// OpenCode-shaped fixture to test that path. The fixture zcMakeDB builds
// has no such column, and reads by rowid: that fallback is what an older
// database without sequence gets, and TestZCodeTranscriptWithoutSequence
// covers it. The table name is one of the two literals above, never
// anything a caller passes, so it is not a place a query can be built from.
func OrderBy(db *sql.DB, table string) string {
	var n int
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return "rowid"
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt any
		if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil && name == "sequence" {
			n++
		}
	}
	if n > 0 {
		return "sequence, rowid"
	}
	return "rowid"
}
