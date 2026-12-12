package kimi

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/platform/appdir"
	pistore "github.com/yetone/magpie/internal/usage/sessions/store"
)

// CodeDir is Kimi Code's folder: $KIMI_CODE_HOME, else ~/.kimi-code, as
// internal/agent's KimiDir finds the new Kimi Code's (which this package
// cannot import). The old Python kimi-cli's ~/.kimi has no usage records.
func CodeDir() string {
	if d := strings.TrimSpace(appdir.Getenv("KIMI_CODE_HOME")); d != "" {
		return pistore.ExpandHome(d)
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
