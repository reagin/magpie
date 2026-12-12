package sessions

// Carrying a conversation over from and to OpenCode (@Crayon_CN on X).
//
// Read: OpenCode 2's session_message rows in their order, or OpenCode 1's
// messages and parts (the database's or the storage folder's). A prompt's
// words and its pasted images (a file whose mime is an image, kept inline
// as base64), an answer's text, and a tool part's call with its state: the
// output its content says, or the error. The shell tool (shell in
// OpenCode 2, bash in 1) is carried as a shell command, its workdir with
// it; a `!` command the user ran (a "shell" row) too. A completed
// compaction stands for what came before it: its summary, as OpenCode
// replays it. Reasoning, synthetic and system rows (OpenCode's own words)
// and a skill's text stay behind.
//
// Written: OpenCode keeps its sessions in its database, written by OpenCode
// alone, so the conversation is handed to OpenCode's own importer,
// `opencode session import --standalone --directory <cwd> <file>`
// (OpenCode 2, packages/cli/src/commands/handlers/session/import.ts), in
// the form its export makes (packages/schema/src/session-transfer.ts): the
// session, then each message in order. The ids are new ones minted as
// OpenCode mints them (packages/schema/src/identifier.ts), as the importer
// turns away an id it has. A shell command is its shell tool's call and
// result; any other call is the words the agent said. No tokens or cost are
// written, so nothing counts as spent, and no model is set on the session,
// so OpenCode picks its own when it goes on.

import (
	"github.com/yetone/magpie/internal/usage/sessions/opencode"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// ---- reading OpenCode

// openCodeCarryItems reads an OpenCode session from the store the listing
// chose, as openCodeTranscript does.
func openCodeCarryItems(s store.Session) ([]store.CarryItem, error) {
	store.ChangeMu.RLock()
	defer store.ChangeMu.RUnlock()
	store.Mu.Lock()
	release := store.UseDBs()
	files := openCodeFiles()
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
		if v, ok := f.M().Oc.(ocV2DB); ok {
			return opencode.V2CarryItems(v.db, s.ID)
		}
		return opencode.V1CarryItems(f.M().Oc, s.ID), nil
	}
	return nil, store.ErrNoTranscript
}

// ---- writing OpenCode
