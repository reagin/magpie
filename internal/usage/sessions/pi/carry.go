package pi

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/usage/sessions/store"

	"github.com/tidwall/jsonc"
)

// Pi's words for a summary it gives its model (Pi 1.7 core/messages.js).
const (
	CompactionPrefix = "The conversation history before this point was compacted into the following summary:\n\n<summary>\n"
	CompactionSuffix = "\n</summary>"
	BranchPrefix     = "The following is a summary of a branch that this conversation came back from:\n\n<summary>\n"
	BranchSuffix     = "</summary>"
)

type CarryEntry struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	ParentID  string          `json:"parentId"`
	Timestamp string          `json:"timestamp"`
	Summary   string          `json:"summary"`          // compaction, branch_summary
	FirstKept string          `json:"firstKeptEntryId"` // compaction
	TargetID  string          `json:"targetId"`         // context_edit
	Replace   json.RawMessage `json:"replacement"`      // context_edit
	Message   *CarryMessage   `json:"message"`
}

type CarryMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCallID string          `json:"toolCallId"`
	IsError    bool            `json:"isError"`
	// a bashExecution's: the user's `!command`
	Command            string `json:"command"`
	Output             string `json:"output"`
	ExitCode           *int   `json:"exitCode"`
	Cancelled          bool   `json:"cancelled"`
	Truncated          bool   `json:"truncated"`
	ExcludeFromContext bool   `json:"excludeFromContext"`
}

type CarryBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Data      string          `json:"data"`
	MimeType  string          `json:"mimeType"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// FolderName is Pi's folder of a working directory's sessions
// (getDefaultSessionDirPath): --<the path, its leading / gone, / \ and :
// as ->--.
func FolderName(cwd string) string {
	p := cwd
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		p = p[1:]
	}
	return "--" + strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(p) + "--"
}

// ModelChoice is the model Pi's settings go on with: the folder's
// .pi/settings.json's, else Pi's own; "" for none.
func ModelChoice(cwd string) (provider, model string) {
	for _, p := range []string{filepath.Join(cwd, ".pi", "settings.json"), filepath.Join(Dir(), "settings.json")} {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var s struct {
			Provider string `json:"defaultProvider"`
			Model    string `json:"defaultModel"`
		}
		if json.Unmarshal(jsonc.ToJSON(b), &s) != nil {
			continue
		}
		if provider == "" {
			provider = s.Provider
		}
		if model == "" {
			model = s.Model
		}
		if provider != "" && model != "" {
			return provider, model
		}
	}
	return "", ""
}

// OmpFolderName is omp's folder of a working directory's sessions
// (getDefaultSessionDirName in omp's session-paths.ts): in the temp folder
// -tmp-<the rest>, in the home folder -<the rest>, else Pi's name; / \ and
// : as -, symbolic links followed.
func OmpFolderName(cwd string) string {
	real := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	c := real(cwd)
	under := func(root string) (string, bool) {
		rel, err := filepath.Rel(real(root), c)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return "", false
		}
		if rel == "." {
			rel = ""
		}
		return strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(rel), true
	}
	if rel, ok := under(os.TempDir()); ok {
		if rel == "" {
			return "-tmp"
		}
		return "-tmp-" + rel
	}
	if home, err := os.UserHomeDir(); err == nil {
		if rel, ok := under(home); ok {
			return "-" + rel
		}
	}
	return FolderName(cwd)
}

// CarryItems reads the branch a Pi or omp session is on.
func CarryItems(path string) ([]store.CarryItem, error) {
	byID := map[string]*CarryEntry{}
	leaf := ""
	err := store.EachLine(path, func(b []byte) {
		var e CarryEntry
		if json.Unmarshal(b, &e) != nil || e.ID == "" || e.Type == "session" || e.Type == "title" {
			return
		}
		byID[e.ID], leaf = &e, e.ID
	})
	if err != nil {
		return nil, err
	}
	var branch []*CarryEntry
	for id, n := leaf, 0; id != "" && n <= len(byID); n++ {
		e, ok := byID[id]
		if !ok {
			break
		}
		branch = append(branch, e)
		id = e.ParentID
	}
	for i, j := 0, len(branch)-1; i < j; i, j = i+1, j-1 {
		branch[i], branch[j] = branch[j], branch[i]
	}
	context := branch
	last := -1
	for i, e := range branch {
		if e.Type == "compaction" {
			last = i
		}
	}
	if last >= 0 {
		c := branch[last]
		context = []*CarryEntry{c}
		kept := false
		for _, e := range branch[:last] {
			if e.ID == c.FirstKept {
				kept = true
			}
			if kept && !(e.Message != nil && e.Type == "message" && e.Message.Role == "system") {
				context = append(context, e)
			}
		}
		context = append(context, branch[last+1:]...)
	}
	edits := map[string]json.RawMessage{}
	for _, e := range context {
		if e.Type == "context_edit" && e.TargetID != "" {
			edits[e.TargetID] = e.Replace
		}
	}
	var items []store.CarryItem
	for i, e := range context {
		at, _ := time.Parse(time.RFC3339Nano, e.Timestamp)
		switch e.Type {
		case "compaction":
			// an older one kept among the entries is not said again
			if i == 0 && e.Summary != "" {
				items = append(items, store.CarryItem{Kind: "user", Text: CompactionPrefix + e.Summary + CompactionSuffix, Time: at})
			}
		case "branch_summary":
			if e.Summary != "" {
				items = append(items, store.CarryItem{Kind: "user", Text: BranchPrefix + e.Summary + BranchSuffix, Time: at})
			}
		case "message":
			if e.Message == nil {
				continue
			}
			m := *e.Message
			if r, ok := edits[e.ID]; ok {
				if len(r) == 0 || string(r) == "null" {
					continue
				}
				var rep struct {
					Content json.RawMessage `json:"content"`
				}
				if json.Unmarshal(r, &rep) == nil && len(rep.Content) > 0 {
					m.Content = rep.Content
				}
			}
			items = append(items, messageItems(m, at)...)
		}
	}
	return items, nil
}

// messageItems are what a message said.
func messageItems(m CarryMessage, at time.Time) []store.CarryItem {
	switch m.Role {
	case "user":
		var s string
		if json.Unmarshal(m.Content, &s) == nil {
			if strings.TrimSpace(s) == "" {
				return nil
			}
			return []store.CarryItem{{Kind: "user", Text: s, Time: at}}
		}
		var blocks []CarryBlock
		json.Unmarshal(m.Content, &blocks)
		it := store.CarryItem{Kind: "user", Time: at}
		var texts []string
		for _, b := range blocks {
			switch b.Type {
			case "text":
				texts = append(texts, b.Text)
			case "image":
				if b.Data != "" && b.MimeType != "" {
					it.Images = append(it.Images, "data:"+b.MimeType+";base64,"+b.Data)
				}
			}
		}
		it.Text = strings.Join(texts, "\n")
		if strings.TrimSpace(it.Text) == "" && len(it.Images) == 0 {
			return nil
		}
		return []store.CarryItem{it}
	case "assistant":
		var s string
		if json.Unmarshal(m.Content, &s) == nil {
			if strings.TrimSpace(s) == "" {
				return nil
			}
			return []store.CarryItem{{Kind: "assistant", Text: s, Time: at}}
		}
		var blocks []CarryBlock
		json.Unmarshal(m.Content, &blocks)
		var out []store.CarryItem
		for _, b := range blocks {
			switch b.Type {
			case "text":
				if strings.TrimSpace(b.Text) != "" {
					out = append(out, store.CarryItem{Kind: "assistant", Text: b.Text, Time: at})
				}
			case "toolCall":
				it := store.CarryItem{Kind: "call", Name: b.Name, ID: b.ID, Input: store.Pretty(b.Arguments), Time: at}
				if b.Name == "bash" {
					var a struct {
						Command string `json:"command"`
					}
					if json.Unmarshal(b.Arguments, &a) == nil {
						it.Shell = a.Command
					}
				}
				out = append(out, it)
			}
		}
		return out
	case "toolResult":
		return []store.CarryItem{{Kind: "result", ID: m.ToolCallID, Text: store.ResultText(m.Content), IsError: m.IsError, Time: at}}
	case "bashExecution":
		if m.ExcludeFromContext {
			return nil
		}
		// as Pi's bashExecutionToText tells the model
		text := "Ran `" + m.Command + "`\n"
		if m.Output != "" {
			text += "```\n" + m.Output + "\n```"
		} else {
			text += "(no output)"
		}
		if m.Cancelled {
			text += "\n\n(command cancelled)"
		} else if m.ExitCode != nil && *m.ExitCode != 0 {
			text += "\n\nCommand exited with code " + strconv.Itoa(*m.ExitCode)
		}
		if m.Truncated {
			text += "\n\n[Output truncated]"
		}
		return []store.CarryItem{{Kind: "user", Text: text, Time: at}}
	}
	return nil
}

// EntryIDs mints entry ids as Pi and omp do: 8 hex digits, none twice.
func EntryIDs() func() string {
	seen := map[string]bool{}
	return func() string {
		for {
			e := store.RandHex(4)
			if !seen[e] {
				seen[e] = true
				return e
			}
		}
	}
}

// FileName is a session file's name, <time>_<id>.jsonl, the time as Pi
// writes it (an ISO time, : and . as -).
func FileName(now time.Time, id string) string {
	return strings.NewReplacer(":", "-", ".", "-").Replace(store.CarryStamp(now, now)) + "_" + id + ".jsonl"
}

// OmpTitleSlot is omp's first line: the title in a line of 256 bytes
// (newline included), padded with spaces, so omp can rewrite it in place
// (session-title-slot.ts).
func OmpTitleSlot(title, updatedAt string) ([]byte, error) {
	const slot = 256
	line := func(t, pad string) []byte {
		return store.JSONLine(store.Obj("type", "title", "v", 1, "title", t, "source", "auto", "updatedAt", updatedAt, "pad", pad))
	}
	for len(line(title, ""))+1 > slot && title != "" {
		_, n := utf8.DecodeLastRuneInString(title)
		title = title[:len(title)-n]
	}
	b := line(title, "")
	if len(b)+1 > slot {
		return nil, errors.New("omp's title line doesn't fit")
	}
	return line(title, strings.Repeat(" ", slot-1-len(b))), nil
}
