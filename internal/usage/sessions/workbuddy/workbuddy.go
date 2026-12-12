package workbuddy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/usage/sessions/store"
	pistore "github.com/yetone/magpie/internal/usage/sessions/store"
)

// Dir is WorkBuddy's folder: $WORKBUDDY_CONFIG_DIR, else ~/.workbuddy.
func Dir() string {
	if d := strings.TrimSpace(appdir.Getenv("WORKBUDDY_CONFIG_DIR")); d != "" {
		return pistore.ExpandHome(d)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".workbuddy")
}

// AIDir is WorkBuddy AI's folder, the international build's
// (www.workbuddy.ai): ~/.workbuddy-ai, its cli/product.json's
// dataFolderName, as internal/agent's workbuddy.go wires it.
func AIDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".workbuddy-ai")
}

// CodebuddyIn is whether CodeBuddy Code's folder is WorkBuddy's
// ($CODEBUDDY_CONFIG_DIR set to ~/.workbuddy, or a link to it). Its sessions
// are then read once, as WorkBuddy's: read as both, each was listed and
// counted twice, and one refresh took each path twice (#2932).
func CodebuddyIn() bool { return SameFolder(CodeBuddyDir(), Dir()) }

// SameFolder is whether a and b are one folder on disk, however each is
// spelled (a link, a letter's case where the disk ignores it). A folder
// that can't be read is no other.
func SameFolder(a, b string) bool {
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

// IsBuddy is whether agent keeps its sessions the way WorkBuddy does: its
// own, WorkBuddy AI's, or CodeBuddy Code's.
func IsBuddy(agent string) bool {
	return agent == "workbuddy" || agent == "workbuddy-ai" || agent == "codebuddy"
}

// wbDetails are the details of a count WorkBuddy wrote down: a list of them
// (inputTokensDetails: [{cached_tokens}]), or one.
type wbDetails []map[string]int

func (d *wbDetails) UnmarshalJSON(b []byte) error {
	var list []map[string]int
	if json.Unmarshal(b, &list) == nil {
		*d = list
		return nil
	}
	var one map[string]int
	if json.Unmarshal(b, &one) == nil {
		*d = wbDetails{one}
	}
	return nil
}

func (d wbDetails) Sum(key string) int {
	n := 0
	for _, m := range d {
		n += m[key]
	}
	return n
}

type Line struct {
	Type         string          `json:"type"`
	Role         string          `json:"role"`
	ID           string          `json:"id"`
	Cwd          string          `json:"cwd"`
	SessionID    string          `json:"sessionId"`
	AITitle      string          `json:"aiTitle"`
	CustomTitle  string          `json:"customTitle"`
	Content      json.RawMessage `json:"content"`
	ProviderData struct {
		MessageID    string `json:"messageId"`
		Model        string `json:"model"`
		RequestModel string `json:"requestModelId"`
		Usage        *struct {
			Input         int       `json:"inputTokens"`
			Output        int       `json:"outputTokens"`
			InputDetails  wbDetails `json:"inputTokensDetails"`
			OldInput      int       `json:"input_tokens"`
			OldOutput     int       `json:"output_tokens"`
			OldDetails    wbDetails `json:"input_tokens_details"`
			CacheWrite    int       `json:"cacheCreationTokens"`
			OldCacheWrite int       `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"providerData"`
}

var (
	Usage = []byte(`"usage"`)
	Title = []byte(`-title"`)
	User  = []byte(`"role":"user"`)
	Cwd   = []byte(`"cwd":"`)
	Scene = lazyre.New(`^@[\w-]+:\S*$`)
)

// Prompt is the words typed in a user message: its input_text blocks,
// less what WorkBuddy put in beside them (<system-reminder>…, @scene:…),
// or a block's <user_query> when WorkBuddy wrote both in one (Typed).
func Prompt(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		if typed, _, ok := Typed(text); ok {
			return store.Title(typed)
		}
		if strings.HasPrefix(strings.TrimSpace(text), "<") {
			return ""
		}
		return store.Title(text)
	}
	var blocks []struct{ Type, Text string }
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		t := strings.TrimSpace(b.Text)
		if b.Type != "input_text" && b.Type != "text" {
			continue
		}
		if typed, _, ok := Typed(t); ok {
			t = typed
		} else if strings.HasPrefix(t, "<") || Scene.MatchString(t) {
			continue
		}
		if t != "" {
			parts = append(parts, t)
		}
	}
	return store.Title(strings.Join(parts, " "))
}

// Meta fills in a session's cwd from its meta file, for the lines
// that name none.
func Meta(s *store.State, path string) {
	b, err := os.ReadFile(strings.TrimSuffix(path, ".jsonl") + ".meta.json")
	if err != nil {
		return
	}
	var m struct {
		Cwd string `json:"cwd"`
	}
	if json.Unmarshal(b, &m) == nil {
		s.Cwd = m.Cwd
	}
}
