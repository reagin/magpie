package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"
)

// Relocation moves an entire project within one Claude Code config
// directory. Token is the preview's fingerprint; an empty token only previews.
type Relocation struct {
	From  string `json:"from"`
	To    string `json:"to"`
	WSL   string `json:"wsl,omitempty"`
	Token string `json:"token,omitempty"`
}

type RelocationResult struct {
	From     string `json:"from"`
	To       string `json:"to"`
	WSL      string `json:"wsl,omitempty"`
	Sessions int    `json:"sessions"`
	Files    int    `json:"files"`
	Bytes    int64  `json:"bytes"`
	Token    string `json:"token"`
	Backup   string `json:"backup,omitempty"`
}

func ProjectName(p string) (string, error) {
	n := Slug(p)
	if len(n) > 200 {
		return "", errors.New("long hashed Claude project paths are not supported yet")
	}
	return n, nil
}

// Slug is p as Claude Code names a project folder after it, before it
// cuts a long one: each UTF-16 unit that isn't a letter or digit is "-".
func Slug(p string) string {
	var b strings.Builder
	for _, c := range utf16.Encode([]rune(p)) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			b.WriteByte(byte(c))
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func RelocationPaths(in Relocation) (string, string, error) {
	for _, p := range []string{in.From, in.To} {
		valid := filepath.IsAbs(p) && filepath.Clean(p) == p
		if in.WSL != "" {
			valid = path.IsAbs(p) && path.Clean(p) == p && !strings.Contains(p, `\`)
		}
		if !valid || strings.ContainsAny(p, "\x00\r\n") {
			return "", "", errors.New("use a clean absolute project path, without a trailing separator")
		}
	}
	from, err := ProjectName(in.From)
	if err != nil {
		return "", "", err
	}
	to, err := ProjectName(in.To)
	if err != nil {
		return "", "", err
	}
	if strings.EqualFold(from, to) {
		return "", "", errors.New("the project paths resolve to the same Claude storage directory")
	}
	return from, to, nil
}

type RelocationFile struct {
	Name string
	Mod  time.Time
	Mode fs.FileMode
}

func relocationCwd(cwd, from, to string) (string, bool) {
	if cwd == from {
		return to, true
	}
	for _, sep := range []string{"/", `\`} {
		if strings.HasPrefix(cwd, from+sep) {
			return to + strings.TrimPrefix(cwd, from), true
		}
	}
	return cwd, false
}

// Only top-level cwd metadata changes (and the folder of a /cd move's
// relocated line). Message/tool content and UUID links remain untouched,
// including historical absolute paths in tool arguments.
func RelocateJSONL(b []byte, from, to string, main bool) ([]byte, bool, error) {
	lines := bytes.Split(b, []byte("\n"))
	found := false
	sawCwd := false
	// the session's project: its first cwd, or the folder /cd last moved
	// it to (ccRelocated), whose lines before name the folder it left
	foreign, moved := "", false
	for i, line := range lines {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var row map[string]json.RawMessage
		if err := json.Unmarshal(line, &row); err != nil || row == nil {
			return nil, false, errors.New("invalid transcript JSON; repair it before relocating")
		}
		key := "cwd"
		if raw, ok := row["relocatedCwd"]; ok && string(row["type"]) == `"relocated"` {
			var cwd string
			if err := json.Unmarshal(raw, &cwd); err != nil {
				return nil, false, err
			}
			_, in := relocationCwd(cwd, from, to)
			if main {
				moved, foreign = true, ""
				if !in {
					foreign = cwd
				}
			}
			key = "relocatedCwd"
		}
		raw, ok := row[key]
		if !ok {
			continue
		}
		var cwd string
		if err := json.Unmarshal(raw, &cwd); err != nil {
			return nil, false, err
		}
		next, ok := relocationCwd(cwd, from, to)
		if main && !sawCwd && !moved && !ok {
			foreign = cwd
		}
		if key == "cwd" {
			sawCwd = true
		}
		if !ok {
			// A session may have visited other projects or a subagent worktree.
			continue
		}
		found = true
		row[key], _ = json.Marshal(next)
		lines[i], _ = json.Marshal(row)
	}
	if foreign != "" {
		return nil, false, fmt.Errorf("transcript contains a different project cwd %q", foreign)
	}
	return bytes.Join(lines, []byte("\n")), found, nil
}

func RelocateIndex(b []byte, source, dest, from, to string) ([]byte, error) {
	var index map[string]json.RawMessage
	if err := json.Unmarshal(b, &index); err != nil || index == nil {
		return nil, errors.New("invalid Claude sessions index")
	}
	if raw, ok := index["originalPath"]; ok {
		var p string
		if json.Unmarshal(raw, &p) != nil || p != from {
			return nil, errors.New("Claude sessions index belongs to another project")
		}
		index["originalPath"], _ = json.Marshal(to)
	}
	var entries []map[string]json.RawMessage
	if err := json.Unmarshal(index["entries"], &entries); err != nil {
		return nil, err
	}
	for _, entry := range entries {
		for key, pair := range map[string][2]string{
			"projectPath": {from, to}, "fullPath": {source, dest},
		} {
			raw, ok := entry[key]
			if !ok {
				continue
			}
			var p string
			if json.Unmarshal(raw, &p) != nil {
				return nil, fmt.Errorf("invalid index %s", key)
			}
			next, ok := relocationCwd(p, pair[0], pair[1])
			if !ok {
				return nil, fmt.Errorf("index %s is outside the source project", key)
			}
			entry[key], _ = json.Marshal(next)
		}
	}
	index["entries"], _ = json.Marshal(entries)
	return json.Marshal(index)
}

func PublishRelocation(source, dest, backup string) error {
	original, stage := filepath.Join(backup, "original"), filepath.Join(backup, "staged")
	if err := os.Rename(source, original); err != nil {
		return err
	}
	// Rename would replace an empty directory on Unix; refuse it explicitly.
	_, err := os.Lstat(dest)
	if errors.Is(err, os.ErrNotExist) {
		err = os.Rename(stage, dest)
	} else if err == nil {
		err = errors.New("target storage appeared during relocation")
	}
	if err != nil {
		restoreErr := os.Rename(original, source)
		return fmt.Errorf("relocation failed (backup: %s): %w", backup, errors.Join(err, restoreErr))
	}
	return nil
}
