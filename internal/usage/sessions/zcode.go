package sessions

import (
	"github.com/yetone/magpie/internal/usage/sessions/store"
	"github.com/yetone/magpie/internal/usage/sessions/zcode"
)

// ZCode's CLI, OpenCode made over, keeps its sessions in OpenCode's tables
// in a database of its own, ~/.zcode/cli/db/db.sqlite: a session row with
// how its title came about (title_source), and its messages and parts as
// JSON documents. A message counts as OpenCode's does but for its tokens,
// the AI SDK's: input with the cache in it, output with the reasoning. Its
// model is modelId (the older ones say modelID too), and a user message
// says who it is from (semantics.origin), a prompt typed a real_user's. A
// subagent's work is a session whose parent is the one it ran in, as in
// OpenCode. ZCode is a desktop app: no command picks a session up again.

func zcodeFiles() []store.File {
	if !store.Reads("zcode") {
		return nil
	}
	if db := zcode.DB(); store.FileExists(db) {
		return openCodeDBFiles("zcode", db)
	}
	return nil
}
