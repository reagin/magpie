package sessions

import (
	"path/filepath"

	"github.com/yetone/magpie/internal/usage/sessions/codex"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

func codexTitleIndexPath() string { return filepath.Join(CodexDir(), "session_index.jsonl") }

// codexTitleOf is CodexTitles of one id at a time, for a pass that
// assembles every session (pricer): the index is looked at on the first
// ask only. A stat of it for each Codex session was ~60ms of a start's
// stats (#3493).
func codexTitleOf() func(id string) string {
	var path string
	var asked, loaded bool
	return func(id string) string {
		codex.Titles.Lock()
		defer codex.Titles.Unlock()
		// again only when another index was read since, in between
		if !asked || loaded && codex.Titles.Path != path {
			asked, path = true, codexTitleIndexPath()
			loaded = codex.LoadTitles(path)
		}
		if !loaded {
			return ""
		}
		return codex.Titles.Names[id]
	}
}

// CodexTitles reads only the append-only name index. It caches unchanged
// files and reads newly appended complete lines from the previous offset.
func CodexTitles(ids []string) map[string]string {
	if !store.Reads("codex") {
		return map[string]string{}
	}
	return codex.TitlesAt(codexTitleIndexPath(), ids)
}

// CodexTitleRecipients includes chats whose requests never crossed Magpie.
// They still count as conflicting recipients of a generated title.
func CodexTitleRecipients(digests []string) map[string][]codex.TitleApplication {
	out := map[string][]codex.TitleApplication{}
	if len(digests) == 0 || !store.Reads("codex") {
		return out
	}
	codex.Titles.Lock()
	defer codex.Titles.Unlock()
	if !codex.LoadTitles(codexTitleIndexPath()) || codex.Titles.Overflow {
		return out
	}
	for _, digest := range digests {
		for _, recipient := range codex.Titles.Recipients[digest] {
			out[recipient.ID] = append(out[recipient.ID], codex.TitleApplication{Digest: digest, Updated: recipient.Updated})
		}
	}
	return out
}
