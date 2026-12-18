package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// HubPath is where the hub is served, the agent's id after it.
const HubPath = "/mcp/magpie/router/"

// HubProjectSep joins an agent's id and a project's key in the hub's
// address (claude~1a2b3c4d5e6f): the agent run in that project folder is
// given the project's set, the Library's ticks for the agent with the
// project's servers added and those it turned off left out.
const HubProjectSep = "~"

// HubAgentOf is the agent's id of a hub address's agent, without a
// project's key.
func HubAgentOf(agent string) string {
	id, _, _ := strings.Cut(agent, HubProjectSep)
	return id
}

// HubAll is the hub for any other app (Cursor, VS Code, a script): one
// address with every server in the Library, ticked for an agent or not.
// It is the agent "" to Hub.
const HubAll = "/mcp/magpie/router"

// HubTool is one tool a Library server lists, as the hub gives it.
type HubTool struct {
	Server string // the Library server's name
	Tool   string // the tool's name on that server
	// Spec is the tool as the server listed it: its description,
	// inputSchema and the rest go to the agent as they are, its name
	// replaced
	Spec map[string]json.RawMessage
	// Wait is how long a call of it waits for the server: the call
	// timeout the server has in the Library, 0 for HubCallWait
	Wait time.Duration
	// Own is the gateway's own route the tool is served at (HubServer's
	// Own), "" for the Library's server; set by the gateway, never the
	// library
	Own string
}

// Hub is the servers behind the hub: the Library's (internal/mcp). agent
// is the agent of the router's address (HubPath<agent>, "" for HubAll's);
// the Library gives every agent the same servers.
type Hub interface {
	// On is whether the Library has a server on: with none, the hub lists
	// no tool of the Library's and runs none
	On() bool
	// Tools are the tools of the servers on, but those turned off; a
	// server that couldn't be reached by ctx's end is left out
	Tools(ctx context.Context, agent string) []HubTool
	// Servers are the servers behind the tools, by name, each with what
	// it is for where magpie knows it; it starts none of them
	Servers(agent string) []HubServer
	// Call runs one tool of server, and is its result as the server gave
	// it; an error is why it couldn't be run
	Call(ctx context.Context, agent, server, tool string, args json.RawMessage) (json.RawMessage, error)
	// Stop ends every server the hub started
	Stop()
	// Prune ends each server the hub started that the Library no longer
	// gives: turned off, removed or edited
	Prune()
	// Version changes whenever a list the hub gives may have: a server
	// added, edited, removed or ticked, the switch, a server's tools
	// listed other than before. The hub's event stream (hubEvents) tells
	// its clients their tools changed when it does.
	Version() string
}

// HubServer is a server behind the hub as an agent is told of it: About
// is what it is for, "" when magpie doesn't know.
type HubServer struct {
	Name, About string
	// Title is the name the server gives itself (initialize's
	// serverInfo.title), "" when it gives none: another magpie's router
	// says "Magpie MCP hub · <its name>"
	Title string
	// Tools are its tools as it last listed them, each with what its
	// description says first; Known is whether magpie has listed them for
	// the server as it is now
	Tools []HubToolNote
	Known bool
	// Program: the server is a program run on the computer magpie runs
	// on, with its rights (a command), not an HTTP server elsewhere. A
	// caller from another computer whose gateway key is held to some
	// models, accounts or a spend limit isn't given it; a key for MCP
	// servers only, held to no model, is (hubVisitor).
	Program bool
	// Own is the gateway's own route that serves the server: magpie's own
	// servers (web search, vision, speech, image), which the hub runs in
	// the gateway for every caller, held to its gateway key
	Own string
	// Off are the tools turned off in the Library, left out of Own's
	Off []string
	// Wait is how long a call of its tools waits for it, as HubTool's
	Wait time.Duration
}

// HubVisitor is who a hub request is from, for what it is given of the
// servers behind it (HubServer's Program): Away, another computer, a
// tunnel or a web page; Held, a web page, or a caller by a gateway key
// held to some models, accounts or a spend limit. A caller on this
// computer is given every server.
type HubVisitor struct {
	Away, Held bool
}

// Gives is whether v is given s: a program run on this computer only to
// a caller here, or to one elsewhere, never a web page, whose key has no
// model, account or spend limit for the program to slip past.
func (v HubVisitor) Gives(s HubServer) bool {
	return !v.Away || !(v.Held && s.Program)
}

type hubVisitorKey struct{}

// WithHubVisitor is ctx a hub request of v.
func WithHubVisitor(ctx context.Context, v HubVisitor) context.Context {
	return context.WithValue(ctx, hubVisitorKey{}, v)
}

// HubVisitorOf is who ctx's hub request is from; a ctx with none (the
// gateway's own calls) is this computer's.
func HubVisitorOf(ctx context.Context) HubVisitor {
	v, _ := ctx.Value(hubVisitorKey{}).(HubVisitor)
	return v
}

// RouterHeader marks a request of magpie's own router to another magpie's,
// a server of the Library at its address. Its value is the routers the request has come through,
// each one's catalog.Self(), comma-separated (RouterVia); an older magpie
// sends "1".
const RouterHeader = "X-Magpie-Router"

// HubHopsMax is the most routers a request may have come through: past it,
// routers that each have the next behind them have come round (one an
// older magpie sends on with "1" too).
const HubHopsMax = 8

type fromRouterKey struct{}

// WithRouter is ctx a request of another magpie's router, which came
// through the routers via (RouterHeader's).
func WithRouter(ctx context.Context, via ...string) context.Context {
	return context.WithValue(ctx, fromRouterKey{}, append([]string{}, via...))
}

// RouterVia is RouterHeader's value for a request this magpie's router
// sends on for the request of ctx: the routers ctx's came through, then
// this one.
func RouterVia(ctx context.Context) string {
	via, _ := ctx.Value(fromRouterKey{}).([]string)
	if len(via) > HubHopsMax {
		via = via[len(via)-HubHopsMax:]
	}
	return strings.Join(append(slices.Clone(via), catalog.Self()), ",")
}

// RoutersOf is the routers RouterHeader says r came through.
func RoutersOf(r *http.Request) []string {
	var via []string
	for _, v := range strings.Split(r.Header.Get(RouterHeader), ",") {
		if v = strings.TrimSpace(v); v != "" {
			via = append(via, v)
		}
	}
	return via
}

// RouterLoop is whether a request that came through the routers via has
// come round: this router is one of them (a server in the Library at this
// magpie's own /mcp/magpie/router, JiasongShao on X: each list asked the
// router again, without end, until threads and memory ran out), or more
// routers than HubHopsMax.
func RouterLoop(via []string) bool {
	return len(via) > HubHopsMax || slices.Contains(via, catalog.Self())
}

const ErrHubLoop = "This is magpie's own MCP router, reached through itself: a server in magpie's Library points back at the router (an address under " + HubAll + "), directly or through another magpie's. It gives nothing to itself, so the loop ends here; remove that server in magpie's Library → MCP."

// HubGiven is whether the request of ctx is given server s and, when it
// isn't, why, as one sentence: a server the calling gateway key may not
// use (access.Key.MCP), or a program run here that the caller isn't given
// (HubVisitor.Gives). The hub's list, its calls, its instructions and the
// Library's own check all ask this one question.
func HubGiven(ctx context.Context, s HubServer) (bool, string) {
	who := access.Caller(ctx)
	if ok, _ := who.MCPServer(s.Name); !ok {
		return false, KeyServerRefused(who, s.Name)
	}
	if !HubVisitorOf(ctx).Gives(s) {
		return false, hubProgramWhy[0]
	}
	return true, ""
}

// hubProgramWhy is why a program run here isn't given to a caller, as one
// sentence for one server and one for several.
var hubProgramWhy = [2]string{
	"It runs as a program on the computer magpie runs on, which isn't given to a web page, or to a caller from another computer whose gateway key has a model, account or spend limit. A key with no such limit, or a connection from that computer, is given it.",
	"They run as programs on the computer magpie runs on, which aren't given to a web page, or to a caller from another computer whose gateway key has a model, account or spend limit. A key with no such limit, or a connection from that computer, is given them.",
}

// hubHeld are the servers behind agent's tools that the request of ctx
// isn't given (Passings_z on X: a held key from the host of a Docker
// magpie was given 54 of 157 tools and told nothing): programs, named,
// and how many the calling key may not use (access.Key.MCP), never named,
// as the key's owner chose to keep them from whoever holds it.
type hubHeld struct {
	program []string
	keyMCP  int
}

func HubHeldOf(ctx context.Context, agent string) hubHeld {
	var h hubHeld
	if MCPHub == nil {
		return h
	}
	who := access.Caller(ctx)
	for _, s := range MCPHub.Servers(agent) {
		if ok, _ := who.MCPServer(s.Name); !ok {
			h.keyMCP++
		} else if ok, _ := HubGiven(ctx, s); !ok {
			h.program = append(h.program, s.Name)
		}
	}
	return h
}

// hubHeldNames is names for a line, cut at a name to about 160 characters.
func hubHeldNames(names []string) string {
	out := names[0]
	for i, n := range names[1:] {
		if RuneLen(out)+RuneLen(n) > 160 {
			return out + " and " + strconv.Itoa(len(names)-1-i) + " more"
		}
		out += ", " + n
	}
	return out
}

// Say is a line for each kind of server held back, "" when none is.
func (h hubHeld) Say() string {
	var out []string
	if n := len(h.program); n > 0 {
		out = append(out, "Not given to this caller: "+hubHeldNames(h.program)+". "+hubProgramWhy[min(n, 2)-1])
	}
	if h.keyMCP == 1 {
		out = append(out, "This gateway key may use only some MCP servers here; 1 more is left out.")
	} else if h.keyMCP > 1 {
		out = append(out, "This gateway key may use only some MCP servers here; "+strconv.Itoa(h.keyMCP)+" more are left out.")
	}
	return strings.Join(out, "\n")
}

// HubHeldWhy is why a tools/call of name isn't run for the request of ctx,
// when name is a tool of a server held back from it (HubGiven): "" when it
// isn't one.
func HubHeldWhy(ctx context.Context, agent, name string) string {
	if MCPHub == nil {
		return ""
	}
	for _, s := range MCPHub.Servers(agent) {
		tool, ok := strings.CutPrefix(name, UnsafeToolChars.ReplaceAllString(s.Name, "-")+HubSep)
		if !ok || tool == "" {
			continue
		}
		if ok, why := HubGiven(ctx, s); !ok {
			return "the MCP server " + s.Name + " isn't given to this caller. " + why
		}
	}
	return ""
}

// HubServes is whether the hub gives a server of the Library's.
func HubServes() bool {
	return MCPHub != nil && MCPHub.On() && len(MCPHub.Servers("")) > 0
}

// HubToolNote is one tool of a server behind the hub, as the instructions
// name it: its name on that server, and the first clause of its
// description.
type HubToolNote struct{ Name, About string }

// MCPHub is set by the library; nil, the hub has no server.
var MCPHub Hub

// The hub's budgets: tools/list waits for the servers this long (a server
// still starting is left out, and listed once it has), and a call this
// long, under the 60s an MCP client waits for an answer, for the agent to
// be told which server didn't answer rather than its own timeout. A
// server with a call timeout of its own in the Library is waited for
// that long instead (HubWait), and the agents magpie gives the hub are
// given a timeout past it where their config takes one
// (library.hubServerFor).
var (
	HubListWait = 40 * time.Second
	HubCallWait = 50 * time.Second
)

// HubWait is how long a call of a server whose own call timeout is d
// waits: d, else HubCallWait.
func HubWait(d time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return HubCallWait
}

// HubLate is why a call of a server whose own call timeout is d ended
// unanswered: the wait it ran out of, and where a longer one is set.
func HubLate(d time.Duration) string {
	if d > 0 {
		return "it didn't answer in " + hubSecs(d) + ", the call timeout it has in magpie's Library"
	}
	return "it didn't answer in " + hubSecs(HubCallWait) + "; a longer call timeout can be given to it in magpie's Library → MCP, under Advanced"
}

// hubSecs is d in seconds, as the Library's call timeout is set (300s,
// not 5m0s); a wait under a second, a test's, as it is.
func hubSecs(d time.Duration) string {
	if d >= time.Second && d%time.Second == 0 {
		return strconv.FormatInt(int64(d/time.Second), 10) + "s"
	}
	return d.String()
}

const HubBody = 4 << 20

const ErrHubOff = "magpie's MCP hub is off, so it runs no server's tools: turn it on in magpie's Library → MCP"

// hubTool is one tool as the hub names it.
type NamedTool struct {
	HubTool
	Name string
}

// HubSep is between a server's name and its tool's in the hub's names.
const HubSep = "__"

// HubNamed names ts <server>__<tool>, in the characters MCP clients take
// and 64 of them at most, a name two would share told apart by a number.
func HubNamed(ts []HubTool) []NamedTool {
	out := make([]NamedTool, 0, len(ts))
	seen := map[string]bool{}
	for _, t := range ts {
		base := UnsafeToolChars.ReplaceAllString(t.Server, "-") + HubSep + UnsafeToolChars.ReplaceAllString(t.Tool, "-")
		name := cutName(base, 64)
		for i := 2; seen[name]; i++ {
			suf := "_" + strconv.Itoa(i)
			name = cutName(base, 64-len(suf)) + suf
		}
		seen[name] = true
		out = append(out, NamedTool{HubTool: t, Name: name})
	}
	return out
}

// HubLineMax is how much of the instructions' first line an agent is sure
// to show its model: Pi shows a server as that line, cut at 250 characters
// (extensions/mcp, MAX_SERVER_DESCRIPTION_CHARS), and an agent that lists
// the router's tools only once they are searched for knows of the servers
// behind it from this line alone (a Pi asked about a GitHub repository
// cloned it instead of asking DeepWiki, 11-01).
const HubLineMax = 250

// HubSayMax is how long the instructions are at most, in characters: half
// the 4096 Claude Code keeps of a server's instructions, so a model given
// several routers reads a few lines of each. The lines that describe each
// server take what the rest leaves.
const HubSayMax = 2000

// HubAbout is the instructions: HubLine, then here (what the router says
// of where it is, when it has a name), then a line for each server with
// what it is for and its tools (hubDetails), then tail, within HubSayMax.
// With no server it is tail, then here.
func HubAbout(ss []HubServer, here, tail string) string {
	if len(ss) == 0 {
		if here != "" {
			return tail + " " + here
		}
		return tail
	}
	out := HubLine(ss) + "\n"
	if here != "" {
		out += here + "\n"
	}
	return out + hubDetails(ss, HubSayMax-RuneLen(out)-RuneLen(tail)) + tail
}

// hubDetails is a line for each server that magpie knows anything of,
// within max characters in all: its name, its own title, what it is for,
// and its tools, each with the first clause of its description. A line
// too long for its share says its tools by name only, then as many of
// them as fit; the room a short line leaves goes to the others.
func hubDetails(ss []HubServer, max int) string {
	order := make([]int, 0, len(ss))
	full := make([]string, len(ss))
	for i, s := range ss {
		if full[i] = hubServerLine(s, 1<<20); full[i] != "" {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return RuneLen(full[a]) - RuneLen(full[b]) })
	lines := make([]string, len(ss))
	left := max
	for j, i := range order {
		share := left/(len(order)-j) - len("\n")
		if l := hubServerLine(ss[i], share); l != "" {
			lines[i] = l
			left -= RuneLen(l) + len("\n")
		}
	}
	var out strings.Builder
	for _, l := range lines {
		if l != "" {
			out.WriteString(l + "\n")
		}
	}
	return out.String()
}

// hubServerLine is s's line in at most room characters: "- name (title):
// what it is for. Tools: a (what a does), b.", "" when magpie knows
// nothing of it or not even its name fits.
func hubServerLine(s HubServer, room int) string {
	head := "- " + s.Name
	if t := OneLine(s.Title); t != "" && !strings.EqualFold(t, s.Name) {
		head += " (" + t + ")"
	}
	about := strings.TrimSuffix(OneLine(s.About), ".")
	if about == "" && len(s.Tools) == 0 {
		return ""
	}
	if RuneLen(head)+len(": .") > room {
		return ""
	}
	say := func(about string, tools []string, more int) string {
		var parts []string
		if about != "" {
			parts = append(parts, about)
		}
		switch {
		case len(tools) == 0 && more > 0:
			parts = append(parts, strconv.Itoa(more)+" tools")
		case more > 0:
			parts = append(parts, "Tools: "+strings.Join(tools, ", ")+", and "+strconv.Itoa(more)+" more")
		case len(tools) > 0:
			parts = append(parts, "Tools: "+strings.Join(tools, ", "))
		}
		return head + ": " + strings.Join(parts, ". ") + "."
	}
	names := make([]string, len(s.Tools))
	described := make([]string, len(s.Tools))
	for i, t := range s.Tools {
		names[i] = t.Name
		described[i] = t.Name
		if a := hubToolClause(t.About); a != "" {
			described[i] += " (" + a + ")"
		}
	}
	for _, tools := range [][]string{described, names} {
		if l := say(about, tools, 0); RuneLen(l) <= room {
			return l
		}
	}
	// too long: what it is for in half the room at most, then as many
	// names as fit, the rest counted
	if about != "" {
		if n := room/2 - RuneLen(head) - len(": ."); n < 12 {
			about = ""
		} else {
			about = strings.TrimSuffix(hubCut(about, n), "…")
		}
	}
	for kept := len(names); kept >= 0; kept-- {
		if l := say(about, names[:kept], len(names)-kept); RuneLen(l) <= room {
			return l
		}
	}
	if about != "" {
		return hubCut(say(about, nil, 0), room)
	}
	return ""
}

// hubToolClause is what a tool's description says first, in a few words:
// a router's own "[name] " before it left out, since the line names the
// server already.
func hubToolClause(d string) string {
	d = OneLine(d)
	if strings.HasPrefix(d, "[") {
		if i := strings.Index(d, "] "); i > 0 {
			d = d[i+2:]
		}
	}
	return hubCut(hubClause(d), 80)
}

// OneLine is s with every run of spaces and line breaks one space.
func OneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// HubLine is one line naming the servers behind the hub, each with what
// it is for cut to fit HubLineMax: "" when there is none.
func HubLine(ss []HubServer) string {
	if len(ss) == 0 {
		return ""
	}
	const head = "Tools of "
	const room = HubLineMax - len(".")
	short := make([]string, len(ss))
	for i, s := range ss {
		// another magpie's router says "Tools of a (…), b.": the line
		// says "Tools of" once
		short[i] = hubClause(strings.TrimPrefix(OneLine(s.About), head))
	}
	line := func(abouts []string, kept int) string {
		parts := make([]string, 0, kept+1)
		for i, s := range ss[:kept] {
			if abouts[i] != "" {
				parts = append(parts, s.Name+" ("+abouts[i]+")")
			} else {
				parts = append(parts, s.Name)
			}
		}
		if n := len(ss) - kept; n > 0 {
			parts = append(parts, "and "+strconv.Itoa(n)+" more")
		}
		return head + strings.Join(parts, ", ")
	}
	// the names first: as many as fit, the rest counted
	none := make([]string, len(ss))
	kept := len(ss)
	for kept > 0 && RuneLen(line(none, kept)) > room {
		kept--
	}
	// what's left goes to the abouts, the short ones whole, the rest an
	// equal share, cut at a word; a share too small to say anything is none
	abouts := make([]string, len(ss))
	left := room - RuneLen(line(none, kept))
	order := make([]int, 0, kept)
	for i := range kept {
		if short[i] != "" {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return RuneLen(short[a]) - RuneLen(short[b]) })
	for j, i := range order {
		share := left/(len(order)-j) - len(" ()")
		if share < 12 {
			continue
		}
		abouts[i] = hubCut(short[i], share)
		left -= RuneLen(abouts[i]) + len(" ()")
	}
	return line(abouts, kept) + "."
}

// hubClause is the first part of a description: up to its first comma,
// colon, semicolon or full stop outside brackets, on one line, so another
// magpie's "Tools of a (what a is for, …), b." isn't cut inside a's.
func hubClause(s string) string {
	s = OneLine(s)
	depth := 0
	for i, c := range s {
		switch {
		case c == '(' || c == '[':
			depth++
		case (c == ')' || c == ']') && depth > 0:
			depth--
		case depth == 0 && i > 0 && (c == ',' || c == ':' || c == ';' || c == '.' && strings.HasPrefix(s[i:], ". ")):
			return strings.TrimSuffix(s[:i], ".")
		}
	}
	return strings.TrimSuffix(s, ".")
}

// hubCut is s in at most n characters, cut at a word with an ellipsis.
func hubCut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	c := string(r[:n-1])
	if i := strings.LastIndex(c, " "); i > 0 {
		c = c[:i]
	}
	return strings.TrimRight(c, " ,") + "…"
}

func RuneLen(s string) int { return len([]rune(s)) }

// HubDescribeWait is how long initialize waits for the tools of servers
// magpie hasn't listed yet (one just added, edited or signed in to), to
// name them in its instructions: the agent's tools/list, which comes next,
// waits for the same servers anyway. One not listed by then is named
// without its tools, and with them to the next agent that connects.
var HubDescribeWait = 5 * time.Second

// HubLogName is the router's name in the request log, and in serveMCP.
const HubLogName = "magpie"

// HubCallMeta is what of a tool call's _meta the hub reads.
type HubCallMeta struct {
	// ProgressToken is the agent's, for the server's progress on this
	// call (hubRelay)
	ProgressToken json.RawMessage `json:"progressToken"`
}

// NewSession is a session id for a client of one of magpie's MCP
// servers.
func NewSession() string { return "magpie-" + rand.Text() }

// HubPruneEvery is how often the gateway ends the servers the hub no
// longer gives. An agent given the servers' own entries again never asks
// the hub, so it is looked for, not waited for.
var HubPruneEvery = 5 * time.Second

// KeepHubPruned prunes the hub's servers while ctx lasts.
func KeepHubPruned(ctx context.Context) {
	tick := time.NewTicker(HubPruneEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if MCPHub != nil {
				MCPHub.Prune()
			}
		}
	}
}

// StopHub ends the servers the hub started: magpie is stopping.
func StopHub() {
	if MCPHub != nil {
		MCPHub.Stop()
	}
}
