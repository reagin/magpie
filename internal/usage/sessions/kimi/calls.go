package kimi

import (
	"bytes"
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// CodeDir is Kimi Code's folder: $KIMI_CODE_HOME, else ~/.kimi-code, as
// internal/agent's KimiDir finds the new Kimi Code's (which this package
// cannot import). The old Python kimi-cli's ~/.kimi has no usage records.
func CodeDir() string {
	if d := strings.TrimSpace(appdir.Getenv("KIMI_CODE_HOME")); d != "" {
		return store.ExpandHome(d)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".kimi-code")
}

func Sessions() string { return filepath.Join(CodeDir(), "sessions") }

// Gateway is how the model of a call to magpie's entry begins.
const Gateway = "magpie/"

type Usage struct {
	InputOther         int `json:"inputOther"`
	Output             int `json:"output"`
	InputCacheRead     int `json:"inputCacheRead"`
	InputCacheCreation int `json:"inputCacheCreation"`
}

type Record struct {
	Type    string `json:"type"`
	AgentID string `json:"agentId"`
	Model   string `json:"model"`
	Usage   *Usage `json:"usage"`
	Time    int64  `json:"time"`
}

var UsageRecord = []byte(`"usage.record"`)

// CallKey is what tells one call from another across sessions: a fork
// repeats its parent's records byte for byte.
func CallKey(agent string, t int64, model string, u Usage) string {
	return "kimi:" + agent + ":" + strconv.FormatInt(t, 10) + ":" + model + ":" +
		strconv.Itoa(u.InputOther) + "/" + strconv.Itoa(u.Output) + "/" +
		strconv.Itoa(u.InputCacheRead) + "/" + strconv.Itoa(u.InputCacheCreation)
}

// CallsBegin starts an agent's wire file read from its start. Kimi Code
// only appends to it, each record a line of its own, so readCalls reads one
// that grew on from where it left off (lineCallReaders).
func CallsBegin(st *store.CallFile, f store.File) {
	st.Session = strings.TrimPrefix(f.Key, "kimi:")
}

// CallLine reads one line of an agent's wire file: a usage.record is a
// call.
func CallLine(st *store.CallFile, b []byte) {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || len(b) > store.MaxLine || !bytes.Contains(b, UsageRecord) {
		return
	}
	var rec Record
	if json.Unmarshal(b, &rec) != nil {
		return
	}
	if c, ok := kimiCall(st, filepath.Base(filepath.Dir(st.Path)), rec); ok {
		st.Calls = append(st.Calls, c)
	}
}

// kimiCall is a usage.record as a call.
func kimiCall(st *store.CallFile, agentDir string, rec Record) (store.Call, bool) {
	u := rec.Usage
	if rec.Type != "usage.record" || u == nil || strings.HasPrefix(rec.Model, Gateway) {
		return store.Call{}, false
	}
	if u.InputOther < 0 || u.Output < 0 || u.InputCacheRead < 0 || u.InputCacheCreation < 0 {
		return store.Call{}, false
	}
	at := store.UnixMilli(rec.Time)
	if at.IsZero() {
		return store.Call{}, false
	}
	model := rec.Model
	if root := WorkRoot(st.Path); root != "" {
		if m, ok := WorkModels(root)[model]; ok {
			if m.Gateway {
				return store.Call{}, false
			}
			model = cmp.Or(m.Model, model)
		}
	}
	c := store.Call{
		Agent:   "kimi",
		Time:    at,
		Session: st.Session,
		Model:   st.Str(model),
		Tokens:  store.Tokens{Input: u.InputOther, Output: u.Output, CacheRead: u.InputCacheRead, CacheWrite: u.InputCacheCreation},
	}
	if c.Tokens.Zero() {
		return store.Call{}, false
	}
	agent := cmp.Or(rec.AgentID, agentDir)
	c.Msg = st.Str(CallKey(agent, rec.Time, rec.Model, *u))
	return c, true
}
