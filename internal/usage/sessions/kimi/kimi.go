package kimi

import (
	"bytes"
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"
	opencodestore "github.com/yetone/magpie/internal/usage/sessions/store"
)

// State is what state.json says of a session.
type State struct {
	Title         string          `json:"title"`
	TitleKind     string          `json:"titleKind"`
	IsCustomTitle *bool           `json:"isCustomTitle"`
	CustomTitle   string          `json:"customTitle"`
	Cwd           string          `json:"cwd"`
	WorkDir       string          `json:"workDir"`
	CreatedAt     json.RawMessage `json:"createdAt"`
	ForkedFrom    string          `json:"forkedFrom"`
}

// StateOf reads the state.json of the session a main wire file is in.
func StateOf(wire string) (State, bool) {
	var st State
	b, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(wire))), "state.json"))
	return st, err == nil && json.Unmarshal(b, &st) == nil
}

// Index is Kimi Code's session_index.jsonl, read again only when it
// changes. Kimi documents it (docs/en/configuration/data-locations.md): a
// line a session, {"sessionId","sessionDir","workDir"}, at the root of its
// home beside sessions/.
var Index struct {
	sync.Mutex
	Path     string
	Size     int64
	Modified time.Time
	WorkDirs map[string]string
}

// Names are the user's name for the session and Kimi's own, as Kimi's
// normalizeSessionTitle tells them apart.
func (st State) Names() (custom, named string) {
	switch {
	case st.Title != "" && st.IsCustomTitle != nil && *st.IsCustomTitle:
		return st.Title, ""
	case st.Title != "" && st.TitleKind == "custom" && st.IsCustomTitle == nil:
		return st.Title, ""
	case st.Title != "":
		return "", st.Title
	}
	return st.CustomTitle, ""
}

// Time is a state.json date: epoch ms, or an RFC 3339 string.
func Time(raw json.RawMessage) time.Time {
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return opencodestore.UnixMilli(n)
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		t, _ := time.Parse(time.RFC3339Nano, s)
		return t
	}
	return time.Time{}
}

type Wire struct {
	Type  string `json:"type"`
	Time  int64  `json:"time"`
	Model string `json:"model"`
	Usage *Usage `json:"usage"`
	Input []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"input"`
	Origin struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	Event struct {
		Type         string `json:"type"`
		Name         string `json:"name"`
		FinishReason string `json:"finishReason"`
	} `json:"event"`
}

var (
	Forked     = []byte(`"type":"forked"`)
	kimiCounts = [][]byte{UsageRecord, []byte(`"turn.prompt"`), []byte(`"step.end"`), []byte(`"tool.call"`)}
)

// Count counts one record of a wire file, none before since.
func Count(s *store.State, b []byte, since time.Time, main bool) {
	count := false
	for _, k := range kimiCounts {
		if bytes.Contains(b, k) {
			count = true
			break
		}
	}
	var r Wire
	if !count {
		// only its time: a light read of the rest
		var t struct {
			Time int64 `json:"time"`
		}
		if json.Unmarshal(b, &t) == nil {
			if at := opencodestore.UnixMilli(t.Time); !at.IsZero() && !at.Before(since) {
				s.Saw(at, main)
			}
		}
		return
	}
	if json.Unmarshal(b, &r) != nil {
		return
	}
	at := opencodestore.UnixMilli(r.Time)
	if at.IsZero() || at.Before(since) {
		return
	}
	s.Saw(at, main)
	switch r.Type {
	case "usage.record":
		if u := r.Usage; u != nil && u.InputOther >= 0 && u.Output >= 0 && u.InputCacheRead >= 0 && u.InputCacheCreation >= 0 {
			model := cmp.Or(strings.TrimPrefix(r.Model, Gateway), "kimi")
			s.UseAt(at, model, store.Tokens{Input: u.InputOther, Output: u.Output, CacheRead: u.InputCacheRead, CacheWrite: u.InputCacheCreation})
		}
	case "turn.prompt":
		if !main || r.Origin.Kind != "user" {
			return
		}
		s.Day(store.DateOf(at)).Prompts++
		if s.Title == "" {
			var text []string
			for _, p := range r.Input {
				if p.Type == "text" {
					text = append(text, p.Text)
				}
			}
			s.Title = store.Title(strings.Join(text, " "))
		}
	case "context.append_loop_event":
		switch r.Event.Type {
		case "step.end":
			if main && r.Event.FinishReason == "end_turn" {
				s.Day(store.DateOf(at)).Replies++
			}
		case "tool.call":
			s.Tool(at, r.Event.Name, "")
		}
	}
}
