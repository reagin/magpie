package provider

import "github.com/yetone/magpie/internal/provider/copilot"

// Copilot on GitHub Enterprise Cloud with data residency (#723): an
// enterprise's accounts live at <name>.ghe.com, not github.com. They sign in
// with the same device flow and OAuth app at https://<name>.ghe.com, trade
// their token at https://api.<name>.ghe.com/copilot_internal/v2/token, are
// looked up at api.<name>.ghe.com, and are served at the API their session
// names (endpoints.api: https://copilot-api.<name>.ghe.com), as VS Code's
// Copilot Chat, copilot.lua and `copilot login --host` do. An account
// remembers its host; one on github.com has none, and every URL it uses is
// the one it always was.

// The URLs an account uses: github.com's own (vars tests point elsewhere)
// with no host, its enterprise's otherwise.

func copilotTokenURL(host string) string {
	if host == "" {
		return CopilotTokenURL
	}
	return copilot.GHEOrigin(host, "api") + "/copilot_internal/v2/token"
}

// copilotBaseOf is the Copilot API an account is served at when its
// session names none.
func copilotBaseOf(host string) string {
	if host == "" {
		return copilotBase
	}
	return copilot.GHEOrigin(host, "copilot-api")
}

// apiBase is where this session's requests go.
func (s copilotSession) apiBase(host string) string {
	if s.Endpoints.API != "" {
		return s.Endpoints.API
	}
	return copilotBaseOf(host)
}
