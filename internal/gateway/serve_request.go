package gateway

import (
	"cmp"
	"fmt"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

// readRequest takes the request as it came, fixes what every route reads
// in the body, and sets up masking and the reply's model name.
func (rq *serveTurn) readRequest() {
	from := rq.from
	rq.start = time.Now()
	// the agent's request as it came, for the first serve alone: magpie's
	// own asks in its name go as magpie makes them (plugin_as_sent.go)
	rq.r = takeAsSent(rq.r)
	// magpie's own ask made while serving an agent's request — a search,
	// an image description, a classifier asked through chat — is held to
	// the accounts magpie's own requests are set to, not the agent's
	// (ownHeld)
	rq.r = ownHeld(rq.r)
	// a client's "off" is magpie's none, for every route and check below
	// that reads the body's effort (plugins#334)
	rq.body = offAsNone(from, rq.body)
	// inline base64 goes in the standard alphabet, padded, which every
	// vendor reads, on every route below and for every check that reads
	// an image's bytes (picture/base64.go, #5697)
	rq.body = picture.StdBase64Body(from, rq.body)
	// a HEIC photo goes as JPEG (or PNG), which every vendor takes, on
	// every route below (picture/heic.go)
	rq.body = picture.HEICAsJPEG(from, rq.body)
	// Replace truncated inline images before any route reads the request.
	rq.body = picture.BrokenAsText(from, rq.body)
	// the upstream names in force for this request, read once here rather
	// than once per place a name is looked up below
	rq.r = withWires(rq.r)
	// whose reasoning a client that doesn't keep it is given back
	// (reasoning_recall.go)
	rq.r = withRecallScope(rq.r)
	// secrets go as placeholders and come back as they were; the log has
	// what the vendor saw and said. plain is the body as the agent wrote
	// it, for a request that goes only where the user said it may go
	// unmasked (unredactedRoute). The body is masked once the route is
	// known (below): one that goes as written isn't masked on its way,
	// where masking it took up to minutes for nothing (#3973)
	rq.plain = rq.body
	rq.maskDone, rq.sentWhole = false, false
	rq.unmask = func() {}
	rq.askedFor = modelOf(rq.body) // as it reaches serve, which an error in its stream names (keptAlive)
	// the reply's model the one asked for when it went out under another
	// name, or the member that answered, when asked for (#822). Both
	// writers hold a whole body until the handler is done, the namer
	// outside: the values are put back first, into the namer, and then it
	// writes what it holds. The other way round it wrote nothing, and the
	// values came back after it, into a buffer no one wrote: a 200 with
	// an empty body whenever a value was masked (#4129)
	rq.w, rq.r, rq.named = withMemberNames(rq.w, rq.r, from, rq.askedFor)
}

// askedModel reads the model the request names, as the agent's list shows
// it, and an effort that comes with it.
func (rq *serveTurn) askedModel() {
	askedFor := rq.askedFor
	// an observer may want the bodies uncut (the OTLP export, #538): the
	// request is already whole in memory, so keep it as it came, and the
	// reply goes to a spool as it streams
	rq.wholeBodies = usage.ObservedBodies() == usage.WholeBodies
	// WorkBuddy names a model by the name its list shows it under, given
	// as its id with the provider left out of the names (buddyIDs in
	// internal/agent): the model of that name, before any other a bare
	// id would find. The reply keeps the name asked for (askedFor)
	byName := askedFor
	if id, ok := namedFor(rq.r, askedFor); ok {
		rq.body = fastjson.WithModel(rq.body, id)
		rq.plain = fastjson.WithModel(rq.plain, id)
		byName = id
	}
	// a model asked for at an effort of its own (a Claude Code tier, #536)
	// is the model, every try of it asked for that effort
	rq.asked, rq.askedEffort = askedAt(byName)
	if rq.askedEffort != "" {
		rq.body = fastjson.WithModel(rq.body, rq.asked)
		rq.plain = fastjson.WithModel(rq.plain, rq.asked)
	}
}

// beginCall starts the request's record: who called, its session, its
// kind, and the reply counted as it reaches the agent.
func (rq *serveTurn) beginCall() {
	from := rq.from
	start, wholeBodies := rq.start, rq.wholeBodies
	rq.capture = &captureResponseWriter{ResponseWriter: rq.w}
	if wholeBodies {
		rq.capture.whole = &spool{limit: wholeBodyLimit, pattern: "magpie-whole-*"}
	}
	rq.w = rq.capture
	// the agent it is recorded as, the one on the computer it was passed
	// on from for a remote magpie's request; agent the one that sent it,
	// which what is done with it goes by
	rq.who, rq.agent = callerOf(rq.r), agentOf(rq.r)
	// the agent a group's rules match: the one another magpie passed the
	// request on for, else agent (#8885)
	rq.ruleAgent = ruleAgentOf(rq.r)
	rq.metadata = requestSessionMetadata(rq.r.Header, rq.body)
	codexSub, codexParent := codexPluginSubagent(cmp.Or(rq.who.agent, rq.agent), rq.r.Header, rq.body)
	rq.r = rq.r.WithContext(withCodexPluginSubagent(rq.r.Context(), codexSub, codexParent))
	rq.call = Call{Time: start, From: from, Model: unprefixed(modelOf(rq.body)), Agent: rq.who.agent, Via: rq.who.via, Kind: requestCallKind(rq.r.Header, rq.metadata),
		wire: archiving(rq.r, rq.capture, start, nil), headers: headerLogOf(rq.r.Context())}
	// an agent compacting its conversation is recorded as the compaction
	// it is, as Codex's are by their header: Claude Code's compaction is a
	// call its transcript never records (skipTranscript), so this row is
	// the only place it is counted, and as a plain turn it read as no
	// compaction at all (shangyuan0818 on Discord), the OTel export left
	// it to that transcript, and its reply ended the agent's turn
	if rq.call.Kind == "" && (factsOf(from, rq.plain).compact || wire.UnaryCompact(rq.r)) {
		rq.call.Kind = KindCompact
	}
	// Claude Code's auto mode classifier and AgentSummary name themselves
	// nowhere: told by their content, recorded as inferred
	if rq.call.Kind == "" {
		rq.call.Kind = inferredKind(rq.r, from, rq.body)
	}
	// the reply counted as it reaches the agent, for the Routing page
	// while it is out (#4951); learned from once it ends
	rq.capture.live = liveBegin(inflightOf(rq.r.Context()), rq.call.Model, from)
}

// recorders counts the request against its agent and sets up how a
// request turned away before any provider is asked is logged.
func (rq *serveTurn) recorders() {
	s, from := rq.s, rq.from
	start, capture, agent := rq.start, rq.capture, rq.agent
	logBody := rq.logBody
	switch rq.call.Kind {
	case "web_search":
		rq.call.For = searchFor(rq.r.Context())
	case "vision":
		rq.call.For = describedFor(rq.r.Context())
	}
	usage.Saw(agent)
	rq.finishCapture = func() {
		rq.call.ResponseBody = capture.body.text()
		rq.call.ResponseTruncated = capture.body.truncated
		if capture.whole != nil {
			rq.call.wholeOutCut = capture.whole.cut()
			if b, err := capture.whole.read(); err == nil {
				rq.call.wholeOut = b
			}
		}
	}
	// the usage row of a request turned away before any provider was asked:
	// the ledger says it failed and why. The recent-calls entry is the
	// usual one at the end of serve, so a caller that only wants the row
	// (a lane refusal, which returns to serve's end) does not call
	// turnedAway and record twice.
	rq.logged = func() {
		rec := usage.Record{RouteID: rq.call.Route, Time: start, Agent: rq.call.Agent, Via: rq.call.Via, Provider: rq.call.Provider, Model: rq.call.Model, Requested: rq.call.Model,
			Millis: rq.call.Millis, Status: rq.call.Status, Rejected: true, Session: sessionOf(rq.r.Header), NativeSession: nativeSessionOf(rq.r.Header), Kind: rq.call.Kind, Endpoint: endpointOf(rq.r, from, "", provider.Provider{}, ""), Archive: rq.call.archiveName()}
		failedWith(&rec, rq.call.Status, rq.call.Error, rq.call.Usage.ErrType)
		withBodies(&rec, &rq.call)
		appendUsage(rq.r, rec)
	}
	// a request turned away before any provider was asked is in the log
	// as the failure it was, with the reason
	rq.turnedAway = func() {
		if !rq.maskDone {
			// sent nowhere: the log has it masked, or not at all
			logBody(maskedCopy(rq.r.Context(), rq.body))
		}
		rq.finishCapture()
		// on the Routing page too, with why: the usage log alone had it
		s.turnedAwayRoute(rq.r, &rq.call, start)
		rq.call.Millis = time.Since(start).Milliseconds()
		s.record(rq.call)
		rq.logged()
	}
}

// standIn puts the request on another model where something stands in for
// the one asked: Claude Desktop's check, T3's threads, Codex's memory,
// suggestions and subagents, DSH's compaction.
func (rq *serveTurn) standIn() {
	s, from := rq.s, rq.from
	agent := rq.agent
	// a model's id without a provider in it that names a routing group is
	// the group's, as "group/<id>" is, rather than one provider's that
	// serves it: the Routing view shows the group it went to
	rq.asked = rq.call.Model
	rq.move = func(to, why string) {
		if why != "" && to != "" && to != rq.call.Model {
			rq.moved = &ModelMove{To: to, Why: why}
		}
	}
	if agent == "claude-desktop" {
		sub, _ := subagentOf(rq.r.Header)
		probe := desktopProbe(rq.body)
		rq.desktopCheck = probe
		var why string
		rq.asked, why = desktopMove(rq.asked, rq.body, claudeCodeAsks(rq.r), sub != "")
		rq.move(rq.asked, why)
		if probe {
			// tagged on the Routing page and in the ledger as the check it
			// is: Desktop names its model itself, the first listed when no
			// Claude-named model is, so the row read as Desktop asking for
			// a model the user had left while the answer came from the
			// one chosen in its menu (cybercaius on Discord, v0.1.2212)
			if rq.call.Kind == "" {
				rq.call.Kind = KindDesktopCheck
			}
			// its check, asked for room every model answers in
			if b, ok := withTokenFloor(rq.body, desktopProbeTokens); ok {
				rq.body = b
			}
			if b, ok := withTokenFloor(rq.plain, desktopProbeTokens); ok {
				rq.plain = b
			}
		}
	} else if agent == ScienceID {
		rq.asked = scienceTurn(rq.asked, rq.body)
	}
	// a stand-in that is a tier at an effort of its own ("<model>:<level>",
	// #536) is that model at that level, as were it asked for so
	at := func(m string) string {
		m, e := askedAt(m)
		if rq.askedEffort == "" {
			rq.askedEffort = e
		}
		return m
	}
	// a name that is a routing group's — its id or name bare, or Codex's
	// spelling of a group's model (#750) — is that group, as asked for or
	// as an agent's config names its stand-in
	grouped := func(m string) string {
		if id, ok := ownFirst(rq.r, agent, m); ok {
			// a bare name the agent's own subscription serves: there,
			// before a group magpie found or another vendor
			return id
		}
		if id, ok := keyGroupFor(rq.r, m); ok {
			return id
		}
		if id, ok := provider.AutoStandInFor(agent, m); ok {
			// a group magpie found, while the user has those off: its
			// model from one provider, rather than refused
			return id
		}
		return m
	}
	// Claude Code's auto mode check, which the usage caps set on accounts
	// and keys don't hold (capsPass), told before the body is changed
	rq.passCaps = capsPass(rq.r, agent, from, rq.body)
	t3 := t3ClaudeCode(rq.r)
	if t3 {
		s.t3Leads.saw(rq.r, rq.call.Model)
	}
	if m := s.t3ThreadTo(rq.r, rq.asked); m != "" {
		// T3 Code's Claude Code naming the thread's model for a tier, its
		// small calls or its auto mode classifier: the model its thread's
		// own turns are on, never Claude Code's own settings
		rq.asked = grouped(at(m))
		rq.move(m, movedT3Thread)
	} else if g := grouped(rq.asked); g != rq.asked {
		rq.asked = g
	}
	if m, why := s.codexMemoryStandIn(rq.r, rq.call.Agent, agent, rq.call.Kind, rq.asked, rq.body); m != "" {
		rq.asked = m
		rq.move(m, why)
	}
	// DSH's compaction on the model set for it, not the session's, whose
	// provider may be the one out of its limit (#5395)
	if m := dshCompactTo(rq.r, agent, rq.call.Kind, rq.asked); m != "" {
		rq.asked = m
		rq.move(m, movedDshCompact)
	}
	// and, its provider out of its limit, on the same model from another
	// provider, else on a model of DSH's list that holds the conversation:
	// DSH compacts on the model it switches away from
	if m, why := s.dshCompactElsewhere(rq.r, agent, rq.call.Kind, rq.asked, rq.body, from); m != "" {
		rq.asked = m
		rq.move(m, why)
	}
	// the Codex app's prompt suggestions on the model set for them, not
	// the one its server names, which falls back to the provider's
	// default ("auto") on magpie; one the ChatGPT backend's route already
	// put there is recorded as asked for the model it was
	if was := codex.SuggestionsAskedOf(rq.r); was != "" && was != rq.call.Model {
		to := rq.call.Model
		rq.call.Model = was
		rq.move(to, codex.MovedSuggestions)
	} else if m := codexSuggestionsTo(rq.r, agent, rq.call.Kind, rq.asked); m != "" {
		rq.asked = m
		rq.move(m, codex.MovedSuggestions)
	}
	// a Codex subagent on the model set for Codex's subagents, whatever
	// its lead asked for (willz on Discord), and a Claude Desktop
	// subagent's tool turn on the one set for Desktop's; one already put
	// on it by the ChatGPT backend's route is recorded as asked for the
	// model it was
	rq.subagent = codex.SubagentPickOf(rq.r)
	if rq.subagent == nil {
		rq.subagent = s.codexSubagentPick(rq.r, agent, rq.call.Kind, rq.call.Model, rq.body, false)
	}
	var desktopPick *codex.SubagentPick
	if rq.subagent == nil {
		desktopPick = desktopSubagentPick(rq.r, agent, rq.call.Model, rq.asked, rq.body)
		rq.subagent = desktopPick
	}
	// Antigravity CLI's subagents and swarm workers, which name only agy's
	// own Gemini models, on the model set for them (songlairui on X)
	if rq.subagent == nil {
		rq.subagent = agySubagentPick(rq.r, agent, from, rq.call.Model, rq.asked)
	}
	if rq.subagent.Moved() {
		rq.call.Model, rq.asked = rq.subagent.Asked, rq.subagent.To
	}
	rq.subagentEffort = desktopSubagentEffort(rq.r, agent, rq.body, desktopPick)
	if rq.subagentEffort != "" {
		rq.askedEffort = rq.subagentEffort
	}
	// any Claude Code subagent's turn, moved or not, for the Routing page's tag
	rq.subagentID = subagentTurnOf(rq.r, agent, rq.call.Kind, rq.body, desktopPick != nil || rq.subagentEffort != "")
}

// resolveModel finds the provider and model the request names, and turns
// away one that is unknown, switched off or left unticked.
func (rq *serveTurn) resolveModel() bool {
	s, from := rq.s, rq.from
	agent, turnedAway := rq.agent, rq.turnedAway
	if _, held := keyHolds(rq.r); !held {
		// auto groups off: a bare name several vendors serve, none the
		// agent's own, goes to none of them (freefcw on X)
		if ids := provider.OffSpread(agent, rq.asked); len(ids) > 0 {
			rq.call.Status, rq.call.Error = 400, "model on several providers"
			writeError(rq.w, from, 400, offSpreadRefused(rq.call.Model, ids))
			turnedAway()
			return true
		}
	}
	var ok bool
	rq.p, rq.model, ok = provider.Resolve(rq.asked)
	if !ok && provider.RelistForMissing(rq.r.Context(), rq.asked) {
		// a plugin's list left it out while its vendor answered a
		// narrower one (Kiro asked from China lists no Claude, ajyxqo8 on
		// Discord): read again, it may be back
		rq.p, rq.model, ok = provider.Resolve(rq.asked)
	}
	if !ok {
		// a claude-* id no list has: the Claude subscription's account is
		// asked for it, not answered 404 here, as its list is only what
		// its Claude Code last fetched (DD on Discord: Mythos 5.2)
		rq.p, rq.model, ok = provider.ClaudeUnlisted(rq.asked)
	}
	// a model the user disabled (#1867) — asked by its id, the model a
	// sub-agent was put on, a group with every model in it disabled — is
	// refused here, before anything is sent anywhere; a group with one
	// left goes on without the rest (provider.membersIn)
	if msg, off := idOff(rq.asked); off {
		rq.call.Status, rq.call.Error = 403, "model disabled"
		writeError(rq.w, from, 403, toldOff(rq.r, rq.asked, msg))
		turnedAway()
		return true
	}
	// nor one the user left unticked in its provider's model list: its
	// picks are what it serves, asked by name too (JackyFill on X). A
	// model the user set for the request (a Claude Code tier, a Codex
	// side call's, DSH's compaction: moved; a subagent's) is theirs,
	// ticked or not.
	if msg, off := untickedOff(rq.asked); off && rq.moved == nil && !rq.subagent.Moved() {
		rq.call.Status, rq.call.Error = 403, "model unticked"
		writeError(rq.w, from, 403, toldOff(rq.r, rq.asked, msg))
		turnedAway()
		return true
	}
	if ok {
		s.rememberCodexTurn(rq.r, rq.call.Agent, agent, rq.call.Kind, rq.asked)
	}
	if !ok {
		rq.call.Status, rq.call.Error = 404, "unknown model"
		// how a provider or group the gateway key wasn't given stands is
		// not its to read: such a key is told magpie knows no such model,
		// with only the models it may use (aiandcloud on X)
		told := nameTold(rq.r, rq.asked)
		if off, isOff := provider.SwitchedOff(rq.asked); isOff && told {
			rq.call.Error = "provider switched off"
			writeError(rq.w, from, 404, switchedOff(off, rq.call.Model))
			turnedAway()
			return true
		}
		msg := unknownModel(rq.r, rq.call.Model, "")
		if (agent == "claude-desktop" || agent == ScienceID) && rq.moved == nil && magpieAliasAsked(rq.asked) {
			// Claude Desktop's or Science's menu, read before the model
			// left magpie: said so, and the list magpie wrote for it
			// brought up to date, rather than another model answering
			// (fishstar on Discord)
			app := "Claude Desktop"
			if agent == ScienceID {
				app = "Claude Science"
			}
			msg = menuStale(app, rq.asked)
		} else if rq.moved != nil && rq.asked != rq.call.Model {
			// magpie put it on another model (Claude Desktop's moves), and
			// that one is gone: name it, not the one the client asked for,
			// which magpie serves (#6719: "magpie knows no model X; did
			// you mean X?")
			msg = unknownModel(rq.r, rq.asked, fmt.Sprintf(" (magpie sent this request for %q there)", rq.call.Model))
		}
		if g, ok := provider.DisabledGroup(rq.asked); ok && told {
			rq.call.Error = "group switched off"
			msg = fmt.Sprintf("the routing group %s is switched off in Magpie, so %q is not served; switch it on again on Magpie's Routing page to use it", g.Name, rq.call.Model)
		} else if g, _, ok := provider.FindGroup(rq.asked); ok && g.Decides() && told {
			// a group of decision models answers System One, not this
			rq.call.Status, rq.call.Error = 400, "a decision group"
			writeError(rq.w, from, 400, decisionGroupRefused(g))
			turnedAway()
			return true
		} else if g, ok := emptyGroup(rq.asked); ok && told {
			// a group of its own with nothing in it now — its patterns
			// match no model served (#766) — said so, not the whole list
			msg = emptyGroupError(g)
		}
		writeError(rq.w, from, 404, msg)
		turnedAway()
		return true
	}
	if rq.p.OnlyDecides(rq.model) {
		// Jev answers questions about a message, not the message
		rq.call.Status, rq.call.Error = 400, "a decision model"
		writeError(rq.w, from, 400, decisionModelRefused(rq.call.Model))
		turnedAway()
		return true
	}
	return false
}
