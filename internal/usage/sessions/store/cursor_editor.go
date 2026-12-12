package store

import "database/sql"

// Cursor's editor stores older chats in cursorDiskKV, and newer chats as
// project transcripts. These are read only: cursor-agent cannot resume them.
// A chat the editor keeps can't be deleted from outside it: Cursor's own
// delete clears the chat from several stores in state.vscdb and from the
// list of chats it holds in memory and writes back while it runs. A
// transcript whose chat the editor no longer keeps (loose) is files of its
// own, and is deleted as a CLI chat's transcripts are (cursorEditorPaths).
type CursorEditorMeta struct {
	DB       *sql.DB `json:"-"`
	Revision string  `json:"-"`
	ID       string  `json:"composerId"`
	Name     string  `json:"name"`
	Created  int64   `json:"createdAt"`
	Updated  int64   `json:"lastUpdatedAt"`
	Headers  []struct {
		ID string `json:"bubbleId"`
	} `json:"fullConversationHeadersOnly"`
	Workspace struct {
		URI struct {
			Path string `json:"fsPath"`
		} `json:"uri"`
	} `json:"workspaceIdentifier"`
}
