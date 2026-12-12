package droid

import (
	"encoding/json"
	"html"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/usage/sessions/store"

	"github.com/tidwall/gjson"
	"github.com/tidwall/jsonc"
	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/lazyre"
)

// FactoryDir is Droid's folder: $FACTORY_HOME_OVERRIDE/.factory, else
// ~/.factory.
func FactoryDir() string {
	home := strings.TrimSpace(appdir.Getenv("FACTORY_HOME_OVERRIDE"))
	if home == "" {
		home, _ = os.UserHomeDir()
	} else {
		home = store.ExpandHome(home)
	}
	return filepath.Join(home, ".factory")
}

type Start struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Title   string `json:"title"`
	Cwd     string `json:"cwd"`
	LastCwd string `json:"lastCwd"`
	Parent  string `json:"parent"`
	Calling string `json:"callingSessionId"`
	Forked  string `json:"forkedAtMessageId"`
}

type droidUsage struct {
	Input      int `json:"inputTokens"`
	Output     int `json:"outputTokens"`
	CacheWrite int `json:"cacheCreationTokens"`
	CacheRead  int `json:"cacheReadTokens"`
}

type Settings struct {
	Model string      `json:"model"`
	Usage *droidUsage `json:"tokenUsage"`
}

type Line struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Message struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// Text is a message's text: its content as a string, or its text
// blocks.
func Text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	json.Unmarshal(raw, &blocks)
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// droidPicked is what droid says, in the <system-notification> it puts
// after a prompt, of each skill the user called up by typing /<name> (or
// a builtin one droid ran for them); <skill filePath="…"> and
// <name>…</name> follow it, the name HTML-escaped.
const droidPicked = "selected the following skill for immediate execution"

// SlashSkills are the skills a prompt calls up by /<name>: one for
// each notification droid added. A /<name> no skill has gets none, and
// is sent as typed.
func SlashSkills(text string) []string {
	var out []string
	for rest := text; ; {
		i := strings.Index(rest, droidPicked)
		if i < 0 {
			return out
		}
		rest = rest[i+len(droidPicked):]
		j := strings.Index(rest, "<skill filePath=\"")
		if j < 0 {
			return out
		}
		rest = rest[j:]
		k := strings.Index(rest, "\">\n<name>")
		if k < 0 || strings.ContainsRune(rest[:k], '\n') {
			continue
		}
		rest = rest[k+len("\">\n<name>"):]
		name, after, ok := strings.Cut(rest, "</name>")
		if !ok || strings.ContainsRune(name, '\n') {
			continue
		}
		rest = after
		if name = strings.TrimSpace(html.UnescapeString(name)); name != "" {
			out = append(out, name)
		}
	}
}

// droidSlot is the tail droid gives a custom model's id made of its name
// ("custom:Kimi-K2-[Groq]-0").
var droidSlot = lazyre.New(`(-\[[^\]]*\])?-\d+$`)

// ModelName is a session's model as it is priced: a custom one
// ("custom:<id>") is the model its entry in droid's settings asks for —
// magpie's own are "<provider>/<model>" — else its id without droid's
// additions; Factory's own are as they are.
func ModelName(m string) string {
	if m == "" {
		return "droid"
	}
	if !strings.HasPrefix(m, "custom:") {
		return m
	}
	if raw, err := os.ReadFile(filepath.Join(FactoryDir(), "settings.json")); err == nil {
		of := ""
		gjson.GetBytes(jsonc.ToJSONInPlace(raw), "customModels").ForEach(func(_, v gjson.Result) bool {
			if v.Get("id").String() == m {
				of = v.Get("model").String()
				return false
			}
			return true
		})
		if of != "" {
			return of
		}
	}
	return droidSlot.ReplaceAllString(strings.TrimPrefix(m, "custom:"), "")
}
