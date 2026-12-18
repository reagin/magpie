package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/settings"
)

// The MCP router (#2679): the one MCP server an agent is given, at
// HubAll or HubPath<agent>, which hands each call on to the server behind
// it, as Composio does. Its tools are those of the servers in magpie's
// Library and of magpie's own servers (ownHub), each named
// <server>__<tool>; the Library's servers (a command started once for
// every agent, a URL reached with magpie's sign-in) are internal/mcp's to
// run, which sets MCPHub. It is guarded as magpie's other MCP servers are
// (serveMCP), and each call is held to the calling gateway key's limit
// (reserveFor). Tools only: no resources or prompts (the relay at
// /mcp/<name> passes those on).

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
	// a web page is never given a program run here, whatever key it sends
	return mcpserver.HubVisitor{Away: away, Held: hubFromPage(r) || away && nativeHeld(held)}
}

// hubFromPage: a hub request may be a web page's, and is given what a
// caller from another computer is. The hub takes POST only, and a browser
// puts Origin on every POST (null under a no-referrer policy), puts
// Sec-Fetch-Site on it from a page it trusts, and sends a Mozilla/ agent
// always, none of which a page's script can take off. Sec-Fetch-Mode alone
// is not a page's mark: Node's fetch, which Alma's MCP client uses, sends
// it on every request with no Origin (the Alma report, chang_lochuan on X),
// and a page sends it only with an Origin as well, which this judges.
func hubFromPage(r *http.Request) bool {
	return r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" || strings.HasPrefix(r.UserAgent(), "Mozilla/")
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
// ctx is given them (mcpserver.HubGiven).
func hubServersOf(ctx context.Context, agent string) []mcpserver.HubServer {
	// magpie's own servers come after the user's, each with the tools its
	// route lists this caller, and only while it lists one
	ss, n := hubGivenServers(ctx, agent)
	who := access.Caller(ctx)
	for i := 0; i < len(ss); i++ {
		sv := ss[i]
		if i >= n {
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

// hubGivenServers are the servers behind agent's tools that the request
// of ctx is given (HubGiven), as configured, none asked for its tools: the
// Library's, the first n, then magpie's own. A copy: the hub's own list
// isn't cut.
func hubGivenServers(ctx context.Context, agent string) (ss []mcpserver.HubServer, n int) {
	users, _ := hubUsers(agent)
	given := func(s mcpserver.HubServer) bool { ok, _ := mcpserver.HubGiven(ctx, s); return ok }
	ss = slices.DeleteFunc(slices.Clone(users), func(s mcpserver.HubServer) bool { return !given(s) })
	n = len(ss)
	for _, s := range ownHub(users) {
		if given(s) {
			ss = append(ss, s)
		}
	}
	return ss, n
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
			s.serveMCP(w, r, "magpie's MCP hub", mcpserver.HubLogName, mcpserver.HubBody, func(_ *http.Request, m mcpserver.Message) (any, map[string]any) {
				return hubLoopCall(m)
			})
			return
		}
		r = r.WithContext(mcpserver.WithRouter(r.Context(), via...))
	}
	r = r.WithContext(mcpserver.WithHubVisitor(r.Context(), hubVisitor(r)))
	r = r.WithContext(s.withHubOwn(r.Context(), r))
	s.serveMCP(w, r, "magpie's MCP hub", mcpserver.HubLogName, mcpserver.HubBody, func(r *http.Request, m mcpserver.Message) (any, map[string]any) {
		return s.hubMCPCall(r, agent, m)
	})
}

func hubTools(ctx context.Context, agent string) []mcpserver.NamedTool {
	// a server the caller isn't given (HubGiven) is neither listed nor, as
	// calls are found in this list (hubToolNamed), run; magpie's own are
	// listed as their routes list them (ownHub)
	kept := map[string]bool{}
	users, on := hubUsers(agent)
	for _, s := range users {
		if ok, _ := mcpserver.HubGiven(ctx, s); !ok {
			kept[s.Name] = true
		}
	}
	ctx, cancel := context.WithTimeout(ctx, mcpserver.HubListWait)
	defer cancel()
	who := access.Caller(ctx)
	var ts []mcpserver.HubTool
	if on {
		ts = slices.Clone(mcpserver.MCPHub.Tools(ctx, agent))
	}
	for _, s := range ownHub(users) {
		if ok, _ := mcpserver.HubGiven(ctx, s); ok {
			ts = append(ts, hubOwnTools(ctx, s)...)
		}
	}
	ts = slices.DeleteFunc(ts, func(t mcpserver.HubTool) bool {
		return kept[t.Server] || !who.MCPAllows(t.Server, t.Tool)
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

func (s *Server) hubMCPCall(r *http.Request, agent string, m mcpserver.Message) (any, map[string]any) {
	switch m.Method {
	case "initialize":
		// what of a server's questions it answers (hub_ask.go)
		hubMet(r, agent, m.Params)
		say := "The tools of the MCP servers in magpie's Library and of magpie's own, each named <server>__<tool>. Add servers on magpie's MCP page."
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
			list = append(list, mcpserver.HubCodeSpec(where, onDemand, mcpserver.HubCodeBudget(ts)))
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
		// a tool a server gives is run without every server's tools listed
		// first, when its name says surely which it is
		if t, ok := hubToolSure(r.Context(), agent, p.Name); ok {
			r, end := withHubRelay(r, agent, p.Meta.ProgressToken, true)
			defer end()
			return s.hubCall(r, agent, t, p.Arguments), nil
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
				return s.hubCodeRun(r, agent, ts, p.Arguments), nil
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
			return s.hubCallByName(r, agent, ts, p.Arguments), nil
		}
		if t, ok := hubToolNamed(r.Context(), ts, agent, p.Name); ok {
			return s.hubCall(r, agent, t, p.Arguments), nil
		}
		if why := mcpserver.HubHeldWhy(r.Context(), agent, p.Name); why != "" {
			return nil, map[string]any{"code": -32602, "message": "unknown tool " + p.Name + ": " + why}
		}
		return nil, map[string]any{"code": -32602, "message": "unknown tool " + p.Name + ": no MCP server behind magpie's router gives it"}
	}
	return nil, map[string]any{"code": -32601, "message": "method not found: " + m.Method}
}

// hubToolSure is the tool name calls, found from the servers as configured
// and the tools each last listed (HubServer.Tools), none asked for its
// tools now; ok only when it is surely that one: name, shorter than
// tool names are cut at, starts with one server's name, and is one of
// magpie's own tools or, in the hub's characters, one tool that server
// last listed. Any other is left to hubToolNamed.
func hubToolSure(ctx context.Context, agent, name string) (mcpserver.NamedTool, bool) {
	if len(name) >= 64 || !strings.Contains(name, mcpserver.HubSep) {
		return mcpserver.NamedTool{}, false
	}
	ss, _ := hubGivenServers(ctx, agent)
	var found []mcpserver.NamedTool
	for _, sv := range ss {
		rest, ok := strings.CutPrefix(name, mcpserver.UnsafeToolChars.ReplaceAllString(sv.Name, "-")+mcpserver.HubSep)
		if !ok || rest == "" {
			continue
		}
		tool := rest
		if sv.Own == "" {
			n := 0
			for _, t := range sv.Tools {
				if mcpserver.UnsafeToolChars.ReplaceAllString(t.Name, "-") == rest {
					tool = t.Name
					n++
				}
			}
			if n != 1 {
				return mcpserver.NamedTool{}, false
			}
		} else if slices.Contains(sv.Off, tool) {
			return mcpserver.NamedTool{}, false
		}
		found = append(found, mcpserver.NamedTool{HubTool: mcpserver.HubTool{Server: sv.Name, Tool: tool, Wait: sv.Wait, Own: sv.Own}, Name: name})
	}
	if len(found) != 1 || !access.Caller(ctx).MCPAllows(found[0].Server, found[0].Tool) {
		return mcpserver.NamedTool{}, false
	}
	return found[0], true
}

// hubToolNamed is the tool name calls: one ts lists, or else a tool of a
// server behind agent's router that its name starts with, <server>__<tool>,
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
	ss, _ := hubGivenServers(ctx, agent)
	for _, sv := range ss {
		tool, ok := strings.CutPrefix(name, mcpserver.UnsafeToolChars.ReplaceAllString(sv.Name, "-")+mcpserver.HubSep)
		if !ok || tool == "" {
			continue
		}
		if !access.Caller(ctx).MCPAllows(sv.Name, tool) {
			continue
		}
		// one of magpie's own runs at its route, as listed; a tool turned
		// off there isn't run
		if sv.Own != "" && slices.Contains(sv.Off, tool) {
			continue
		}
		found = append(found, mcpserver.NamedTool{HubTool: mcpserver.HubTool{Server: sv.Name, Tool: tool, Wait: sv.Wait, Own: sv.Own}, Name: name})
	}
	// two servers of one name in the hub's characters: which is meant isn't known
	if len(found) != 1 {
		return mcpserver.NamedTool{}, false
	}
	return found[0], true
}

// hubCall runs one tool on its server, held to the calling gateway key's
// limit. A server that is down or doesn't answer in time is an error
// result naming it, never a wait past the client's.
func (s *Server) hubCall(r *http.Request, agent string, t mcpserver.NamedTool, args json.RawMessage) any {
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
		res := s.hubOwnRun(r.WithContext(ctx), t, args)
		if ctx.Err() != nil && r.Context().Err() == nil {
			return mcpserver.ToolResult("magpie's "+t.Tool+" didn't answer in "+mcpserver.HubWait(t.Wait).String()+", the router's wait for a call", true)
		}
		return res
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
		msg := "The MCP server " + t.Server + " couldn't run " + t.Tool + ": " + why
		// a server that answers arguments it can't take with a JSON-RPC
		// error (before SEP-1303) refused the call, it didn't fail
		if re := (mcpserver.RPCError{}); errors.As(err, &re) && re.Rejects() {
			return mcpserver.Reject(msg)
		}
		return mcpserver.ToolResult(msg, true)
	}
	return res
}

// hubWhere is what the router says of itself to the agent of r, for an
// agent given the same tools by two routers (one in China, one in Los
// Angeles) to tell them apart: the user's own words (settings'
// RouterNote, set under the router's switch), else to an agent on another
// computer the host of the address magpie is published at
// (MAGPIE_PUBLIC_URL), else this computer's name: in Docker the
// container's, which compose.yaml fixes, as a container's id changes each
// time it is made again. An agent on this computer with no words set is
// told nothing: there it is the router at hand, and the computer's name
// stays off its prompts.
func hubWhere(r *http.Request) string {
	if n := settings.CleanRouterNote(settings.Shared().RouterNote); n != "" {
		return n
	}
	if local(r) {
		return ""
	}
	if u, err := url.Parse(publicURL()); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return hostName()
}

// HostName is this computer's name, what the router says of itself to an
// agent on another computer when the user set no words of their own.
func HostName() string { return hostName() }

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
