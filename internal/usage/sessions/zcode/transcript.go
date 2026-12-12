package zcode

import "database/sql"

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
