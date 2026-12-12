package sessions

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/codex"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	codexstore "github.com/yetone/magpie/internal/usage/sessions/store"
)

// The Codex app (ChatGPT.app's Codex, 26.x) lists conversations from a
// catalog of its own, not from the rollouts: <CODEX_HOME>/sqlite/codex.db
// (codex-dev.db for a build whose BUILD_FLAVOR isn't "prod"), table
// local_thread_catalog, a row per host and thread. It fills the catalog
// from its app-server's thread/list, but once its first full sweep is done
// (local_thread_catalog_sync_state.last_full_reconciled_at) it only takes
// in threads updated since its watermark. A row leaves the catalog only on
// the app-server's thread/deleted or thread/archived notification
// (removeThreadFromCatalog), which Codex's own delete sends. A rollout
// magpie moved to its trash was no longer listed by the app-server
// (thread/list skips a thread whose rollout is gone), but its catalog row
// stayed, so the app went on listing it (zhuddan on Discord, Codex
// 26.1023).
//
// forgetCodexCatalog does what the app does on thread/deleted: the local
// host's row of a thread whose rollout is gone is deleted and
// catalog_revision raised, in one write transaction that waits for the
// app's own. Only threads Codex's state database names with a rollout
// under that Codex folder's sessions or archived_sessions, and neither it
// nor its packed twin there, are forgotten; a rollout that can't be
// looked at counts as there. The rows of a thread in magpie's trash are
// kept in its note, and Restore puts them back, since the app wouldn't
// take in a thread that old again.

// codexGoneThreads are the threads a Codex folder's state databases name
// whose rollout is gone from its sessions or archived_sessions.
func codexGoneThreads(home string) map[string]bool {
	gone := map[string]bool{}
	// Codex may write the path through the folder's real name (/private/var
	// for /var on macOS), so both spellings count
	var roots []string
	for _, h := range []string{filepath.Clean(home), codex.SameDirKey(home)} {
		roots = append(roots, filepath.Join(h, "sessions"), filepath.Join(h, "archived_sessions"))
	}
	for _, p := range codexStateDBs(home) {
		db, err := sql.Open("sqlite", codexstore.SQLiteURL(p, "mode=ro&_pragma=busy_timeout(2000)"))
		if err != nil {
			continue
		}
		rs, err := db.Query(`SELECT id, rollout_path FROM threads`)
		if err != nil {
			db.Close()
			continue
		}
		for rs.Next() {
			var id, path string
			if rs.Scan(&id, &path) != nil || !safeID.MatchString(id) || !filepath.IsAbs(path) {
				continue
			}
			path = filepath.Clean(path)
			if !inside(path, roots) || !strings.Contains(filepath.Base(path), id) {
				continue
			}
			if codex.Missing(path) && codex.Missing(rolloutTwin(path)) {
				gone[id] = true
			}
		}
		rs.Close()
		db.Close()
	}
	return gone
}

// forgetCodexCatalog takes the local host's catalog rows of the Codex
// folder's threads whose rollout is gone out of the Codex app's catalog,
// and says the rows it took out, by thread.
func forgetCodexCatalog(home string) (map[string][]codex.CatalogRow, error) {
	dbs := codex.CatalogDBs(home)
	if len(dbs) == 0 {
		return nil, nil
	}
	gone := codexGoneThreads(home)
	if len(gone) == 0 {
		return nil, nil
	}
	out := map[string][]codex.CatalogRow{}
	var first error
	for _, p := range dbs {
		if err := codex.ForgetIn(p, gone, out); err != nil && first == nil {
			first = err
		}
	}
	return out, first
}

// tidyCodexCatalog forgets, in each Codex folder, the catalog rows of the
// threads whose rollout is gone, and keeps the rows of those in magpie's
// trash in their notes. The caller holds mu.
func tidyCodexCatalog(homes []string) error {
	var first error
	took := map[string][]codex.CatalogRow{}
	seen := map[string]bool{}
	for _, h := range homes {
		if h == "" || seen[codex.SameDirKey(h)] {
			continue
		}
		seen[codex.SameDirKey(h)] = true
		rows, err := forgetCodexCatalog(h)
		if err != nil && first == nil {
			first = err
		}
		for id, rs := range rows {
			took[id] = append(took[id], rs...)
		}
	}
	if len(took) == 0 {
		return first
	}
	notes, _ := filepath.Glob(filepath.Join(TrashDir(), "codex", "*", manifest))
	for _, p := range notes {
		var t Trashed
		b, err := os.ReadFile(p)
		if err != nil || json.Unmarshal(b, &t) != nil || len(took[t.ID]) == 0 {
			continue
		}
		t.CodexCatalog = append(t.CodexCatalog, took[t.ID]...)
		if err := writeManifest(filepath.Dir(p), t); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// TidyCodexCatalog takes the Codex app's catalog rows of the threads whose
// rollout is gone out of it, once a run of magpie: those magpie deleted
// before it did so itself.
func TidyCodexCatalog() {
	if !Reads("codex") {
		return
	}
	codex.TidyOnce.Do(func() {
		store.Mu.Lock()
		defer store.Mu.Unlock()
		tidyCodexCatalog(CodexDirs())
	})
}
