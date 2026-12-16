package gateway

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

// keyNamed is the agent r's key names (TokenFor), and whether it is one
// naming an agent at all: a Claude Code config folder's (claudeFolderOf)
// names none, being the plain token's but for the folder it tells apart,
// so its requests are read as the plain token's are (its User-Agent's
// agent, Claude Code's, its hook scripts' none).
func keyNamed(r *http.Request) (string, bool) {
	id, ok := strings.CutPrefix(callerKey(r), Token+"-")
	if !ok || claudeFolderID(id) {
		return "", false
	}
	return id, true
}

// claudeFolderOf is the Claude Code config folder's row (claude#<name>,
// beside the claude row: a Claude Code run with CLAUDE_CONFIG_DIR at
// ~/.claude-<name>) r's key names, "" for any other key. magpie gives
// each folder's Claude Code TokenFor(that row), so a request of it is
// held to the accounts the row is set to (agentHeld); it is counted as
// Claude Code's all the same (keyNamed).
func claudeFolderOf(r *http.Request) string {
	if id, ok := strings.CutPrefix(callerKey(r), Token+"-"); ok && claudeFolderID(id) {
		return id
	}
	return ""
}

// claudeFolderID says id is a Claude Code config folder's row's:
// claude#<name>, claude-magpie's launch folder (claude#launch, which
// is wired with the plain token) aside.
func claudeFolderID(id string) bool {
	name, ok := strings.CutPrefix(id, "claude#")
	return ok && name != "" && name != "launch"
}

// agentOf is the agent a request came from: the one its token names
// (TokenFor), else the one its User-Agent does.
func agentOf(r *http.Request) string {
	if id := pathAgent(r); id != "" {
		return id
	}
	if id, ok := keyNamed(r); ok && id != "" {
		if id == T3Key && fromClaudeCode(r.Header) {
			// the Claude Code T3 Code runs as magpie's instance, given a
			// key of its own only to be told apart (t3_thread.go): counted
			// as Claude Code's, as it was with the plain token
			return "claude"
		}
		return usage.AgentOf(id)
	}
	if isClaudeDesktop(r) {
		return "claude-desktop"
	}
	if isClaudeScience(r) {
		// Claude Science's client, an Anthropic SDK's User-Agent
		return ScienceID
	}
	ua := r.Header.Get("User-Agent")
	if cursorUA(ua) {
		// cursor-agent talks to Cursor's backend alone, never to a
		// gateway: a Cursor User-Agent here is Cursor Private Inference's
		// ("Cursor-CLI/…") sent with a key other than its own, the one
		// typed in its Open configuration or a model's settings ("magpie"),
		// and it is shown its models as with its key (mamba on Discord).
		// Cursor's runtime in another agent, Grok Build 2.0's agent host,
		// is that agent's by the key magpie wrote it, read above (#8838);
		// one on the plain key, an older magpie's, stays Cursor's here
		return "cursor-local"
	}
	if codexForHost(r.Header) {
		return "codex"
	}
	if a := cloneOf(r); a != "" {
		// omp in Claude Code's headers (claude_clones.go)
		return a
	}
	if codexScoped(ua) {
		// a User-Agent of one of Codex's own names that usage.AgentOf,
		// which reads a name up to its first "/", can't tell: the
		// official ACP adapter's npm name, @agentclientprotocol/codex-acp,
		// was counted as "@agentclientprotocol" (GokoShiki on Discord).
		// By the User-Agent alone, as before: another magpie's (magpie/…)
		// passes Codex's originator on and stays magpie's
		return "codex"
	}
	a := usage.AgentOf(ua)
	if a == "other" || usage.IsLibrary(a) {
		// no User-Agent, a browser's naming no agent, or an HTTP
		// library's: the key's name, the app's or the page's
		if n := unnamedClient(r, a); n != "" {
			return n
		}
	}
	return a
}

// cursorUA says ua is Cursor's: Cursor Private Inference's runtime
// ("Cursor-CLI/…", "Cursor/…"), or that runtime in another agent, Grok
// Build 2.0's agent host (#8838), which a key naming that agent tells apart.
func cursorUA(ua string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(ua)), "cursor")
}

// codexScoped is whether ua begins with one of codexNames that holds a
// "/" (a scoped npm name), which usage.AgentOf can't read whole.
func codexScoped(ua string) bool {
	ua = strings.ToLower(strings.TrimSpace(ua))
	return slices.ContainsFunc(codexNames, func(n string) bool { return strings.Contains(n, "/") && strings.HasPrefix(ua, n) })
}

// claudeCodeInside is whether r is Claude Code's own request (its
// User-Agent) sent under a key or address naming another agent: an app
// that runs the real Claude Code as its engine, given a key of its own so
// its requests are counted as the app's. OpenMausBot runs Claude Code with
// CLAUDE_CODE_ENTRYPOINT taken out and no header of its own
// (server/drivers/claude.ts's claudeEnvironment), so with the gateway's
// plain token its calls were listed as Claude Code's (huangfuyafei on X,
// beside OpenBot's under its own name). What magpie does for Claude Code
// alone still applies to it: its tiers (claudeTierStandIn) and its helper
// calls (observedKind). Claude Desktop's Code tab, which has handling of
// its own, is not one.
func claudeCodeInside(r *http.Request, agent string) bool {
	if agent == "claude" || agent == "claude-desktop" || !fromClaudeCode(r.Header) {
		return false
	}
	if pathAgent(r) != "" {
		return true
	}
	id, ok := keyNamed(r)
	return ok && id != ""
}

// codexForHost is a Codex turn that an app which runs several agents
// started under the app's own name. `codex app-server` takes its host's
// clientInfo name for its originator and User-Agent, so such a turn read
// as the app's, while the other agents the app runs (Claude Code,
// OpenCode, Pi) send their own and were counted as themselves:
//   - OpenAI's Codex plugin for Claude Code (/codex:review, /codex:rescue)
//     names it "Claude Code" ("Claude Code/0.162.1 (Mac OS 26.2.0; arm64)
//     … (Claude Code; 1.0.6)"), and its calls were counted under Claude
//     Code, never Codex (wyztony on X);
//   - T3 Code names it "T3 Code", in its initialize's clientInfo and
//     CODEX_INTERNAL_ORIGINATOR_OVERRIDE for `codex exec` too
//     (apps/server/src/provider/CodexProvider.ts, CODEX_CLIENT_NAME), and
//     its Codex threads were counted under T3 Code in Routing and Usage,
//     where its OpenCode and Pi ones were OpenCode's and Pi's
//     (eerttreeeert on X);
//   - Orca names it "orca_desktop", its app-server's clientInfo
//     (stablyai/orca src/main/codex/app-server/
//     codex-app-server-handshake.ts), so the Codex it runs was drawn as
//     Orca beside the Claude Code it runs as Claude Code (its
//     CLAUDE_CODE_ENTRYPOINT orca, "claude-cli/… (external, orca)") and
//     beside Antigravity CLI as itself (HeavenZhi on X);
//   - LobeHub names it "lobehub-desktop" (packages/heterogeneous-agents/
//     src/adapters/codex/appServer/CodexAppServerClient.ts), one of the
//     many agents it runs beside its own chat ("lobehub/…"), and Kettu
//     "Kettu" (src/agent-host/codex/connection.ts), one of the 40 it runs
//     side by side.
//
// Those apps' own requests, if any, never carry the headers Codex puts on
// each turn (x-codex-window-id, x-codex-turn-metadata), so the name with
// those is Codex's. Only these hosts' names are taken back this way: an app
// that runs Codex as its one engine and names it after itself (Lody) is
// counted as that app.
func codexForHost(h http.Header) bool { return codexHostOf(h) != "" }

// codexHostOf is the agent id of the app that ran h's Codex turn under its
// own name (codexForHost), "" for any other request. The Routing page
// names it beside Codex, so T3 Code's Codex is told apart from Codex run
// on its own (#8590).
func codexHostOf(h http.Header) string {
	if !codexTurnHeaders(h) {
		return ""
	}
	for _, v := range []string{h.Get("User-Agent"), h.Get("Originator")} {
		v = strings.ToLower(strings.TrimSpace(v))
		for _, host := range codexHosts {
			if strings.HasPrefix(v, host.name) {
				return host.agent
			}
		}
	}
	return ""
}

// codexHosts are the names, lower-cased, that codexForHost takes a Codex
// turn under as Codex's, and the agent each one is.
var codexHosts = []struct{ name, agent string }{
	{"claude code", "claude"},
	{"t3 code", "t3code"},
	{"t3code", "t3code"},
	{"orca_desktop", "orca"},
	{"lobehub-desktop", "lobehub"},
	{"kettu", "kettu"},
}

// codexTurnHeaders is whether h carries the headers Codex puts on every
// Responses turn it sends, to any provider and whoever runs it
// (x-codex-window-id, x-codex-turn-metadata: codex-rs core/src/
// responses_metadata.rs compatibility_headers). Its User-Agent and
// originator are the name of whatever runs it: `codex app-server` takes
// its host's clientInfo.name for both (initialize_processor.rs,
// set_default_originator), so LobeHub's is "lobehub-desktop/0.169.0 (…)
// (lobehub-desktop; …)" and names no Codex at all.
func codexTurnHeaders(h http.Header) bool {
	return h.Get("X-Codex-Window-Id") != "" || h.Get("X-Codex-Turn-Metadata") != ""
}

// codexRuns is whether r is a turn the Codex binary sent: by its token or
// its own names (fromCodex), or, run by an app under the app's name, by
// the headers Codex puts on every turn. Only for what Codex alone reads
// (its spawn_agent's list): what is sent upstream as Codex's own, to a
// relay that checks it (codexAsSent), stays with fromCodex.
func codexRuns(r *http.Request) bool {
	return fromCodex(r.Header) || agentOf(r) == "codex" || codexTurnHeaders(r.Header)
}

// startedByAgent says whether a request is from no agent magpie knows but
// from something an agent started with its environment (a hook's script): it
// came with the plain gateway token, not one magpie gave an agent, and
// its User-Agent names no agent.
func startedByAgent(r *http.Request, agent string) bool {
	if pathAgent(r) != "" {
		return false
	}
	if _, ok := keyNamed(r); ok {
		return false
	}
	return agent != "claude-desktop" && agent != "cursor-local" && agent != ScienceID && !usage.IsAgent(agent)
}

// ownFirst is where a bare model's id agent asks for goes when the agent's
// own subscription in magpie serves it (provider.OwnRoute; freefcw on X:
// Codex's gpt-6-astra went to Devin through the group magpie found, and
// with found groups off to the first provider in the order). ok is false
// for a key held to some models, whose own rules pick.
func ownFirst(r *http.Request, agent, m string) (string, bool) {
	if _, held := keyHolds(r); held {
		return "", false
	}
	to, _, ok := provider.OwnRoute(agent, m)
	return to, ok
}

// offSpreadRefused is the error for a bare model's id several providers
// serve, none the agent's own, while found groups are off (provider.OffSpread).
func offSpreadRefused(model string, ids []string) string {
	return fmt.Sprintf("%q is served by %s in Magpie and auto groups are off, so Magpie picks none of them: ask for one by its provider/model id, or turn auto groups on (magpie group auto on)", model, strings.Join(ids, ", "))
}

// fromClaudeCode is a request Claude Code sent, by the User-Agent it gives
// (claude-cli/2.1.0 (external, cli)).
func fromClaudeCode(in http.Header) bool {
	return claudeCodeUA(in.Get("User-Agent"))
}

// claudeCodeUA is Claude Code's User-Agent.
func claudeCodeUA(ua string) bool {
	return strings.HasPrefix(ua, "claude-cli/")
}

// claudeCodeAsks is whether r is Claude Code's: by its User-Agent, or,
// from another magpie, by the agent's that magpie named (agentUA).
func claudeCodeAsks(r *http.Request) bool {
	return claudeCodeUA(agentUA(r.Context(), r.Header))
}

// claudeCodeHeader is one of the headers Claude Code tells itself by: its
// User-Agent, x-app, the anthropic- ones, its SDK's X-Stainless- ones and
// its x-claude-code- ones. Never the key it was given.
func claudeCodeHeader(k string) bool {
	k = strings.ToLower(k)
	if k == "user-agent" || k == "x-app" {
		return true
	}
	for _, p := range []string{"anthropic-", "x-stainless-", "x-claude-code-"} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

// fromCodex is a request Codex sent — its CLI, exec, the IDE extension,
// desktop app or an ACP adapter — by the User-Agent (codex_cli_rs/0.159.2
// (Mac OS 26.6.0; arm64) kitty, Codex Desktop/0.162.3 …) or the originator it gives
// (codex_cli_rs, codex_exec, codex_vscode, Codex Desktop, codexNames).
// VS Code's Agents window runs `codex app-server` under the name
// vscode_agent_host, which Codex sends as both: those are Codex's turns
// too, though they are counted under VS Code (agent.vscodeAgentHostUA).
// Without it one of Codex's own models asked there was answered 404
// "magpie knows no model" rather than going on Codex's sign-in
// (codexOwnOffMagpie; justruman on Discord).
func fromCodex(in http.Header) bool {
	return codexNamed(in) || hostedCodex(in)
}

// codexNamed is a request whose User-Agent or originator is one of Codex's
// own names, not an app's that runs it: only those are Codex's shape for
// a test asked as Codex (provider.SawClient).
func codexNamed(in http.Header) bool {
	return codexName(in.Get("User-Agent")) || codexName(in.Get("originator"))
}

// codexName is whether v, a User-Agent or originator, begins with one of
// codexNames.
func codexName(v string) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	return slices.ContainsFunc(codexNames, func(n string) bool { return strings.HasPrefix(v, n) })
}

// codexNames are the names, lower-cased, Codex's requests begin their
// User-Agent and originator with: its own (codex_cli_rs, codex_exec,
// codex-tui, Codex Desktop…), and the ACP adapters', whose default client
// name `codex app-server` takes for both (set_default_originator):
// Zed's acp-extension-codex, and the official
// @agentclientprotocol/codex-acp ("@agentclientprotocol/codex-acp/0.172.0
// (Mac OS 26.2.0; arm64) unknown (@agentclientprotocol/codex-acp;
// 2.12.1)"), whose turns went as no Codex's (GokoShiki on Discord).
var codexNames = []string{"codex", "acp-extension-codex", "@agentclientprotocol/codex-acp"}

// hostedCodex is a Codex an app runs under the app's own name and that
// name only Codex is run under: VS Code's agent host (its codexAgent.ts
// CLIENT_INFO). An app that runs Codex as its own engine under a name it
// uses for more than that (Lody) is not told apart this way.
func hostedCodex(in http.Header) bool {
	for _, v := range []string{in.Get("User-Agent"), in.Get("originator")} {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(v)), "vscode_agent_host") {
			return true
		}
	}
	return false
}

// codexAsSent says a Responses request goes to p as Codex sent it, its
// model name alone swapped: Codex's own, to a relay set codex=as-sent,
// which checks that a request is Codex's own (#1758).
func codexAsSent(p provider.Provider, in http.Header) bool {
	return p.CodexAsSent && p.Account == nil && fromCodex(in)
}

// codexClientHeader is one of the headers Codex tells itself by to an API
// it talks to with a key: its User-Agent and originator, the session and
// thread (session-id, thread-id), and what codex.Header lets through. Never
// the key it was given, nor its sign-in's attestation.
func codexClientHeader(k string) bool {
	switch strings.ToLower(k) {
	case "user-agent", "originator", "session-id", "thread-id":
		return true
	}
	return codex.Header(k)
}

// biliHeader is one of the headers a billion-context (bili) proxy put in
// front of the provider asks a cooperative plugin by: x-bili-plugin, its
// conversation and its context window, all x-bili- prefixed and none a key.
func biliHeader(k string) bool {
	return strings.HasPrefix(strings.ToLower(k), "x-bili-")
}

// biliProxied is whether a request's path goes through a billion-context
// proxy in its prefix form, http://host:8787/bili/<the upstream's URL>.
func biliProxied(path string) bool {
	return strings.HasPrefix(path, "/bili/")
}
