package opencode

import (
	_ "embed"
	"strings"

	"github.com/yetone/magpie/internal/provider/catalog"
)

// PromptTemplate is the system message OpenCode 2.4.4 sends its
// gateway, word for word as it sent it to Zen on 2026-12-02 from a
// folder with no config of its own (packages/core/src/session/
// system-prompt.ts, runner/prompt/system.txt, instructions/builtins.ts,
// tool/plugin/opencode.ts): its harness prompt, the model it runs ("#
// Your Model"), its Code Mode catalog, its two built-in skills
// (opencode, report), the date, the environment block and its worktree
// hint. What varies by request is {{MODEL_NAME}}, {{PROVIDER_ID}},
// {{MODEL_ID}}, {{DATE}} and {{ENV}}.
//
//go:embed opencode_prompt_2.4.4.txt
var PromptTemplate string

// openCodePromptHead is how OpenCode 2's system message opens, by which a
// client's prompt that is OpenCode's own is known.
const openCodePromptHead = "You are an AI agent running in OpenCode, a coding agent harness."

// OpenCodeHasPrompt says whether system carries OpenCode 2's own system
// message, or the environment block OpenCode's releases send in theirs:
// a request from OpenCode itself, which gets nothing of it again.
func OpenCodeHasPrompt(system string) bool {
	return strings.Contains(system, openCodePromptHead) || OpenCodeHasEnvironment(system)
}

// Model is model as models.dev's provider pid lists it.
func Model(pid, model string) (catalog.Model, bool) {
	for _, m := range catalog.ProviderShared(pid) {
		if m.ID == model {
			return m, true
		}
	}
	return catalog.Model{}, false
}
