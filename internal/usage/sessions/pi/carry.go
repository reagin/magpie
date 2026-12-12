package pi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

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
