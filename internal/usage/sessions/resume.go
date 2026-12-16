package sessions

import (
	"runtime"
	"strings"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/usage/sessions/agy"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// ---- resuming ---------------------------------------------------------------

var safeOmpProfile = lazyre.New(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ResumeCommand is the shell line that picks a session up again in its
// folder, or "" for an id that isn't plain.
func ResumeCommand(agent, id, cwd string) string { return resumeCommand("", agent, id, cwd, "") }

// resumeCommand is ResumeCommand for a session in a WSL distro too, when
// distro is set: see wslResume.
// resumeFor is resumeCommand for a listed row: none for an agent whose
// command is gone from this computer, which the line would fail to start.
// A WSL distro's agent is looked for there, not here.
func resumeFor(distro, agent, id, cwd, path string) string {
	if distro == "" && cliGone(agent) {
		return ""
	}
	return resumeCommand(distro, agent, id, cwd, path)
}

func resumeCommand(distro, agent, id, cwd, path string) string {
	if !store.SafeID.MatchString(id) {
		return ""
	}
	var run string
	switch agent {
	case "claude":
		run = "claude --resume " + id
	case "codex":
		run = "codex resume " + id
	case "opencode":
		run = "opencode --session " + id
	case "pi":
		run = "pi --session " + id
	case "stepcode":
		run = "step --session " + id
	case "cline":
		run = "cline --id " + id
	case "qoder":
		run = "qodercli --resume " + id
	case "qoder-cn":
		run = "qoderclicn --resume " + id
	case "grok":
		run = "grok --resume " + id
	case "codebuddy":
		// its CLI's -r, --resume [sessionId], one bin of the package's
		// three (codebuddy, cbc, codebuddy-code)
		run = "codebuddy --resume " + id
	case "omp":
		run = "omp --resume " + id
		if profile := ompProfile(path); profile != "" {
			if !safeOmpProfile.MatchString(profile) {
				return ""
			}
			run = "omp --profile " + profile + " --resume " + id
		}
	case "droid":
		run = "droid --resume " + id
	case "kimi":
		run = "kimi --session " + id
	case "agy":
		// --conversation picks it up from any folder; one started on
		// magpie's gateway needs the variables and --model it was
		// started with
		run = "agy --conversation " + id
		if agy.Start != nil && distro == "" {
			if start := agy.Start(); start != "" {
				run = start + " --conversation " + id
			}
		}
	case "cursor":
		// its chats are looked up by the folder it runs in
		if cwd == "" {
			return ""
		}
		run = "cursor-agent --resume " + id
	default:
		return ""
	}
	if distro != "" {
		return wslResume(distro, cwd, run)
	}
	if cwd == "" {
		return run
	}
	if runtime.GOOS == "windows" {
		return "Set-Location -LiteralPath '" + strings.ReplaceAll(cwd, "'", "''") + "'; " + run
	}
	return "cd " + shellQuote(cwd) + " && " + run
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
