package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/usage"
)

// HubMCPPath is where the hub is served, the agent's id after it.
const HubMCPPath = "/mcp/magpie/hub/"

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

// HubMCPAll is the hub for any other app (Cursor, VS Code, a script): one
// address with every server in the Library, ticked for an agent or not.
// It is the agent "" to Hub.
const HubMCPAll = "/mcp/magpie/hub"

// HubTool is one tool a Library server lists, as the hub gives it.
type HubTool struct {
	Server string // the Library server's name
	Tool   string // the tool's name on that server
	// Spec is the tool as the server listed it: its description,
	// inputSchema and the rest go to the agent as they are, its name
	// replaced
	Spec map[string]json.RawMessage
	// Roots: the server writes into the agent's project (magpie-image),
	// so a call is made with the agent's folders (HubCaller)
	Roots bool
	// Wait is how long a call of it waits for the server: the call
	// timeout the server has in the Library, 0 for HubCallWait
	Wait time.Duration
	// Own is the gateway's own route the tool is served at for this
	// caller (HubServer's Own, HubVisitor.Twin), "" for the Library's
	// server; set by the gateway, never the library
	Own string
}

// HubCaller is who a call of a Roots tool is for: the folders the agent
// said are its, as file URIs (none for an agent on another machine, whose
// folders aren't here), and its User-Agent's product, the name the
// server's own requests go under.
//
// Session is which of the hub's callers the call is from (hubSession), for
// a server that keeps something per caller: Magpie Browser's tab, which
// two agents behind one router would otherwise share, the router running
// one `magpie mcp browser` for all of them.
//
// Base is the address a caller on another computer reaches the gateway
// at (imageMCPBase: MAGPIE_PUBLIC_URL, else the Host it called), "" for
// one on this computer: Magpie Artifacts' links are made at it, as a
// link to 127.0.0.1 opens nowhere but here (#7890). It names an address
// in an answer and decides nothing.
type HubCaller struct {
	Roots   []string
	Client  string
	Session string
	Base    string
}

// The _meta keys a call of magpie's image server carries its caller in:
// the roots, a list of file URIs (an empty one when the agent has none
// here), and the client; and the one its result says the model it drew
// with in (provider/model), for the hub's row of the call.
const (
	HubRootsMeta  = "magpie/roots"
	HubClientMeta = "magpie/client"
	HubModelMeta  = "magpie/model"
	// HubSessionMeta is the _meta key a call carries its caller's session
	// in (HubCaller.Session), to Magpie Browser and to another magpie's
	// router, which passes it on as its own caller's
	HubSessionMeta = "magpie/session"
	// HubBaseMeta is the _meta key a call of Magpie Artifacts carries
	// HubCaller.Base in, for a caller on another computer
	HubBaseMeta = "magpie/base"
)

type hubCallerKey struct{}

// WithHubCaller is ctx carrying caller c.
func WithHubCaller(ctx context.Context, c HubCaller) context.Context {
	return context.WithValue(ctx, hubCallerKey{}, c)
}

// HubCallerOf is the caller a hub call's ctx carries.
func HubCallerOf(ctx context.Context) HubCaller {
	c, _ := ctx.Value(hubCallerKey{}).(HubCaller)
	return c
}

// Hub is the servers behind the hub: the library's.
type Hub interface {
	// On is whether the Library's switch is on: off, the hub lists no
	// tool and runs none
	On() bool
	// Tools are the tools of the servers ticked for agent (every server
	// in the Library for agent "", HubMCPAll's), but those turned off; a
	// server that couldn't be reached by ctx's end is left out
	Tools(ctx context.Context, agent string) []HubTool
	// Servers are the servers behind agent's tools, by name, each with
	// what it is for where magpie knows it; it starts none of them
	Servers(agent string) []HubServer
	// Call runs one tool of server for agent, and is its result as the
	// server gave it; an error is why it couldn't be run
	Call(ctx context.Context, agent, server, tool string, args json.RawMessage) (json.RawMessage, error)
	// Stop ends every server the hub started
	Stop()
	// Prune ends each server the hub started that the Library no longer
	// gives: the switch turned off, the server removed or edited, here or
	// by another magpie (the window, the CLI)
	Prune()
	// Met is told of an agent that connected to its own address from
	// another computer (hubMeet): one magpie knows that isn't on this
	// computer is recorded, and given the servers on the first time
	// (library/remote_agents.go)
	Met(agent string)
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
	// Bridge: the server is another magpie's router, which the library
	// gave a server of its own for being a Remote magpie
	// (library/bridge_mcp.go). A request from another magpie's router
	// (RouterHeader) isn't given it, so two magpies that have each other
	// never ask each other round.
	Bridge bool
	// HereOnly: the server acts as the user of this computer beyond what
	// its tools' arguments say: Magpie Browser (every site the user's
	// browser is signed in to), magpie's image server (it draws with this
	// magpie's own token, past a gateway key's models, accounts and
	// spend), and another magpie's router (which passes a call on to its
	// own). It is given only to a caller on this computer (HubVisitor),
	// Magpie Browser also to a keyed one elsewhere (Keyed), and Magpie
	// Memory to one elsewhere by a key let use it (Memory).
	HereOnly bool
	// Program: the server is a program run on this computer, with the
	// user's rights (a command, or a tools plugin), not an HTTP server
	// elsewhere. A gateway key held to some models, accounts or a spend
	// limit isn't given it from another computer; a key for MCP servers
	// only, held to no model, is (hubVisitor).
	Program bool
	// Keyed: the server is Magpie Browser, whose browsers are each this
	// computer's or a gateway key's (browser.go): given to this computer
	// and to another computer's caller with a key, and calls go to that
	// key's browsers only.
	Keyed bool
	// Memory: the server is Magpie Memory (`magpie mcp memory`), which
	// holds what is known about this computer's user and writes into
	// every agent's instructions here: given to this computer, and to
	// another computer's caller by a key the user let use it
	// (access.Key.Memory), as memoryReaches holds its own route.
	Memory bool
	// Own is the gateway's own route that serves what the server does to
	// a caller on another computer, held to its gateway key: magpie's
	// image server (`magpie mcp image`, ImageMCPPath), image recognition
	// (VisionMCPPath) and web search (SearchMCPPath). The program passes
	// each call on to that route as this computer's own; a keyed caller
	// from elsewhere is given the route itself instead (HubVisitor.Twin),
	// which answers it as it would at its own address. In Docker every
	// caller is one from elsewhere (ZeroRay_1995 on X: magpie-image was
	// never given at /mcp/magpie/hub there).
	Own string
	// Off are the tools turned off in the Library, left out of Own's
	Off []string
	// Wait is how long a call of its tools waits for it, as HubTool's
	Wait time.Duration
}

// HubVisitor is who a hub request is from, for what it is given of the
// servers behind it (HubServer's HereOnly and Program): Away, another
// computer, a tunnel or a web page; Held, by a gateway key held to some
// models, accounts or a spend limit. A caller on this computer is given
// every server. Key is the gateway key an Away visitor came with, whose
// browsers it is given (HubServer's Keyed).
type HubVisitor struct {
	Away, Held bool
	Key        string
	// Memory: an Away visitor by a key let use Magpie Memory
	// (access.Key.Memory), given that server (HubServer's Memory).
	Memory bool
}

// Gives is whether v is given s.
func (v HubVisitor) Gives(s HubServer) bool {
	if !v.Away || v.Twin(s) {
		return true
	}
	if s.Keyed {
		return v.Key != ""
	}
	if s.Memory {
		return v.Memory
	}
	return !s.HereOnly && !(v.Held && s.Program)
}

// Twin is whether v is given s at the gateway's own route (HubServer's
// Own), not the Library's program: a caller from elsewhere with a gateway
// key, which that route serves at its own address too, held to the key.
func (v HubVisitor) Twin(s HubServer) bool {
	return v.Away && v.Key != "" && s.Own != ""
}

// Runs is whether the Library's server s itself is run for v: given it,
// and not at the gateway's own route instead.
func (v HubVisitor) Runs(s HubServer) bool { return v.Gives(s) && !v.Twin(s) }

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

// RouterHeader marks a request of magpie's own router to another magpie's
// (FromRouter). Its value is the routers the request has come through,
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

// FromRouter is whether ctx is a request of another magpie's router: the
// servers behind this one that are a Remote magpie's router (HubServer's
// Bridge) aren't listed or run for it.
func FromRouter(ctx context.Context) bool {
	_, on := ctx.Value(fromRouterKey{}).([]string)
	return on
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
// magpie's own /mcp/magpie/hub, JiasongShao on X: each list asked the
// router again, without end, until threads and memory ran out), or more
// routers than HubHopsMax.
func RouterLoop(via []string) bool {
	return len(via) > HubHopsMax || slices.Contains(via, catalog.Self())
}

const ErrHubLoop = "This is magpie's own MCP router, reached through itself: a server in magpie's Library points back at the router (an address under " + HubMCPAll + "), directly or through another magpie's. It gives nothing to itself, so the loop ends here; remove that server in magpie's Library → MCP."

// hubHeld are the servers behind agent's tools that the request of ctx
// isn't given, by why (Passings_z on X: a held key from the host of a
// Docker magpie was given 54 of 157 tools and told nothing). program: a
// program run here, to a key held to some models, accounts or a spend
// limit from elsewhere; here: one that acts as this computer's user;
// browser: Magpie Browser, to a caller from elsewhere with no key (a web
// page); memory: Magpie Memory, to a key not let use it. keyMCP counts
// those the calling key may not use (access.Key.MCP), never named, as the
// key's owner chose to keep them from whoever holds it. Another magpie's
// router isn't told of the Remote magpie's router it was kept from: that
// is no loss to anyone.
type hubHeld struct {
	program, here, browser, memory []string
	keyMCP                         int
}

func HubHeldOf(ctx context.Context, agent string) hubHeld {
	var h hubHeld
	if MCPHub == nil {
		return h
	}
	v, who := HubVisitorOf(ctx), access.Caller(ctx)
	for _, s := range MCPHub.Servers(agent) {
		if s.Bridge && FromRouter(ctx) {
			continue
		}
		if ok, _ := who.MCPServer(s.Name); !ok {
			h.keyMCP++
			continue
		}
		if v.Gives(s) {
			continue
		}
		switch hubHeldKind(s) {
		case "browser":
			h.browser = append(h.browser, s.Name)
		case "memory":
			h.memory = append(h.memory, s.Name)
		case "here":
			h.here = append(h.here, s.Name)
		default:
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

// HubHeldWhy is why servers of kind k are held back, as one sentence for
// one server and one for several, each saying what lets them through.
var hubHeldWhys = map[string][2]string{
	"program": {
		"It runs as a program on the computer magpie runs on, and this caller's gateway key, from another computer, has a model, account or spend limit. A key with no such limit, or a connection from that computer, is given it.",
		"They run as programs on the computer magpie runs on, and this caller's gateway key, from another computer, has a model, account or spend limit. A key with no such limit, or a connection from that computer, is given them.",
	},
	"here": {
		"It acts as the user of the computer magpie runs on, so only a caller on that computer is given it.",
		"They act as the user of the computer magpie runs on, so only a caller on that computer is given them.",
	},
	"browser": {
		"It is given to a caller on the computer magpie runs on, or to an app elsewhere with a gateway key.",
		"They are given to a caller on the computer magpie runs on, or to an app elsewhere with a gateway key.",
	},
	"memory": {
		"A gateway key from another computer is given it only when its owner lets the key use memory.",
		"A gateway key from another computer is given them only when its owner lets the key use memory.",
	},
}

func hubHeldSay(kind string, n int) string {
	if n == 1 {
		return hubHeldWhys[kind][0]
	}
	return hubHeldWhys[kind][1]
}

// Say is a line for each kind of server held back, "" when none is.
func (h hubHeld) Say() string {
	var out []string
	for _, k := range []struct {
		names []string
		kind  string
	}{{h.program, "program"}, {h.here, "here"}, {h.browser, "browser"}, {h.memory, "memory"}} {
		if len(k.names) > 0 {
			out = append(out, "Not given to this caller: "+hubHeldNames(k.names)+". "+hubHeldSay(k.kind, len(k.names)))
		}
	}
	if h.keyMCP == 1 {
		out = append(out, "This gateway key may use only some MCP servers here; 1 more is left out.")
	} else if h.keyMCP > 1 {
		out = append(out, "This gateway key may use only some MCP servers here; "+strconv.Itoa(h.keyMCP)+" more are left out.")
	}
	return strings.Join(out, "\n")
}

// hubHeldKind is which of hubHeld's kinds s is, for a visitor not given it.
func hubHeldKind(s HubServer) string {
	switch {
	case s.Keyed:
		return "browser"
	case s.Memory:
		return "memory"
	case s.HereOnly:
		return "here"
	}
	return "program"
}

// HubHeldReason is why a visitor that isn't given s (HubVisitor.Gives)
// isn't, and what would let it through, as one sentence.
func HubHeldReason(s HubServer) string { return hubHeldSay(hubHeldKind(s), 1) }

// HubHeldWhy is why a tools/call of name isn't run for the request of ctx,
// when name is a tool of a server held back from it (hubHeld): "" when it
// isn't one.
func HubHeldWhy(ctx context.Context, agent, name string) string {
	if MCPHub == nil {
		return ""
	}
	v, who := HubVisitorOf(ctx), access.Caller(ctx)
	for _, s := range MCPHub.Servers(agent) {
		tool, ok := strings.CutPrefix(name, UnsafeToolChars.ReplaceAllString(s.Name, "-")+HubSep)
		if !ok || tool == "" || s.Bridge && FromRouter(ctx) {
			continue
		}
		if ok, _ := who.MCPServer(s.Name); !ok {
			return KeyServerRefused(who, s.Name)
		}
		if v.Gives(s) {
			continue
		}
		return "the MCP server " + s.Name + " isn't given to this caller. " + HubHeldReason(s)
	}
	return ""
}

// HubServes is whether the hub gives another magpie's router a server.
func HubServes() bool {
	return MCPHub != nil && MCPHub.On() && slices.ContainsFunc(MCPHub.Servers(""), func(s HubServer) bool { return !s.Bridge })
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

// HubCallMeta is what of a tool call's _meta the hub reads: the thread
// Codex names its calls by, and the workspaces its turn metadata names
// (the git repositories it works in, keyed by their folder).
type HubCallMeta struct {
	ThreadID string `json:"threadId"`
	// ProgressToken is the agent's, for the server's progress on this
	// call (hubRelay)
	ProgressToken json.RawMessage `json:"progressToken"`
	// Session is the caller's session as another magpie's router passed
	// it on (HubSessionMeta)
	Session string `json:"magpie/session"`
	Turn    struct {
		Workspaces map[string]json.RawMessage `json:"workspaces"`
	} `json:"x-codex-turn-metadata"`
}

// NewMCPSession is a session id for a client of one of magpie's MCP
// servers.
func NewMCPSession() string { return "magpie-" + rand.Text() }

// HubRootsWait is how long the agent is given to say its roots.
var HubRootsWait = 3 * time.Second

// FileURI is the file:// URI of folder dir: file:///C:/p for C:\p.
func FileURI(dir string) string {
	p := filepath.ToSlash(dir)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// HubClient is the product a request's User-Agent starts with
// (claude-code/2.1.314, codex-mcp-client/0.165.0). One that names no
// product of its own, only an HTTP library or runtime (Pi's and
// OpenCode's MCP clients fetch as node or Bun), a browser or Electron
// (PI-Desktop), or nothing, is the agent the router's address is for
// (HubMCPPath<agent>, the entry magpie wrote into that agent's config),
// when it is for one: else Magpie Artifacts and Memory keep nobody, and a
// comment on a page Pi published went to Claude Code (czr on Discord).
func HubClient(r *http.Request, agent string) string {
	ua := strings.TrimSpace(r.Header.Get("User-Agent"))
	c, _, _ := strings.Cut(ua, " ")
	if id := HubAgentOf(agent); id != "" {
		if a := usage.AgentOf(ua); a == "other" || usage.IsLibrary(a) {
			return id
		}
	}
	return c
}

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
