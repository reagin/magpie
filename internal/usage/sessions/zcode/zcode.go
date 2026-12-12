package zcode

import (
	"os"
	"path/filepath"

	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// Dir is ZCode's folder, ~/.zcode, under Go's home. Its CLI's
// database stays there, USERPROFILE on Windows, even where the app keeps
// the rest under a HOME the user set (appdir.ZCodeHome): ZCode 3.14.3 for
// Windows, run with both, wrote cli\db\db.sqlite under USERPROFILE and
// v2 under HOME.
func Dir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".zcode")
}

func DB() string { return filepath.Join(Dir(), "cli", "db", "db.sqlite") }

// DBStore is ZCode's database: OpenCode's, with a session's title its own only
// when it was not the default one.
type DBStore struct{ opencode.DBStore }

func (s DBStore) Info(sid string) (store.OcInfo, bool) {
	var i store.OcInfo
	var source string
	err := s.DB.QueryRow(`SELECT id, COALESCE(parent_id, ''), directory, title, COALESCE(title_source, ''), time_created, time_updated FROM session WHERE id = ?`, sid).
		Scan(&i.ID, &i.ParentID, &i.Directory, &i.Title, &source, &i.Time.Created, &i.Time.Updated)
	if source == "default" {
		i.Title = ""
	}
	// the name the app shows, when it has one
	if t, ok := TaskOf(sid); ok && store.Title(t.Title) != "" && !opencode.DefaultTitle(store.Title(t.Title)) {
		i.Title = t.Title
	}
	return i, err == nil
}

// Copied says whether a message is a copy of one still in the database.
// ZCode copies a session's messages into another for a side chat on a
// selection, a fork and a checkpoint restored (ZCode 3.17's CLI): each
// copy gets an id and session of its own and keeps the original's time,
// model and tokens, and its metadata.forkOrigin names the message it was
// copied from, {sessionId, messageId}. The copy made no call, so its
// tokens are the original's, and counting both counted the session again
// on the day it ran (Sky, skyhuang1994: a side chat opened on 11-02 from a
// session of 10-31 put 0.42B more GLM-5.3 tokens on 10-31, where ZCode's
// own model_usage has none for it). A copy of a copy names the copy it
// was made from, so one copy is counted only when what it came from is
// gone: the session deleted, or never in this database. ZCode's own
// notices of a fork carry a forkOrigin of another shape, with no
// messageId, and are no copies.
func (s DBStore) Copied(m opencode.Message) bool {
	if m.Metadata == nil || m.Metadata.ForkOrigin == nil {
		return false
	}
	id := m.Metadata.ForkOrigin.MessageID
	if id == "" || id == m.ID {
		return false
	}
	var n int
	return s.DB.QueryRow(`SELECT COUNT(*) FROM message WHERE id = ?`, id).Scan(&n) == nil && n > 0
}
