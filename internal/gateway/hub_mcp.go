package gateway

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage/sessions"
)

// The MCP hub (#2679): with the Library's switch on, magpie is the one MCP
// server an agent is given, at HubMCPPath<agent>, and it hands each call
// on to the Library server behind it, as Composio does. Its tools are
// those of the Library servers ticked for that agent, each named
// <server>__<tool>; the servers themselves (a command started once for
// every agent, a URL reached with magpie's sign-in) are the library's to
// run (library/mcp_hub.go), which sets MCPHub. It is guarded as
// magpie's other MCP servers are (serveMCP), and each call is held to the
// calling gateway key's limit (reserveFor). Tools only, for now: no
// resources or prompts.

// hubVisitor is who r is from (HubVisitor).
func hubVisitor(r *http.Request) mcpserver.HubVisitor {
	away := !local(r) || hubFromPage(r)
	held := access.Caller(r.Context())
	if held.ModelsOff() {
		// a key for MCP servers only (ifitscolorful on X) is held to no
		// model, not to some: no limit of its models is there for a
		// program to slip past, and its MCP list holds it to servers
		held.Models = nil
	}
	v := mcpserver.HubVisitor{Away: away, Held: away && nativeHeld(held)}
	if !local(r) && !hubFromPage(r) {
		v.Key = access.Caller(r.Context()).KeyID
		v.Memory = access.Caller(r.Context()).Memory
	}
	return v
}

// hubFromPage: a hub request is a web page's. The hub takes POST only, and a
// browser puts Origin on every POST (null under a no-referrer policy), puts
// Sec-Fetch-Site on it from a page it trusts, and sends a Mozilla/ agent
// always, none of which a page's script can take off. Sec-Fetch-Mode alone
// is not a page's mark: Node's fetch, which Alma's MCP client uses, sends
// it on every request with no Origin (the Alma report, chang_lochuan on X),
// and a page sends it only with an Origin as well, which this judges.
// Everything else fromBrowser reads stays as it was (heap, memory, join…).
// An Electron app's own fetch (Electron's net.fetch, PI-Desktop) carries
// Chromium's Mozilla/ agent and Sec-Fetch-Site: none, which it can't take
// off, and no Origin: from this computer, with the hub key magpie wrote
// into its entry (HubKey), which no page can know, it isn't a page. An
// Origin is a page's with the key too.
func hubFromPage(r *http.Request) bool {
	if r.Header.Get("Origin") != "" {
		return true
	}
	if r.Header.Get("Sec-Fetch-Site") == "" && !strings.HasPrefix(r.UserAgent(), "Mozilla/") {
		return false
	}
	return !hubKeyed(r)
}

// hubLoopCall answers a request of the router to itself (mcpserver.RouterLoop): no
// server, no tool, and why.
func hubLoopCall(m mcpserver.Message) (any, map[string]any) {
	switch m.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": mcpserver.Version(m),
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "magpie", "title": "Magpie MCP hub", "version": Version},
			"instructions":    mcpserver.ErrHubLoop,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": []any{}}, nil
	case "tools/call":
		return mcpserver.ToolResult(mcpserver.ErrHubLoop, true), nil
	}
	return nil, map[string]any{"code": -32601, "message": "method not found: " + m.Method}
}

// hubServersOf are the servers behind agent's tools, as the request of
// ctx is given them.
func hubServersOf(ctx context.Context, agent string) []mcpserver.HubServer {
	// a copy: the hub's own list isn't cut
	users, _ := hubUsers(agent)
	ss := slices.Clone(users)
	if mcpserver.FromRouter(ctx) {
		ss = slices.DeleteFunc(ss, func(s mcpserver.HubServer) bool { return s.Bridge })
	}
	v, who := mcpserver.HubVisitorOf(ctx), access.Caller(ctx)
	ss = slices.DeleteFunc(ss, func(s mcpserver.HubServer) bool {
		ok, _ := who.MCPServer(s.Name)
		return !v.Gives(s) || !ok
	})
	// one given at the gateway's own route has the tools it lists this
	// caller; magpie's own servers come after the user's, each while it
	// lists this caller a tool
	n := len(ss)
	for _, s := range ownHub(users) {
		if ok, _ := who.MCPServer(s.Name); ok {
			ss = append(ss, s)
		}
	}
	for i := 0; i < len(ss); i++ {
		sv := ss[i]
		if i >= n || v.Twin(sv) {
			ss[i].Tools, ss[i].Known = nil, true
			for _, t := range hubOwnTools(ctx, sv) {
				var about string
				json.Unmarshal(t.Spec["description"], &about)
				ss[i].Tools = append(ss[i].Tools, mcpserver.HubToolNote{Name: t.Tool, About: about})
			}
			sv = ss[i]
		}
		// a key held to some tools of a server is told of those only
		if _, every := who.MCPServer(sv.Name); !every {
			ss[i].Tools = slices.DeleteFunc(slices.Clone(sv.Tools), func(n mcpserver.HubToolNote) bool { return !who.MCPAllows(sv.Name, n.Name) })
		}
	}
	// magpie's own that lists this caller nothing isn't told of
	own := slices.DeleteFunc(slices.Clone(ss[n:]), func(s mcpserver.HubServer) bool { return len(s.Tools) == 0 })
	return append(ss[:n], own...)
}

func (s *Server) hubMCP(w http.ResponseWriter, r *http.Request) {
	agent := r.PathValue("agent")
	if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		if mcpServes(w, r, "magpie's MCP hub", mcpserver.HubServerName) {
			s.hubEvents(w, r)
		}
		return
	}
	if r.Header.Get(mcpserver.RouterHeader) != "" {
		via := mcpserver.RoutersOf(r)
		if mcpserver.RouterLoop(via) {
			serveMCP(w, r, "magpie's MCP hub", "magpie", mcpserver.HubBody, func(_ *http.Request, m mcpserver.Message) (any, map[string]any) {
				return hubLoopCall(m)
			})
			return
		}
		r = r.WithContext(mcpserver.WithRouter(r.Context(), via...))
	}
	r = r.WithContext(mcpserver.WithHubVisitor(r.Context(), hubVisitor(r)))
	r = r.WithContext(s.withHubOwn(r.Context(), r))
	serveMCP(w, r, "magpie's MCP hub", "magpie", mcpserver.HubBody, func(r *http.Request, m mcpserver.Message) (any, map[string]any) {
		return s.hubMCPCall(r, agent, m)
	})
}

func hubTools(ctx context.Context, agent string) []mcpserver.NamedTool {
	// a server the caller isn't given (HubVisitor) is neither listed nor,
	// as calls are found in this list (hubToolNamed), run; one given at
	// the gateway's own route (Twin) is listed as that route lists it, as
	// magpie's own servers are (ownHub)
	v, kept := mcpserver.HubVisitorOf(ctx), map[string]bool{}
	users, on := hubUsers(agent)
	var twins []mcpserver.HubServer
	for _, s := range users {
		if !v.Runs(s) {
			kept[s.Name] = true
		}
		if v.Twin(s) && !(s.Bridge && mcpserver.FromRouter(ctx)) {
			twins = append(twins, s)
		}
	}
	twins = append(twins, ownHub(users)...)
	ctx, cancel := context.WithTimeout(ctx, mcpserver.HubListWait)
	defer cancel()
	// nor is one the calling gateway key may not use (access.Key.MCP)
	who := access.Caller(ctx)
	var ts []mcpserver.HubTool
	if on {
		ts = slices.Clone(mcpserver.MCPHub.Tools(ctx, agent))
	}
	for _, s := range twins {
		ts = append(ts, hubOwnTools(ctx, s)...)
	}
	ts = slices.DeleteFunc(ts, func(t mcpserver.HubTool) bool {
		return (t.Own == "" && kept[t.Server]) || !who.MCPAllows(t.Server, t.Tool)
	})
	return mcpserver.HubNamed(ts)
}

// hubServersFor are the servers behind agent's tools, as the instructions
// describe them, their tools listed first when magpie hasn't yet.
func hubServersFor(ctx context.Context, agent string) []mcpserver.HubServer {
	ss := hubServersOf(ctx, agent)
	if _, on := hubUsers(agent); !on || !slices.ContainsFunc(ss, func(s mcpserver.HubServer) bool { return !s.Known }) {
		return ss
	}
	wait, cancel := context.WithTimeout(ctx, mcpserver.HubDescribeWait)
	defer cancel()
	mcpserver.MCPHub.Tools(wait, agent)
	return hubServersOf(ctx, agent)
}

// hubMeet tells the Library of an agent on another computer that
// connected to its own address (Hub.Met): a magpie in Docker has none of
// the agents that use its router (bitxeno303 on X: DeepSeek Harness on
// their own computer had no tools at /mcp/magpie/router/dsh), and nothing
// could be ticked for one. A request from this computer, a web page's, or
// another magpie's router is no agent of another computer's.
func hubMeet(r *http.Request, agent string) {
	if agent == "" || mcpserver.MCPHub == nil || local(r) || hubFromPage(r) || mcpserver.FromRouter(r.Context()) {
		return
	}
	mcpserver.MCPHub.Met(mcpserver.HubAgentOf(agent))
}

func (s *Server) hubMCPCall(r *http.Request, agent string, m mcpserver.Message) (any, map[string]any) {
	switch m.Method {
	case "initialize", "tools/list":
		hubMeet(r, agent)
	}
	switch m.Method {
	case "initialize":
		// what of a server's questions it answers (hub_ask.go)
		hubMet(r, agent, m.Params)
		say := "The tools of the MCP servers in magpie's Library that are switched on for this agent, each named <server>__<tool>. Add servers, or switch them on for an agent, in magpie's Library → MCP."
		if agent == "" {
			say = "The tools of every MCP server in magpie's Library, each named <server>__<tool>. Add servers in magpie's Library → MCP."
		}
		title, here := "Magpie MCP hub", ""
		if w := hubWhere(r); w != "" {
			here = "This router: " + w + ". Each of its tools' descriptions starts with [" + w + "]; when another MCP server gives the same tools, choose between them by this."
			title += " · " + w
		}
		ss := hubServersFor(r.Context(), agent)
		if mcpserver.HubOnDemand(agent, mcpserver.HubToolCount(ss), mcpserver.HubAsksOnDemand(r)) {
			say += mcpserver.HubOnDemandSay
		}
		if mcpserver.HubCodeOn(mcpserver.HubToolCount(ss)) {
			say += mcpserver.HubCodeSay
		}
		// what this caller isn't given, and why, so a key that sees fewer
		// tools than the computer does isn't left to guess
		if held := mcpserver.HubHeldOf(r.Context(), agent).Say(); held != "" {
			say += "\n" + held
		}
		say = mcpserver.HubAbout(ss, here, say)
		if !hubOn(agent) {
			say = mcpserver.ErrHubOff
		}
		return map[string]any{
			"protocolVersion": mcpserver.Version(m),
			// logging: the servers' log lines are relayed during a call
			// (hub_notes.go), at the level the client sets
			"capabilities": map[string]any{"tools": map[string]any{"listChanged": true}, "logging": map[string]any{}},
			"serverInfo":   map[string]any{"name": "magpie", "title": title, "version": Version},
			"instructions": say,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "logging/setLevel":
		return hubSetLevel(r, agent, m.Params)
	case "tools/list":
		ts := hubTools(r.Context(), agent)
		where := hubWhere(r)
		onDemand := mcpserver.HubOnDemand(agent, len(ts), mcpserver.HubAsksOnDemand(r))
		var list []any
		if onDemand {
			// hubTools ran, so each server's tools are as just listed
			for _, t := range mcpserver.HubOnDemandSpecs(where, hubServersOf(r.Context(), agent)) {
				list = append(list, t)
			}
			for _, t := range ts {
				if mcpserver.HubAlwaysLoaded(t) {
					list = append(list, mcpserver.HubSpecOf(t, where))
				}
			}
		} else {
			list = make([]any, 0, len(ts)+1)
			for _, t := range ts {
				list = append(list, mcpserver.HubSpecOf(t, where))
			}
		}
		if mcpserver.HubCodeOn(len(ts)) {
			list = append(list, mcpserver.HubCodeSpec(where, onDemand, mcpserver.HubSkillsOf(agent), mcpserver.HubCodeBudget(ts)))
		}
		if hubUploads(r, ts) {
			list = append(list, mcpserver.UploadSpec(where))
		}
		return map[string]any{"tools": list}, nil
	case "tools/call":
		var p struct {
			Name      string                `json:"name"`
			Arguments json.RawMessage       `json:"arguments"`
			Meta      mcpserver.HubCallMeta `json:"_meta"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, map[string]any{"code": -32602, "message": "invalid params: " + err.Error()}
		}
		if !hubOn(agent) {
			return mcpserver.ToolResult(mcpserver.ErrHubOff, true), nil
		}
		ts := hubTools(r.Context(), agent)
		// the two tools an agent given its tools on demand calls them by
		// (hub_ondemand.go), taken whatever it was given: what it lists
		// can change between its list and its call
		switch p.Name {
		case mcpserver.HubFindTool:
			return mcpserver.HubFind(ts, p.Arguments, hubWhere(r)), nil
		case mcpserver.HubCodeTool:
			if mcpserver.HubCodeOn(len(ts)) {
				// its tools' log lines, not their progress: one token's
				// progress only grows, and a script runs several tools
				r, end := withHubRelay(r, agent, p.Meta.ProgressToken, false)
				defer end()
				return s.hubCodeRun(r, agent, ts, p.Arguments, p.Meta), nil
			}
		case mcpserver.UploadTool:
			if hubUploads(r, ts) {
				return s.uploadMCPCall(r, p.Arguments), nil
			}
		}
		// the server's progress and log lines on this call's stream, for
		// an agent that asked for them (hub_notes.go); ended before the
		// result is written
		r, end := withHubRelay(r, agent, p.Meta.ProgressToken, true)
		defer end()
		if p.Name == mcpserver.HubCallTool {
			return s.hubCallByName(r, agent, ts, p.Arguments, p.Meta), nil
		}
		if t, ok := hubToolNamed(r.Context(), ts, agent, p.Name); ok {
			return s.hubCall(r, agent, t, p.Arguments, p.Meta), nil
		}
		if why := mcpserver.HubHeldWhy(r.Context(), agent, p.Name); why != "" {
			return nil, map[string]any{"code": -32602, "message": "unknown tool " + p.Name + ": " + why}
		}
		if agent == "" {
			return nil, map[string]any{"code": -32602, "message": "unknown tool " + p.Name + ": no MCP server in magpie's Library gives it"}
		}
		return nil, map[string]any{"code": -32602, "message": "unknown tool " + p.Name + ": no MCP server switched on for " + mcpserver.HubAgentOf(agent) + " in magpie's Library gives it"}
	}
	return nil, map[string]any{"code": -32601, "message": "method not found: " + m.Method}
}

// hubToolNamed is the tool name calls: one ts lists, or else a tool of a
// server switched on for agent that its name starts with, <server>__<tool>,
// which the server itself is asked for. An agent lists the tools once, and
// a server's list can change after: magpie updated, Magpie Browser's
// browser_tabs became the browser tool's tabs action, and it still takes
// the old name (7e201ce20). A server whose list failed just now is asked
// the same way, and either says why it can't run the tool.
func hubToolNamed(ctx context.Context, ts []mcpserver.NamedTool, agent, name string) (mcpserver.NamedTool, bool) {
	for _, t := range ts {
		if t.Name == name {
			return t, true
		}
	}
	var found []mcpserver.NamedTool
	for _, sv := range hubServersOf(ctx, agent) {
		tool, ok := strings.CutPrefix(name, mcpserver.UnsafeToolChars.ReplaceAllString(sv.Name, "-")+mcpserver.HubSep)
		if !ok || tool == "" {
			continue
		}
		if !access.Caller(ctx).MCPAllows(sv.Name, tool) {
			continue
		}
		t := mcpserver.NamedTool{HubTool: mcpserver.HubTool{Server: sv.Name, Tool: tool, Wait: sv.Wait}, Name: name}
		if mcpserver.HubVisitorOf(ctx).Twin(sv) {
			if slices.Contains(sv.Off, tool) {
				continue
			}
			t.Own = sv.Own
		}
		for _, l := range ts {
			if l.Server == sv.Name {
				t.Roots = l.Roots
				break
			}
		}
		found = append(found, t)
	}
	// two servers of one name in the hub's characters: which is meant isn't known
	if len(found) != 1 {
		return mcpserver.NamedTool{}, false
	}
	return found[0], true
}

// hubCall runs t for the caller r is: its session, and for a tool that
// reads them, its workspaces and client (HubCaller).
func (s *Server) hubCall(r *http.Request, agent string, t mcpserver.NamedTool, args json.RawMessage, meta mcpserver.HubCallMeta) any {
	c := mcpserver.HubCaller{Session: hubSession(r, agent, meta)}
	if t.Roots {
		c.Roots, c.Client = hubRoots(r, meta), mcpserver.HubClient(r, agent)
	}
	if !local(r) {
		c.Base = imageMCPBase(r)
	}
	r = r.WithContext(mcpserver.WithHubCaller(r.Context(), c))
	return s.hubMCPRun(r, agent, t, args)
}

// hubMCPRun runs one tool on its server, held to the calling gateway key's
// limit. A server that is down or doesn't answer in time is an error
// result naming it, never a wait past the client's.
func (s *Server) hubMCPRun(r *http.Request, agent string, t mcpserver.NamedTool, args json.RawMessage) any {
	// the request log names the Library's server, and the agent the hub is mounted for
	use := mcpserver.UseOf(r.Context())
	use.On(t.Server)
	use.As(mcpserver.HubAgentOf(agent))
	use.Named(t.Name)
	// every hub call comes here: a tool the gateway key may not use is
	// refused whichever way it was found
	if who := access.Caller(r.Context()); !who.MCPAllows(t.Server, t.Tool) {
		return mcpserver.Reject(mcpserver.KeyToolRefused(who, t.Server, t.Tool))
	}
	release, err := reserveFor(access.Caller(r.Context()), int64(len(args)), "", limitClock())
	if err != nil {
		return mcpserver.ErrorResult(err)
	}
	defer release()
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage(`{}`)
	}
	// for an agent that answers a server's questions, the wait is held
	// while one is asked of its user (hub_ask.go); for any other, it is
	// the call's deadline, as the server is told
	ctx, cancel := context.WithTimeout(r.Context(), mcpserver.HubWait(t.Wait))
	var wait *mcpserver.HubWaitTimer
	if hubAnswers(r, agent) {
		cancel()
		ctx, cancel = context.WithCancel(r.Context())
		wait = mcpserver.NewHubWaitTimer(mcpserver.HubWait(t.Wait), cancel)
		defer wait.Stop()
	}
	defer cancel()
	if t.Own != "" {
		// the gateway's own route, as a call at its own address
		return s.hubOwnRun(r.WithContext(ctx), t, args)
	}
	if ask := hubAsker(r, agent, t.Server, wait); ask != nil {
		ctx = mcpserver.WithHubAsk(ctx, ask)
	}
	res, err := mcpserver.MCPHub.Call(ctx, agent, t.Server, t.Tool, args)
	if err != nil {
		why := err.Error()
		if ctx.Err() != nil && r.Context().Err() == nil {
			why = mcpserver.HubLate(t.Wait)
		}
		return mcpserver.ToolResult("The MCP server "+t.Server+" couldn't run "+t.Tool+": "+why, true)
	}
	if t.Roots {
		// magpie's image server draws through the gateway on its own
		// connection, so its result names the model for this call's row
		var m struct {
			Meta struct {
				Model string `json:"magpie/model"`
			} `json:"_meta"`
		}
		json.Unmarshal(res, &m)
		use.UsedRef(m.Meta.Model)
	}
	return res
}

// hubSession is which caller of the hub r is: the session another
// magpie's router names, which is its own caller's (that router reaches
// this one on one connection for all of them), else the session this
// client was given at initialize (serveMCP), else none, and the server
// then keeps one thing for every caller, as before clients were told
// apart. A caller can name any session, but each is only a tab of the
// user's browser, which a caller can pick by its id anyway.
func hubSession(r *http.Request, agent string, meta mcpserver.HubCallMeta) string {
	if v := boundedSession(meta.Session); v != "" {
		return v
	}
	if v := boundedSession(r.Header.Get("Mcp-Session-Id")); v != "" {
		return "hub-" + agent + "-" + v
	}
	return ""
}

// hubWhere is what the router says of itself to the agent of r, for an
// agent given the same tools by two routers (one in China, one in Los
// Angeles) to tell them apart: the user's own words (settings'
// RouterNote, set under the router's switch), else this computer's name
// to an agent on another computer. An agent on this computer with no
// words set is told nothing: there it is the router at hand, and the
// computer's name stays off its prompts.
func hubWhere(r *http.Request) string {
	if n := settings.CleanRouterNote(settings.Shared().RouterNote); n != "" {
		return n
	}
	if !local(r) {
		return hostName()
	}
	return ""
}

// HostName is this computer's name, what the router says of itself to an
// agent on another computer when the user set no words of their own.
func HostName() string { return hostName() }

// hubRoots are the folders of the agent calling, as file URIs: what it
// answers roots/list with, asked on the call's own stream (Claude Code
// answers), else the workspaces of Codex's turn the call names, else the
// folder of the Codex thread it names (Codex declares no roots, and
// answers none). An agent on another machine has none here.
func hubRoots(r *http.Request, meta mcpserver.HubCallMeta) []string {
	if !local(r) {
		return nil
	}
	var roots []string
	if m, err := mcpserver.AskClient(r.Context(), "roots/list", nil, mcpserver.HubRootsWait); err == nil && len(m.Result) > 0 {
		var res struct {
			Roots []struct {
				URI string `json:"uri"`
			} `json:"roots"`
		}
		json.Unmarshal(m.Result, &res)
		for _, root := range res.Roots {
			if strings.HasPrefix(root.URI, "file:") {
				roots = append(roots, root.URI)
			}
		}
	}
	if len(roots) == 0 {
		// what the call says itself first; a thread's rollout is read
		// only when it says no workspace (a folder that isn't a repository)
		for _, dir := range slices.Sorted(maps.Keys(meta.Turn.Workspaces)) {
			if filepath.IsAbs(dir) {
				roots = append(roots, mcpserver.FileURI(dir))
			}
		}
	}
	if len(roots) == 0 && meta.ThreadID != "" {
		if dir := sessions.CodexThreadCwd(meta.ThreadID); dir != "" {
			roots = append(roots, mcpserver.FileURI(dir))
		}
	}
	return roots
}

// hubUploads is whether the router gives r's agent upload_file: an agent
// on another computer, given a tool of magpie's own that reads a file,
// which can't read that agent's files by their path.
func hubUploads(r *http.Request, ts []mcpserver.NamedTool) bool {
	if local(r) {
		return false
	}
	names := make([]string, len(ts))
	for i, t := range ts {
		names[i] = t.Name
	}
	return mcpserver.UploadsFor(names)
}
