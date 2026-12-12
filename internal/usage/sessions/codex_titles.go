package sessions

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"hash"
	"os"
	"path/filepath"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/codex"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

func codexTitleIndexPath() string { return filepath.Join(CodexDir(), "session_index.jsonl") }
func parseCodexTitleRow(b []byte) (id, name string, updated time.Time, ok bool) {
	i := store.SkipJSONSpace(b, 0)
	if i >= len(b) || b[i] != '{' {
		return "", "", time.Time{}, false
	}
	i = store.SkipJSONSpace(b, i+1)
	if i < len(b) && b[i] == '}' {
		return "", "", time.Time{}, store.SkipJSONSpace(b, i+1) == len(b)
	}
	var updatedRaw []byte
	var updatedStr string
	hasUpdated := false
	for {
		key, next, kok := store.ScanPlainJSONKey(b, i)
		if !kok {
			return "", "", time.Time{}, false
		}
		i = store.SkipJSONSpace(b, next)
		if i >= len(b) || b[i] != ':' {
			return "", "", time.Time{}, false
		}
		i = store.SkipJSONSpace(b, i+1)
		switch string(key) {
		case "id":
			i, kok = store.ParseStrictJSONString(b, i, false, &id)
		case "thread_name":
			i, kok = store.ParseStrictJSONString(b, i, false, &name)
		case "updated_at":
			if i+4 <= len(b) && string(b[i:i+4]) == "null" {
				i += 4
				hasUpdated = false
				updatedRaw = nil
				updatedStr = ""
				kok = true
			} else if i < len(b) && b[i] == '"' {
				if end := bytes.IndexByte(b[i+1:], '"'); end >= 0 && bytes.IndexByte(b[i+1:i+1+end], '\\') < 0 {
					updatedRaw = b[i+1 : i+1+end]
					updatedStr = ""
					hasUpdated = true
					i += end + 2
					kok = true
				} else {
					updatedRaw = nil
					i, kok = store.ParseStrictJSONString(b, i, false, &updatedStr)
					hasUpdated = true
				}
			} else {
				kok = false
			}
		default:
			if store.EqFoldASCIIStr(key, "id") || store.EqFoldASCIIStr(key, "thread_name") || store.EqFoldASCIIStr(key, "updated_at") {
				return "", "", time.Time{}, false
			}
			i, kok = store.SkipStrictJSONVal(b, i, 1)
		}
		if !kok {
			return "", "", time.Time{}, false
		}
		i = store.SkipJSONSpace(b, i)
		if i >= len(b) {
			return "", "", time.Time{}, false
		}
		if b[i] == ',' {
			i = store.SkipJSONSpace(b, i+1)
			continue
		}
		if b[i] == '}' {
			if store.SkipJSONSpace(b, i+1) != len(b) {
				return "", "", time.Time{}, false
			}
			break
		}
		return "", "", time.Time{}, false
	}
	if hasUpdated {
		if updatedRaw != nil {
			if t, tok := codex.ParseFastRFC3339(updatedRaw); tok {
				return id, name, t, true
			}
			updatedStr = string(updatedRaw)
		}
		t, err := time.Parse(time.RFC3339, updatedStr)
		if err != nil {
			return "", "", time.Time{}, false
		}
		updated = t
	}
	return id, name, updated, true
}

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
			loaded = loadCodexTitles(path)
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
	return codexTitlesAt(codexTitleIndexPath(), ids)
}
func codexTitlesAt(path string, ids []string) map[string]string {
	out := make(map[string]string)
	if len(ids) == 0 {
		return out
	}
	codex.Titles.Lock()
	defer codex.Titles.Unlock()
	if !loadCodexTitles(path) {
		return out
	}
	for _, id := range ids {
		if name := codex.Titles.Names[id]; name != "" {
			out[id] = name
		}
	}
	return out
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
	if !loadCodexTitles(codexTitleIndexPath()) || codex.Titles.Overflow {
		return out
	}
	for _, digest := range digests {
		for _, recipient := range codex.Titles.Recipients[digest] {
			out[recipient.ID] = append(out[recipient.ID], codex.TitleApplication{Digest: digest, Updated: recipient.Updated})
		}
	}
	return out
}

// Caller holds codex.Titles. Truncation, replacement or same-size rewriting
// rebuilds the cache; an incomplete last line waits for the next append.
func loadCodexTitles(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if codex.Titles.Path == path && codex.Titles.Size == info.Size() && codex.Titles.Modified.Equal(info.ModTime()) {
		return true
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	appendOnly := codex.Titles.Path == path && codex.Titles.File != nil && os.SameFile(codex.Titles.File, info) && info.Size() > codex.Titles.Size
	if !appendOnly {
		hint := min(max(int(info.Size()/120), 16), codex.TitleApplicationLimit)
		codex.Titles.Offset = 0
		codex.Titles.Names = make(map[string]string, hint)
		// only renames from the last 31 days go in these two, often a
		// fifth of the chats or less: sized for every chat they held
		// ~5 MB of empty room for 16k chats
		codex.Titles.Last = make(map[string]codex.TitleApplication)
		codex.Titles.Recipients = make(map[string][]codex.TitleRecipient)
		codex.Titles.Writes, codex.Titles.Overflow = 0, false
	}
	if _, err := file.Seek(codex.Titles.Offset, 0); err != nil {
		return false
	}
	scan := bufio.NewScanner(file)
	scan.Buffer(make([]byte, 4096), 1<<20)
	offset := codex.Titles.Offset
	scan.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			offset += int64(i + 1)
			return i + 1, data[:i], nil
		}
		return 0, nil, nil // never commit an unterminated row
	})
	cutoff := time.Now().AddDate(0, 0, -31)
	var fpHash hash.Hash
	fpChecked := false
	for scan.Scan() {
		line := scan.Bytes()
		id, rawName, updated, ok := parseCodexTitleRow(line)
		if !ok {
			var row struct {
				ID      string    `json:"id"`
				Name    string    `json:"thread_name"`
				Updated time.Time `json:"updated_at"`
			}
			if json.Unmarshal(line, &row) != nil {
				continue
			}
			id, rawName, updated = row.ID, row.Name, row.Updated
		}
		if id == "" {
			continue
		}
		name := codex.CollapseTitleSpaces(rawName)
		if name == "" {
			continue
		}
		short := name
		if len(name) > 200 {
			chars := []rune(name)
			if len(chars) > 200 {
				short = string(chars[:200])
			}
		}
		codex.Titles.Names[id] = short
		if updated.Before(cutoff) || codex.Titles.Overflow {
			continue
		}
		if !fpChecked {
			fpChecked = true
			if key := codex.TitleKey(); len(key) > 0 {
				fpHash = hmac.New(sha256.New, key)
			}
		}
		a := codex.TitleApplication{Digest: codex.FingerprintWithHash(fpHash, "title", name), Updated: updated}
		prev, seen := codex.Titles.Last[id]
		if seen && prev == a {
			continue
		}
		if codex.Titles.Writes >= codex.TitleApplicationLimit {
			codex.Titles.Overflow = true
			codex.Titles.Last = nil
			codex.Titles.Recipients = nil
			continue
		}
		codex.Titles.Last[id] = a
		codex.Titles.Recipients[a.Digest] = append(codex.Titles.Recipients[a.Digest], codex.TitleRecipient{ID: id, Updated: a.Updated})
		codex.Titles.Writes++
	}
	if scan.Err() != nil {
		codex.Titles.Path = ""
		return false
	}
	codex.Titles.Path, codex.Titles.Size, codex.Titles.Modified, codex.Titles.File, codex.Titles.Offset = path, info.Size(), info.ModTime(), info, offset
	return true
}
