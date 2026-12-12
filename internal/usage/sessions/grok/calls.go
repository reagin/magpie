package grok

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/platform/edit"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

const GatewayPrefix = "magpie/"

// CallsBegin starts a session's updates read from its start, with its
// summary: the model an empty modelUsage falls back to, and, for a fork,
// the time its source's lines were copied before.
func CallsBegin(st *store.CallFile, f store.File) {
	st.Session = filepath.Base(filepath.Dir(f.Path))
	c := &store.GrokCallCarry{}
	if m, ok := ReadSummary(f.M().Manifest); ok {
		c.Model = m.CurrentModel
		if m.Parent != "" {
			// what it copied from its source is older than it
			if at, err := time.Parse(time.RFC3339Nano, m.CreatedAt); err == nil {
				c.Since = at.Truncate(time.Second)
			}
		}
	}
	st.Grok = c
}

// CallsKept is whether st holds what reading on needs: a disk shard
// written before the carry was kept there does not, and its file is read
// whole again once it changes.
func CallsKept(st *store.CallFile) bool { return st.Grok != nil }

// CallLine reads one line of a session's updates: a turn_completed
// with usage is a call per model.
func CallLine(st *store.CallFile, b []byte) {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || len(b) > store.MaxLine {
		return
	}
	if bytes.Contains(b, User) {
		// the model the turn is asked on, for grokGateway
		if c := st.Grok; c != nil {
			if id := gjson.GetBytes(b, "params.update._meta.modelId").String(); id != "" {
				c.Asked = id
			}
		}
		return
	}
	if !bytes.Contains(b, Turn) {
		return
	}
	at := NumTS(b)
	if at.IsZero() {
		return
	}
	if c := st.Grok; c != nil && !c.Since.IsZero() && at.Before(c.Since) {
		return
	}
	var l Line
	if json.Unmarshal(b, &l) != nil {
		return
	}
	u := l.Params.Update
	if u.SessionUpdate != "turn_completed" || u.Usage == nil {
		return
	}
	if c := st.Grok; c != nil && grokGateway(cmp.Or(c.Asked, c.Model)) {
		return
	}
	add := func(model string, u Usage) {
		t := u.Tokens()
		if t.Zero() {
			return
		}
		st.Calls = append(st.Calls, store.Call{
			Agent:   "grok",
			Time:    at,
			Session: st.Session,
			Model:   st.Str(model),
			Tokens:  t,
		})
	}
	if len(u.Usage.ModelUsage) == 0 {
		var model string
		if c := st.Grok; c != nil {
			model = c.Model
		}
		add(cmp.Or(model, "grok"), u.Usage.Usage)
		return
	}
	for _, name := range slices.Sorted(maps.Keys(u.Usage.ModelUsage)) {
		add(name, u.Usage.ModelUsage[name])
	}
}

// grokGateway is whether a turn asked on model went through magpie's
// gateway: the model is one of the [model."magpie/…"] tables magpie writes
// in Grok Build's config.toml (internal/agent's grok.go), by the table's
// name or its model (Grok names the turn's model by the latter), or names
// magpie's prefix itself. A config.toml that can't be read tells nothing
// more than the prefix: magpie writes its tables there, so a Grok Build
// wired to magpie has one to read.
func grokGateway(model string) bool {
	if model == "" {
		return false
	}
	if strings.HasPrefix(model, GatewayPrefix) {
		return true
	}
	return gatewayModels()[model]
}

// gatewayModels are the models of magpie's tables in Grok Build's
// config.toml, read again only when it changes. What it gives is shared
// and must not be changed.
func gatewayModels() map[string]bool {
	m, _ := filememo.Read("sessions grok config", filepath.Join(Dir(), "config.toml"), func(b []byte) (map[string]bool, error) {
		var c struct {
			Model map[string]any `toml:"model"`
		}
		if err := edit.UnmarshalTOML(b, &c); err != nil {
			return nil, err
		}
		out := map[string]bool{}
		for name, t := range c.Model {
			id, ok := strings.CutPrefix(name, GatewayPrefix)
			if !ok {
				continue
			}
			out[id] = true
			// a table, or (as a hand edit may leave it) an array of them
			tables, _ := t.([]any)
			if m, ok := t.(map[string]any); ok {
				tables = []any{m}
			}
			for _, x := range tables {
				if m, ok := x.(map[string]any); ok {
					if v, _ := m["model"].(string); v != "" {
						out[v] = true
					}
				}
			}
		}
		return out, nil
	})
	return m
}
