package gateway

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/antigravity"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/gateway/websearch"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/copilot"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
)

// serve routes one parsed-enough request to its provider.
func (s *Server) serve(w http.ResponseWriter, r *http.Request, from provider.Protocol, body []byte) {
	start := time.Now()
	// the agent's request as it came, for the first serve alone: magpie's
	// own asks in its name go as magpie makes them (plugin_as_sent.go)
	r = takeAsSent(r)
	// magpie's own ask made while serving an agent's request — a search,
	// an image description, a classifier asked through chat — is held to
	// the accounts magpie's own requests are set to, not the agent's
	// (ownHeld)
	r = ownHeld(r)
	// a client's "off" is magpie's none, for every route and check below
	// that reads the body's effort (plugins#334)
	body = offAsNone(from, body)
	// inline base64 goes in the standard alphabet, padded, which every
	// vendor reads, on every route below and for every check that reads
	// an image's bytes (picture/base64.go, #5697)
	body = picture.StdBase64Body(from, body)
	// a HEIC photo goes as JPEG (or PNG), which every vendor takes, on
	// every route below (picture/heic.go)
	body = picture.HEICAsJPEG(from, body)
	// Replace truncated inline images before any route reads the request.
	body = picture.BrokenAsText(from, body)
	// the upstream names in force for this request, read once here rather
	// than once per place a name is looked up below
	r = withWires(r)
	// whose reasoning a client that doesn't keep it is given back
	// (reasoning_recall.go)
	r = withRecallScope(r)
	// secrets go as placeholders and come back as they were; the log has
	// what the vendor saw and said. plain is the body as the agent wrote
	// it, for a request that goes only where the user said it may go
	// unmasked (unredactedRoute). The body is masked once the route is
	// known (below): one that goes as written isn't masked on its way,
	// where masking it took up to minutes for nothing (#3973)
	plain := body
	var maskedHits maskHits
	maskDone, sentWhole := false, false
	unmask := func() {}
	askedFor := modelOf(body) // as it reaches serve, which an error in its stream names (keptAlive)
	// the reply's model the one asked for when it went out under another
	// name, or the member that answered, when asked for (#822). Both
	// writers hold a whole body until the handler is done, the namer
	// outside: the values are put back first, into the namer, and then it
	// writes what it holds. The other way round it wrote nothing, and the
	// values came back after it, into a buffer no one wrote: a 200 with
	// an empty body whenever a value was masked (#4129)
	w, r, named := withMemberNames(w, r, from, askedFor)
	defer func() {
		unmask()
		named()
	}()
	// an observer may want the bodies uncut (the OTLP export, #538): the
	// request is already whole in memory, so keep it as it came, and the
	// reply goes to a spool as it streams
	wholeBodies := usage.ObservedBodies() == usage.WholeBodies
	// WorkBuddy names a model by the name its list shows it under, given
	// as its id with the provider left out of the names (buddyIDs in
	// internal/agent): the model of that name, before any other a bare
	// id would find. The reply keeps the name asked for (askedFor)
	byName := askedFor
	if id, ok := namedFor(r, askedFor); ok {
		body = fastjson.WithModel(body, id)
		plain = fastjson.WithModel(plain, id)
		byName = id
	}
	// a model asked for at an effort of its own (a Claude Code tier, #536)
	// is the model, every try of it asked for that effort
	asked, askedEffort := askedAt(byName)
	if askedEffort != "" {
		body = fastjson.WithModel(body, asked)
		plain = fastjson.WithModel(plain, asked)
	}
	// the body as the agent wrote it is rarely the one read (requestModel,
	// spawnAgentModels and the Lite lift each write a new one), and its
	// turn, folder and git are read from it two or three times (affine,
	// dirOf, a pause by folder): held, one parse serves them all
	// (factsOf), where each read parsed the whole conversation again,
	// ~27 MB a time for a 4 MB Codex request (XiaoYin_OK on X)
	if rel := fastjson.HoldScoped(plain, nil); rel != nil {
		defer rel()
	}
	capture := &captureResponseWriter{ResponseWriter: w}
	if wholeBodies {
		capture.whole = &spool{limit: wholeBodyLimit, pattern: "magpie-whole-*"}
	}
	w = capture
	// the agent it is recorded as, the one on the computer it was passed
	// on from for a remote magpie's request; agent the one that sent it,
	// which what is done with it goes by
	who, agent := callerOf(r), agentOf(r)
	// the agent a group's rules match: the one another magpie passed the
	// request on for, else agent (#8885)
	ruleAgent := ruleAgentOf(r)
	metadata := requestSessionMetadata(r.Header, body)
	codexSub, codexParent := codexPluginSubagent(cmp.Or(who.agent, agent), r.Header, body)
	r = r.WithContext(withCodexPluginSubagent(r.Context(), codexSub, codexParent))
	var clientResponseID string // only a reply released to the client owns this ID
	call := Call{Time: start, From: from, Model: unprefixed(modelOf(body)), Agent: who.agent, Via: who.via, Kind: requestCallKind(r.Header, metadata),
		wire: archiving(r, capture, start, nil), headers: headerLogOf(r.Context())}
	// an agent compacting its conversation is recorded as the compaction
	// it is, as Codex's are by their header: Claude Code's compaction is a
	// call its transcript never records (skipTranscript), so this row is
	// the only place it is counted, and as a plain turn it read as no
	// compaction at all (shangyuan0818 on Discord), the OTel export left
	// it to that transcript, and its reply ended the agent's turn
	if call.Kind == "" && (factsOf(from, plain).compact || wire.UnaryCompact(r)) {
		call.Kind = KindCompact
	}
	// Claude Code's auto mode classifier and AgentSummary name themselves
	// nowhere: told by their content, recorded as inferred
	if call.Kind == "" {
		call.Kind = inferredKind(r, from, body)
	}
	// the reply counted as it reaches the agent, for the Routing page
	// while it is out (#4951); learned from once it ends
	capture.live = liveBegin(inflightOf(r.Context()), call.Model, from)
	defer func() { capture.live.finish(call.Status >= 400, call.Usage.Output) }()
	// the log has the body as it went: masked, or as written where it
	// went so
	logBody := func(b []byte) {
		call.RequestBody, call.RequestTruncated = s.keptRequestBody(b)
		if wholeBodies {
			call.wholeIn = b
		}
		if call.wire != nil {
			call.wire.body = b
		}
	}
	defer discardArchive(capture)
	r, watched := observeRequest(r, call.Kind, body)
	// what the request's tries send up to the vendor is summed in its
	// context, where forwardOnce and codexBackend add each try's bytes,
	// for the ledger row to read (#4456)
	r = r.WithContext(s.countBytes(r.Context()))
	defer func() { watched.end(call, time.Since(start).Milliseconds()) }()
	switch call.Kind {
	case "web_search":
		call.For = searchFor(r.Context())
	case "vision":
		call.For = describedFor(r.Context())
	}
	usage.Saw(agent)
	finishCapture := func() {
		call.ResponseBody = capture.body.text()
		call.ResponseTruncated = capture.body.truncated
		if capture.whole != nil {
			call.wholeOutCut = capture.whole.cut()
			if b, err := capture.whole.read(); err == nil {
				call.wholeOut = b
			}
		}
	}
	// the usage row of a request turned away before any provider was asked:
	// the ledger says it failed and why. The recent-calls entry is the
	// usual one at the end of serve, so a caller that only wants the row
	// (a lane refusal, which returns to serve's end) does not call
	// turnedAway and record twice.
	logged := func() {
		rec := usage.Record{RouteID: call.Route, Time: start, Agent: call.Agent, Via: call.Via, Provider: call.Provider, Model: call.Model, Requested: call.Model,
			Millis: call.Millis, Status: call.Status, Rejected: true, Session: sessionOf(r.Header), NativeSession: nativeSessionOf(r.Header), Kind: call.Kind, Endpoint: endpointOf(r, from, "", provider.Provider{}, ""), Archive: call.archiveName()}
		failedWith(&rec, call.Status, call.Error, call.Usage.ErrType)
		withBodies(&rec, &call)
		appendUsage(r, rec)
	}
	// a request turned away before any provider was asked is in the log
	// as the failure it was, with the reason
	turnedAway := func() {
		if !maskDone {
			// sent nowhere: the log has it masked, or not at all
			logBody(maskedCopy(r.Context(), body))
		}
		finishCapture()
		// on the Routing page too, with why: the usage log alone had it
		s.turnedAwayRoute(r, &call, start)
		call.Millis = time.Since(start).Milliseconds()
		s.record(call)
		logged()
	}
	// a model's id without a provider in it that names a routing group is
	// the group's, as "group/<id>" is, rather than one provider's that
	// serves it: the Routing view shows the group it went to
	asked = call.Model
	// a stand-in below that puts the request on another model says so
	// on its route, and why (Route.Moved)
	var moved *ModelMove
	move := func(to, why string) {
		if why != "" && to != "" && to != call.Model {
			moved = &ModelMove{To: to, Why: why}
		}
	}
	desktopCheck := false // Claude Desktop's check that the gateway answers
	if agent == "claude-desktop" {
		sub, _ := subagentOf(r.Header)
		probe := desktopProbe(body)
		desktopCheck = probe
		var why string
		asked, why = desktopMove(asked, body, claudeCodeAsks(r), sub != "")
		move(asked, why)
		if probe {
			// tagged on the Routing page and in the ledger as the check it
			// is: Desktop names its model itself, the first listed when no
			// Claude-named model is, so the row read as Desktop asking for
			// a model the user had left while the answer came from the
			// one chosen in its menu (cybercaius on Discord, v0.1.2212)
			if call.Kind == "" {
				call.Kind = KindDesktopCheck
			}
			// its check, asked for room every model answers in
			if b, ok := withTokenFloor(body, desktopProbeTokens); ok {
				body = b
			}
			if b, ok := withTokenFloor(plain, desktopProbeTokens); ok {
				plain = b
			}
		}
	} else if agent == ScienceID {
		asked = scienceTurn(asked, body)
	}
	// a stand-in that is a tier at an effort of its own ("<model>:<level>",
	// #536) is that model at that level, as were it asked for so
	at := func(m string) string {
		m, e := askedAt(m)
		if askedEffort == "" {
			askedEffort = e
		}
		return m
	}
	// a name that is a routing group's — its id or name bare, or Codex's
	// spelling of a group's model (#750) — is that group, as asked for or
	// as an agent's config names its stand-in
	grouped := func(m string) string {
		if id, ok := ownFirst(r, agent, m); ok {
			// a bare name the agent's own subscription serves: there,
			// before a group magpie found or another vendor
			return id
		}
		if id, ok := keyGroupFor(r, m); ok {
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
	passCaps := capsPass(r, agent, from, body)
	t3 := t3ClaudeCode(r)
	if t3 {
		s.t3Leads.saw(r, call.Model)
	}
	if m := s.t3ThreadTo(r, asked); m != "" {
		// T3 Code's Claude Code naming the thread's model for a tier, its
		// small calls or its auto mode classifier: the model its thread's
		// own turns are on, never Claude Code's own settings
		asked = grouped(at(m))
		move(m, movedT3Thread)
	} else if g := grouped(asked); g != asked {
		asked = g
	}
	if m, why := s.codexMemoryStandIn(r, call.Agent, agent, call.Kind, asked, body); m != "" {
		asked = m
		move(m, why)
	}
	// DSH's compaction on the model set for it, not the session's, whose
	// provider may be the one out of its limit (#5395)
	if m := dshCompactTo(r, agent, call.Kind, asked); m != "" {
		asked = m
		move(m, movedDshCompact)
	}
	// and, its provider out of its limit, on the same model from another
	// provider, else on a model of DSH's list that holds the conversation:
	// DSH compacts on the model it switches away from
	if m, why := s.dshCompactElsewhere(r, agent, call.Kind, asked, body, from); m != "" {
		asked = m
		move(m, why)
	}
	// the Codex app's prompt suggestions on the model set for them, not
	// the one its server names, which falls back to the provider's
	// default ("auto") on magpie; one the ChatGPT backend's route already
	// put there is recorded as asked for the model it was
	if was := codex.SuggestionsAskedOf(r); was != "" && was != call.Model {
		to := call.Model
		call.Model = was
		move(to, codex.MovedSuggestions)
	} else if m := codexSuggestionsTo(r, agent, call.Kind, asked); m != "" {
		asked = m
		move(m, codex.MovedSuggestions)
	}
	// a Codex subagent on the model set for Codex's subagents, whatever
	// its lead asked for (willz on Discord), and a Claude Desktop
	// subagent's tool turn on the one set for Desktop's; one already put
	// on it by the ChatGPT backend's route is recorded as asked for the
	// model it was
	subagent := codex.SubagentPickOf(r)
	if subagent == nil {
		subagent = s.codexSubagentPick(r, agent, call.Kind, call.Model, body, false)
	}
	var desktopPick *codex.SubagentPick
	if subagent == nil {
		desktopPick = desktopSubagentPick(r, agent, call.Model, asked, body)
		subagent = desktopPick
	}
	// Antigravity CLI's subagents and swarm workers, which name only agy's
	// own Gemini models, on the model set for them (songlairui on X)
	if subagent == nil {
		subagent = agySubagentPick(r, agent, from, call.Model, asked)
	}
	if subagent.Moved() {
		call.Model, asked = subagent.Asked, subagent.To
	}
	subagentEffort := desktopSubagentEffort(r, agent, body, desktopPick)
	if subagentEffort != "" {
		askedEffort = subagentEffort
	}
	// any Claude Code subagent's turn, moved or not, for the Routing page's tag
	subagentID := subagentTurnOf(r, agent, call.Kind, body, desktopPick != nil || subagentEffort != "")
	if _, held := keyHolds(r); !held {
		// auto groups off: a bare name several vendors serve, none the
		// agent's own, goes to none of them (freefcw on X)
		if ids := provider.OffSpread(agent, asked); len(ids) > 0 {
			call.Status, call.Error = 400, "model on several providers"
			writeError(w, from, 400, offSpreadRefused(call.Model, ids))
			turnedAway()
			return
		}
	}
	p, model, ok := provider.Resolve(asked)
	if !ok && provider.RelistForMissing(r.Context(), asked) {
		// a plugin's list left it out while its vendor answered a
		// narrower one (Kiro asked from China lists no Claude, ajyxqo8 on
		// Discord): read again, it may be back
		p, model, ok = provider.Resolve(asked)
	}
	if !ok {
		// a claude-* id no list has: the Claude subscription's account is
		// asked for it, not answered 404 here, as its list is only what
		// its Claude Code last fetched (DD on Discord: Mythos 5.2)
		p, model, ok = provider.ClaudeUnlisted(asked)
	}
	// a model the user disabled (#1867) — asked by its id, the model a
	// sub-agent was put on, a group with every model in it disabled — is
	// refused here, before anything is sent anywhere; a group with one
	// left goes on without the rest (provider.membersIn)
	if msg, off := idOff(asked); off {
		call.Status, call.Error = 403, "model disabled"
		writeError(w, from, 403, toldOff(r, asked, msg))
		turnedAway()
		return
	}
	// nor one the user left unticked in its provider's model list: its
	// picks are what it serves, asked by name too (JackyFill on X). A
	// model the user set for the request (a Claude Code tier, a Codex
	// side call's, DSH's compaction: moved; a subagent's) is theirs,
	// ticked or not.
	if msg, off := untickedOff(asked); off && moved == nil && !subagent.Moved() {
		call.Status, call.Error = 403, "model unticked"
		writeError(w, from, 403, toldOff(r, asked, msg))
		turnedAway()
		return
	}
	if ok {
		s.rememberCodexTurn(r, call.Agent, agent, call.Kind, asked)
	}
	if !ok {
		call.Status, call.Error = 404, "unknown model"
		// how a provider or group the gateway key wasn't given stands is
		// not its to read: such a key is told magpie knows no such model,
		// with only the models it may use (aiandcloud on X)
		told := nameTold(r, asked)
		if off, isOff := provider.SwitchedOff(asked); isOff && told {
			call.Error = "provider switched off"
			writeError(w, from, 404, switchedOff(off, call.Model))
			turnedAway()
			return
		}
		msg := unknownModel(r, call.Model, "")
		if (agent == "claude-desktop" || agent == ScienceID) && moved == nil && magpieAliasAsked(asked) {
			// Claude Desktop's or Science's menu, read before the model
			// left magpie: said so, and the list magpie wrote for it
			// brought up to date, rather than another model answering
			// (fishstar on Discord)
			app := "Claude Desktop"
			if agent == ScienceID {
				app = "Claude Science"
			}
			msg = menuStale(app, asked)
		} else if moved != nil && asked != call.Model {
			// magpie put it on another model (Claude Desktop's moves), and
			// that one is gone: name it, not the one the client asked for,
			// which magpie serves (#6719: "magpie knows no model X; did
			// you mean X?")
			msg = unknownModel(r, asked, fmt.Sprintf(" (magpie sent this request for %q there)", call.Model))
		}
		if g, ok := provider.DisabledGroup(asked); ok && told {
			call.Error = "group switched off"
			msg = fmt.Sprintf("the routing group %s is switched off in Magpie, so %q is not served; switch it on again on Magpie's Routing page to use it", g.Name, call.Model)
		} else if g, _, ok := provider.FindGroup(asked); ok && g.Decides() && told {
			// a group of decision models answers System One, not this
			call.Status, call.Error = 400, "a decision group"
			writeError(w, from, 400, decisionGroupRefused(g))
			turnedAway()
			return
		} else if g, ok := emptyGroup(asked); ok && told {
			// a group of its own with nothing in it now — its patterns
			// match no model served (#766) — said so, not the whole list
			msg = emptyGroupError(g)
		}
		writeError(w, from, 404, msg)
		turnedAway()
		return
	}
	if p.OnlyDecides(model) {
		// Jev answers questions about a message, not the message
		call.Status, call.Error = 400, "a decision model"
		writeError(w, from, 400, decisionModelRefused(call.Model))
		turnedAway()
		return
	}
	// a routing group's rules pick the member that goes first, looked at
	// before any image is taken out of the request: one may be for images
	g, ms, isGroup := provider.FindGroup(asked)
	g = g.Live() // a manual group's rules wait
	// routed as the calling key says, where it says (justforlxz on X)
	g = keyRouted(access.Caller(r.Context()), g)
	// a model on this machine or the local network that the user set to
	// go unmasked gets the request as written (lc on Discord), and it
	// isn't masked on its way, the request archive on or not: the archive
	// keeps it as it went, its secrets taken out as every archived body's
	// are, and an observer that wants the bodies is handed a copy masked
	// when it is first handed one, after the try (maskIn, #3973)
	if sentWhole = unredactedRoute(p, model, isGroup, ms); !sentWhole {
		if fp, before := maskedBefore(r); before {
			// masked by the magpie that passed it on, by the same
			// settings: it goes on as it came, that magpie puts its
			// values back, and a further magpie is told so too
			r = withMaskedAs(r, fp)
		} else {
			rw, b, done, hits, err := redactedHits(maskedFor(r.Context(), p, model, isGroup, ms), capture.ResponseWriter, body)
			if err != nil { // fails closed: never sent unmasked
				log.Printf("gateway: %v", err)
				call.Status, call.Error = maskStatus(err), err.Error()
				writeError(w, from, call.Status, err.Error())
				return
			}
			if to := maskRouteFor(r, hits); to != "" {
				// masking would change it, and the user set a model of
				// their own for that (Settings › Privacy, jessyoungyu on
				// X): it goes there as written, the masked copy and its
				// writer let go unused, and on from there only where
				// unmasked requests may go; its failure is the answer
				log.Printf("gateway: %d value(s) masking would change, sent as written to %s (Settings › Privacy)", hits.n, to)
				p, model, _ = provider.Resolve(to)
				g, ms, isGroup = provider.FindGroup(to)
				g = keyRouted(access.Caller(r.Context()), g.Live())
				sentWhole = true
				move(to, movedPrivacy)
			} else {
				capture.ResponseWriter, body, unmask, maskedHits = rw, b, done, hits
				r = withMaskedAs(r, ownMaskedAs(r.Context()))
				if hits.n > 0 {
					// masked: never the agent's words as they came
					r = dropAsSent(r)
				}
			}
		}
	}
	if sentWhole && usage.ObservedBodies() != usage.NoBodies {
		call.maskIn = &laterMasked{ctx: context.WithoutCancel(r.Context()), plain: body}
	}
	maskDone = true
	logBody(body)
	// a routing group held to some accounts holds the request to them
	// from here on, as a gateway key's accounts do
	if isGroup {
		r = heldByGroup(r, g)
	}
	// a gateway key held to some models (#882) is refused another, or a
	// group it wasn't given (groupAllowed)
	keyWho, keyHeld := keyHolds(r)
	_, accHeld := accountHolds(r)
	chose, _ := r.Context().Value(magpieChoseKey{}).(bool)
	if isGroup && !groupGiven(r, keyWho, keyHeld, g, ms) || keyHeld && !isGroup && !modelAllowed(keyWho, p, model) {
		// the model the key was checked against is named, not the one the
		// client sent: an agent that stands a request on another model
		// (Desktop's check on its list's first, a stand-in, a tier) was
		// refused for that one, and the sent one the key may well hold
		// (#4175); a group as the key's lists name it (its ref), a model
		// as provider/model, which a privacy move may have changed since
		checked := p.ID + "/" + model
		if isGroup {
			checked = g.Ref()
		}
		st, msg := keyModelRefusal(w, keyWho, checked)
		if st == http.StatusForbidden && !(isGroup && groupBarred(keyWho, g)) && moved == nil && checked != call.Model {
			// a model no stand-in moved is named as the client sent it,
			// a bare id, an alias or auto/<model>: the provider magpie
			// found it at is not the key's to learn (aiandcloud on X)
			msg = keyModelError(keyWho, call.Model)
		}
		call.Status, call.Error = st, "model not allowed for the gateway key"
		if st == http.StatusTooManyRequests {
			call.Error, call.Usage.ErrType = msg, "gateway_key_limit"
		}
		writeError(w, from, st, msg)
		turnedAway()
		return
	}
	// a model a pause rule holds for now is out of the group: not first,
	// not a failover, not where the conversation was (John on Discord: a
	// model paused in its vendor's peak hours)
	var paused []provider.Paused
	if isGroup {
		// a pause by folder (#1606) reads the folder the agent says it
		// works in; one that says none is outside every folder
		folder := ""
		if provider.PausesByFolder(g, ms) {
			folder = factsOf(from, body).dir
		}
		ms, paused = provider.PausedOut(g, ms, ruleAgent, folder, ruleClock())
		if len(ms) == 0 && len(paused) > 0 {
			call.Status, call.Error = 503, "every model paused"
			writeError(w, from, 503, pausedError(call.Model, paused))
			turnedAway()
			return
		}
	}
	// a Codex subagent's task its lead sealed — the lead answered by a
	// ChatGPT account, the group's own or Codex's — goes only to a ChatGPT
	// account, the lead's first (#619), or back to the Responses provider
	// that answered the lead, a relay of the ChatGPT backend (#1109); a
	// lead's turn with its subagent's sealed reply in it, back to the one
	// that has answered the lead's conversation (#1237); with none, it is
	// turned away before anyone is asked
	sealedTask := from == provider.Responses && codex.HasSealedAgentMessage(body)
	sealedLead := ""
	var sealers []string
	if sealedTask {
		parent := metadata.Parent
		if parent == "" {
			parent = r.Header.Get("x-codex-parent-thread-id")
		}
		scope := p.ID + "/" + model
		if isGroup {
			scope = provider.GroupPrefix + g.ID
		}
		conv := conversationID(r.Header, body)
		sealedLead = leadProvider(scope, parent)
		sealers = []string{sealedLead, leadProvider(scope, affinityID(r.Header, body))}
		readable := func() bool {
			return isGroup && slices.ContainsFunc(ms, func(m provider.Member) bool { return s.sealedReader(m.Provider, m.Model, sealers) }) || !isGroup && s.sealedReader(p, model, sealers)
		}
		if !readable() {
			// affinity let the lead go (a day since, a restart, its reply
			// broken off): the usage log still has who answered it (#1367)
			logged := loggedAnswerers(parent, conv)
			sealers = append(sealers, logged...)
			if sealedLead == "" && len(logged) > 0 {
				sealedLead = logged[0]
			}
		}
		if sealedLead == "" {
			sealedLead = sealers[1] // a lead's own turn: who answered it
		}
		if !readable() {
			// a sealed message, not a task, is left out with a note in its
			// place: the lead or subagent it was sent to goes on where it
			// is, and the sender's final result still reaches its lead as
			// text (#1613)
			if b, ok := codex.WithoutSealedMessages(body); ok {
				body = b
				sealedTask = codex.HasSealedAgentMessage(body)
			}
		}
		if sealedTask && !readable() {
			call.Status, call.Error = 400, "sealed subagent task"
			// a lead answered by a chat provider, then on one of Codex's
			// own models, is remembered as answered by the chat provider,
			// which seals nothing: Codex's model sealed it (plugins#70)
			earlier := ""
			if sealedLead != "" && !codex.CanSeal(sealedLead) {
				earlier, sealedLead = sealedLead, ""
			}
			writeError(w, from, 400, codex.SealedTaskError(call.Model, sealedLead, earlier))
			turnedAway()
			return
		}
	}
	var hit *RuleHit
	var ruleAt, words string
	var ruleReq *Request // parsed for the rules of the group or a group in it
	// a classifier's own call to a group (a group's classifier may be one)
	// asks no classifier in turn: one that is, however far round, the group
	// asking would ask itself for ever
	//
	// Nor does Claude Desktop's check (desktopProbe): it is no user's turn,
	// and it has 10 seconds to be answered as Desktop starts (8 from Test
	// connection). Asked of a group with intent rules or Effort auto, its
	// "." waited on the classifier first, up to the Classifier timeout's 8
	// seconds, so the first check after a start was cancelled as a 499
	// and the second, its verdict kept or the classifier resting, passed
	// (CyberCaius on Discord, v0.1.1847). It goes by the group's order,
	// as a model's check does.
	var ask classifier
	if r.Header.Get("User-Agent") != RouterAgent && !desktopCheck {
		// a wait magpie knows of, before a route is begun (unrouted.go),
		// one for every group the request goes through
		ask = s.askWaited(r.Context())
	}
	if isGroup && slices.ContainsFunc(ms, func(m provider.Member) bool {
		return g.Ruled() || slices.ContainsFunc(m.Via, provider.Group.Ruled)
	}) {
		if req, err := parse(from, body); err == nil {
			ruleReq, ruleAt, words = req, ruleKey(g, r.Header, req), firstWords(req)
			ruleReq.subagent = subOf(r.Header) != "" ||
				(agent == "codex" || fromCodex(r.Header)) && usage.PurposeOf(call.Kind) == "kind:collab_spawn"
		}
	}
	if ruleReq != nil && g.Ruled() {
		hit = ruleFor(ruleAt, g, ms, ruleReq, ruleAgent, ask, "")
	}
	if !isGroup && ask != nil {
		if by := provider.ModelEffortBy(p.ID, model); by != "" {
			// the decision model the user had pick this model's reasoning
			// (GoldenLoaf12h on X): the turn is decided as a group of the
			// model alone whose effort is picked per turn would decide it,
			// and the model stays the one asked for. A failed or missing
			// answer picks nothing, and the agent's effort is sent. A
			// classifier's own call, or Desktop's check, asks nothing
			if req, err := parse(from, body); err == nil {
				req.subagent = subOf(r.Header) != "" ||
					(agent == "codex" || fromCodex(r.Header)) && usage.PurposeOf(call.Kind) == "kind:collab_spawn"
				eg, ems := provider.EffortGroup(p, model, by)
				ruleAt = ruleKey(eg, r.Header, req)
				hit = ruleFor(ruleAt, eg, ems, req, agent, ask, "")
			}
		}
	}
	// Some clients send images even when the selected model is known to
	// accept text only. Reject a new image and omit images from history.
	var imageInput *bool
	if isGroup {
		// whether a member takes them
		imageInput = membersImageInput(ms)
	} else {
		var known *bool
		for _, m := range p.Available() {
			if m.ID == model {
				known = m.ImageInput
				break
			}
		}
		_, imageInput = provider.ApplyImage(p.ID, model, false, known)
	}
	// Unless a model that sees describes them to it (vision.go).
	seeing := sync.OnceValues(func() (string, bool) {
		if describing(r.Context()) {
			return "", false
		}
		return seer()
	})
	// a model its list says nothing of is text-only to a describer, as
	// agents are told: while one describes images they are told every
	// model takes them, and send the images on to be described
	//
	// One that turned an image away since magpie started is text-only
	// whatever its list or models.dev says, with a model to describe the
	// image: the model picked is given the description, not left to fail
	// over to the same model at another provider that sees (xyenon)
	//
	// The image is looked for first: most requests have none, and a look
	// for one is a scan of the body, while blindTo's look at the model
	// built its provider's whole exposed list (~28 KB on every request to
	// a provider of 20 picks it doesn't list).
	unknownSight := false
	if !isGroup && (imageInput == nil || *imageInput) && picture.HasImage(from, body) && s.blindTo(p.ID, model, imageInput) {
		if _, ok := seeing(); ok {
			no := false
			imageInput, unknownSight = &no, imageInput == nil && !s.sightRefused(p.ID, model)
		}
	}
	if imageInput != nil && !*imageInput {
		var currentImage bool
		if see, ok := seeing(); ok && picture.HasImage(from, body) {
			seen, err := s.seenBody(withDescribeFor(r.Context(), call.Agent, call.Model, sessionOf(r.Header), unknownSight), from, body, see)
			if err != nil {
				call.Status, call.Error = 502, "image not described"
				if r.Context().Err() != nil {
					call.Status, call.Error = canceled(r.Context())
				}
				writeError(w, from, 502, fmt.Sprintf("model %q can't see images, and %s couldn't describe the image for it: %v%s%s", call.Model, see, err, missingSeerNote(), autoSeerNote(see)))
				turnedAway()
				return
			}
			body = seen
		} else {
			body, currentImage = picture.TextOnlyBody(from, body)
		}
		if req, err := parse(from, body); err == nil && !currentImage {
			for _, msg := range req.Messages {
				if slices.ContainsFunc(msg.Parts, func(part ir.Part) bool { return part.Kind == ir.Image }) {
					currentImage = true
					break
				}
			}
		}
		if currentImage {
			call.Status, call.Error = 400, "model does not support image input"
			group := ""
			if isGroup {
				group = g.Name
			}
			writeError(w, from, 400, fmt.Sprintf("model %q does not support image input%s%s", call.Model, textOnlyNote(p, model, group), noSeerNote()))
			turnedAway()
			return
		}
	}
	// a video for a model its list says takes none is turned away, not
	// left out for the model to answer the words alone (#6135); a group's
	// members are picked by it below
	if !isGroup && fastjson.BodyHas(body, "video") && noVideo(p.ID, model) && hasCurrentVideo(from, body) {
		call.Status, call.Error = 400, "model does not support video input"
		writeError(w, from, 400, videoRefused(call.Model, ""))
		turnedAway()
		return
	}
	if passCaps {
		// the room a cap keeps on an account or key is the check's to use
		// (maoye_eth on X): its fallbacks and groups are passed in plan
		p.CapsPassed = true
		ms = capsPassing(ms)
	}
	// a careful provider's capped accounts read again now where what is
	// known of their usage is too old to send on (plugins#349)
	if isGroup {
		if ps, models := carefulOf(p, model, ms); anyCareful(ps) {
			readCareful(r.Context(), ps, models)
		}
	} else if p.CapCareful || len(provider.Fallbacks(p)) > 0 {
		if ps, models := carefulOf(p, model, nil); anyCareful(ps) {
			readCareful(r.Context(), ps, models)
		}
	}
	// the primary, then its fallbacks while it can't take the request and
	// nothing has been sent yet
	var cands []candidate
	var pl planned
	var group *GroupRef
	// a conversation's affinity is to one model: another's cache is its
	// own, and an agent's side requests (a title, a summary) to a smaller
	// model leave the conversation where it is
	scope, mode, rotate := p.ID+"/"+model, p.Affinity, routingOf(p.Routing) == provider.Rotate
	spread := spreadsSessions(mode, p.Routing)
	leadScope := scope // where the lead of a subagent is kept
	if isGroup {
		// a routing group: every member's keys or accounts weighed together
		cands, pl = s.planGroup(g, ms, from)
		group = groupRef(g, ms)
		group.Paused = paused
		scope, mode, rotate = provider.GroupPrefix+g.ID, g.Affinity, routingOf(g.Routing) == provider.Rotate
		spread = spreadsSessions(mode, g.Routing)
		leadScope = scope
		if words != "" {
			// a subagent a rule sends elsewhere mustn't take its agent's
			// conversation with it: each keeps where it is on its own
			scope += "|" + words
		}
	} else {
		// a routing group among the fallbacks is routed as a request to it
		// would be, its pause rules too (pausedOut's)
		pausedIn := func(fg provider.Group, fms []provider.Member) []provider.Member {
			folder := ""
			if provider.PausesByFolder(fg, fms) {
				folder = factsOf(from, body).dir
			}
			kept, _ := provider.PausedOut(fg, fms, ruleAgent, folder, ruleClock())
			return kept
		}
		cands, pl = s.planPaused(p, model, from, pausedIn)
		if onlyEveryOnes(cands) && len(pl.capped) > 0 && !p.CapStop && !codex.NamedProvider(r, call.Model) || handedOnOf(r) != nil {
			// every account held at the usage cap the user set, or Codex's
			// own sign-in handed on (codexFallBack), and no fallback of its
			// own left (those every provider goes on to come after these):
			// the groups the user built with this model in them go on from
			// it, as a request to the group would (the Codex app asks
			// Codex's own model, never the group). Not for a request that
			// named the provider itself ("claude/…", another magpie's
			// call): that one is answered the cap's 429 unless the
			// provider has fallbacks of its own (Anotiaww on X)
			// Codex's auto-review on codex-auto-review, which no group has,
			// goes on where its conversation's turns go (codexReviewAfter)
			if q, ok := groupsAfter(p, model, s.codexReviewAfter(r, p, model, body)...); ok {
				cands, pl = s.planPaused(q, model, from, pausedIn)
			}
		}
		if handedOnOf(r) != nil {
			// Codex's own sign-in, asked as often as it is asked: only
			// the fallbacks are left (codexFallBack)
			cands, pl = fallbacksOnly(cands, pl, p.ID, model)
			if lead := s.codexReviewLead(r, p, model, body); lead != "" && !strings.Contains(lead, "/") {
				// and an auto-review's, on the conversation's model through
				// that same sign-in, in a group it goes on to
				cands, pl = fallbacksOnly(cands, pl, p.ID, lead)
			}
		}
		if provider.IsFastPick(agent, p.ID+"/"+model) {
			// the agent's pick of it is sent in its vendor's fast mode
			// (#954), as a group's member may be; its fallbacks, other
			// models, go as they are
			fastPick(cands, pl, p.ID, model, provider.IsUltraPick(agent, p.ID+"/"+model))
		} else if tier := provider.ModelTier(p.ID, model); tier != "" {
			// the speed the user gave the model in its Model settings, for
			// every agent that has no pick of its own for it
			fastPick(cands, pl, p.ID, model, tier == "ultrafast")
		}
	}
	agentPick := provider.AgentEffort(agent)
	if sealedTask {
		cands, pl = s.sealedReaders(cands, pl, sealers)
	}
	// a compaction a provider set to compact natively sealed goes only to
	// the key or account that sealed it, or is refused saying so: never
	// to another, to be refused, dropped or summarised (#1099). Codex's
	// trigger goes only where it can be asked as Codex sent it.
	var checkpoint *checkpointWriter
	if from == provider.Responses {
		if cp, ok := checkpointOf(body); ok {
			checkpoint = &cp
			kept, keptPl, left := checkpointReaders(cands, pl, cp)
			if !left && compactionAside(call.Kind, asked) {
				// a call beside the conversation (an approval's review, a
				// memory, a subagent) on a model its writer doesn't serve:
				// asked without the seal, which no other can read (echo_ts:
				// a Copilot compaction sent to codex-auto-review, refused
				// as invalid_encrypted_content every review). The
				// conversation's own turns are still held to the writer
				if b, ok := withoutCompaction(body); ok {
					body, checkpoint, left = b, nil, true
					kept, keptPl = cands, pl
					if p, ok := withoutCompaction(plain); ok {
						plain = p
					}
				}
			}
			cands, pl = kept, keptPl
			if !left {
				call.Status, call.Error = 400, "native compaction sealed elsewhere"
				writeError(w, from, 400, checkpointError(call.Model, cp))
				turnedAway()
				return
			}
		}
		if compactionTriggerIn(body) {
			var left bool
			if cands, pl, left = s.compactionCarriers(cands, pl); !left {
				call.Status, call.Error = 400, "native compaction not carried"
				writeError(w, from, 400, carrierError(call.Model))
				turnedAway()
				return
			}
		}
		// /responses/compact goes only where it is the provider's own
		// route, or to a ChatGPT or Copilot account as Codex's trigger
		// (responses_compact.go, #7281, #7285)
		if wire.UnaryCompact(r) {
			var left bool
			if cands, pl, left = s.unaryCompactCarriers(cands, pl); !left {
				call.Status, call.Error = 400, "unary compaction not served"
				writeError(w, from, 400, wire.UnaryCompactError(call.Model))
				turnedAway()
				return
			}
		}
	}
	var accountHeld bool // every candidate was an account or key the calling key may not use
	if keyHeld || accHeld {
		who := keyWho
		var members map[string]bool
		if chose {
			// magpie's own call for the key — a web search, a picture
			// described, a Codex title: of the models the user picked, so
			// the models don't hold it, but the spend lands on an account,
			// and the accounts hold it too
			who.Models = nil
		} else if isGroup {
			members = groupKeeps(keyWho, g, ms)
		}
		spent, anySpent := spentAmong(keyWho, cands)
		cands, pl, accountHeld = allowedCandidates(who, cands, pl, members)
		if len(cands) == 0 && anySpent {
			// every model left is one a spent limit of the key's counts
			// (zola_xynb): said as the limit, not as a model gone
			st, msg := spentRefusal(w, spent)
			call.Status, call.Error, call.Usage.ErrType = st, msg, "gateway_key_limit"
			writeError(w, from, st, msg)
			turnedAway()
			return
		}
	}
	// a conversation that stays strictly where it is goes on on its
	// account past the usage cap set on it, and is refused there, not
	// moved, while the account is held as it won't spend its credits
	// (#1797)
	cands, pl, strictHeld := strictKeep(scope, mode, r.Header, body, plain, cands, pl)
	// a Codex reset spent before any try, on an account held as it won't
	// spend its credits
	var resetFirst *AutoReset
	if len(cands) == 0 && len(pl.held) > 0 && strings.TrimSpace(r.Header.Get(AccountHeader)) == "" &&
		(strictHeld != nil || !slices.ContainsFunc(pl.left, func(w Weighed) bool { return !w.Barred && !w.Held && w.Capped == 0 && !w.StandIn })) {
		// every account there is is held, and one held only as it won't
		// spend its credits is out of its allowance at the vendor's own
		// 100%: one that spends its resets by itself, its week used up,
		// spends one and is tried, as one the vendor refused would be
		if pick, out, ok := s.autoReset(r.Context(), nil, pl.held[0], pl.held); ok {
			cands = []candidate{pick}
			pl.order, pl.left = unhold(pl.order, pl.left, pick)
			resetFirst = &AutoReset{Who: pick.p.Account.User, Text: out.Text(), Agent: pick.p.Account.Agent}
		}
	}
	if len(cands) == 0 && (strictHeld != nil || slices.ContainsFunc(pl.left, func(w Weighed) bool { return w.Capped > 0 }) &&
		!slices.ContainsFunc(pl.left, func(w Weighed) bool { return !w.Barred && !w.Held && w.Capped == 0 && !w.StandIn })) {
		// every account there is is held at its usage cap: used up, as far
		// as routing goes, until a window renews — or the one a strict
		// conversation stays on is
		held := pl.left
		if strictHeld != nil {
			held = strictHeld
		}
		var msg, record string
		var back time.Time
		if sealer := checkpointHeld(checkpoint, held, pl); sealer != nil {
			// only the account that sealed the conversation's native
			// compaction was a candidate, and it is held: the others
			// weren't tried for that, not for being held too (#2517)
			msg, back = checkpointCappedError(call.Model, *checkpoint, sealer, time.Now())
			record = checkpointCappedRecord(sealer)
		} else {
			msg, back = cappedError(call.Model, held, time.Now())
			if strictHeld != nil {
				msg += ". The conversation stays strictly on that account (Stays: Strict), so magpie doesn't move it to another"
			}
			record = cappedRecord(held)
			call.CapHeld = capHeldOne(held)
		}
		if d := time.Until(back); d > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(d.Seconds())+1))
		}
		call.Status, call.Error = 429, record
		if from == provider.Anthropic {
			msg = quotaResetHint(msg, cappedQuotaResetBack(held, time.Now()))
		}
		writeError(w, from, 429, msg)
		turnedAway()
		return
	}
	if len(cands) == 0 && accountHeld {
		// every account or key the model had is one the calling key may
		// not use (#905), the plan's left saying so: told before the barred
		// and ready ones it may also have
		call.Status, call.Error = 403, "every account outside the key's accounts"
		if keyWho.AgentOnly() {
			call.Error = "every account outside the agent's accounts"
		} else if keyWho.Group != "" {
			call.Error = "every account outside the group's accounts"
		}
		// those the key or its group may use may leave the model out of
		// their own list, the vendor's for their plan or the user's in
		// magpie: that list is what to change, or the accounts
		writeError(w, from, 403, keyListsError(keyWho, call.Model, pl))
		turnedAway()
		return
	}
	if len(cands) == 0 && slices.ContainsFunc(pl.left, func(w Weighed) bool { return w.HeldBy != "" }) &&
		!slices.ContainsFunc(pl.left, func(w Weighed) bool { return !w.Barred && !w.Held && w.Capped == 0 && !w.StandIn }) {
		// every one left was held by a group in the group, or a group a
		// fallback reached, held to other accounts
		call.Status, call.Error = 403, "every account outside the group's accounts"
		writeError(w, from, 403, groupsHeldError(call.Model, pl.left))
		turnedAway()
		return
	}
	if len(cands) == 0 && slices.ContainsFunc(pl.left, func(w Weighed) bool { return w.Barred }) && !slices.ContainsFunc(pl.left, func(w Weighed) bool { return !w.Barred && !w.StandIn }) {
		// every account or key there is was set not to serve the model
		call.Status, call.Error = 403, "every account barred"
		writeError(w, from, 403, barredError(call.Model, pl.left))
		turnedAway()
		return
	}
	if len(cands) == 0 {
		call.Status, call.Error = 404, "no member ready"
		writeError(w, from, 404, fmt.Sprintf("none of %s's models is ready", call.Model))
		turnedAway()
		return
	}
	// the conversation stays with who answered it last, while its
	// affinity says: what the vendor cached of it is read again. Who
	// answered is remembered with only one to route to as well, so that a
	// key or account added while the conversation runs doesn't take it over
	// (#63): its reasoning, sealed by the account that wrote it, is refused
	// by another.
	before, beforeAff := len(cands), slices.Clone(cands)
	inOrder := routingOf(p.Routing) == provider.Ordered
	if isGroup {
		inOrder = routingOf(g.Routing) == provider.Ordered
	}
	// Affinity and the trace can both need a hash of the same opening.
	convID := sync.OnceValue(func() string { return conversationID(r.Header, body) })
	affinityKey := stickKeyOf(scope, r.Header, affinityIDOf(r.Header, convID))
	cands, pl, aff, stuck := affineAt(affinityKey, scope, mode, rotate, spread, inOrder, hit != nil && hit.Ended > 0, r.Header, from, plain, cands, pl)
	if isGroup && g.NoReroute && mode == provider.AffinityStrict && aff.Why == "gone" {
		// the key or account a strict conversation is on is gone from
		// the group, and the user set it to be refused then, not routed
		// anew: on another account it reads the old one's history in a
		// cache of its own (Anifalak on Discord). A 400, which agents
		// don't retry; a new conversation is routed as usual
		call.Status, call.Error = 400, "strict conversation's account gone"
		// on the Routing page with the group and why, not as one
		// turned away before routing (turnedAwayRoute)
		rt := s.trace.beginFor(r, Route{Time: start, Agent: call.Agent, Session: sessionOf(r.Header), Kind: call.Kind, For: call.For, Model: call.Model, Provider: p.ID, Group: group, Affinity: aff})
		s.trace.update(rt, func(t *Route) {
			t.Done, t.Status, t.Error, t.Millis = true, call.Status, call.Error, time.Since(start).Milliseconds()
		})
		call.Route = rt.ID
		writeError(w, from, 400, goneError(g.Name, aff))
		turnedAway()
		return
	}
	if from == provider.Responses {
		// what this request carries sealed that wasn't known came in
		// the reply of the conversation's last answerer (sealedWho)
		attributeSeals(stuck, beforeAff, body)
	}
	// a strict conversation left with its own account of several: its
	// failure rests the account as it would with the others still there,
	// for new conversations to go elsewhere meanwhile (#1797)
	strictAlone := aff.Why == "strict" && len(cands) < before
	// and the others Strict left out, asked only when the vendor's safety
	// filter refuses what the conversation's own one was sent: a refusal
	// is about the request's content, not the account Strict keeps, and
	// that one refuses the same words every time it is asked (Winnie7572
	// on X: a member's 451 ended every try at it, five members ready)
	var strictLeft []candidate
	if strictAlone {
		strictLeft = notAmong(beforeAff, cands)
	}
	defer opened(stuck)
	leadAccount := ""
	if sealedTask && !aff.Kept {
		parent := metadata.Parent
		if parent == "" {
			parent = r.Header.Get("x-codex-parent-thread-id")
		}
		cands, pl, leadAccount = leadFirst(leadScope, parent, cands, pl)
	}
	if hit != nil && hit.Use != "" {
		// the rule's member first, over whoever answered last, as a turn
		// begins; within it, whoever answered last stays while it is of
		// the rule's member, the member's others behind it (#1946)
		cands, pl = ruleOver(hit, ms, cands, pl, aff, nil)
	}
	// the groups in the group as the rule's has them: a model it shares
	// with a group ahead of it is its, for its rules (#2361)
	ruled := ms
	if led := ruleLed(hit, ms, cands); strings.HasPrefix(led, provider.GroupPrefix) {
		ruled = homed(ms, []string{led})
	}
	// the rules of the groups in the group, down the one that goes first
	var nested []NestedRule
	var nestedAt []string
	if ruleReq != nil && !modelRuled(hit, ms, cands) {
		picked := ""
		if hit != nil {
			picked = hit.Pick
		}
		nested, nestedAt, cands, pl = s.nestedRules(ruleAt, ruleReq, ruleAgent, ask, ruled, cands, pl, aff, picked)
	}
	// the effort a group's decision model picked for the turn: the
	// outermost group's that did
	effort, wanted := "", ""
	if hit != nil {
		effort, wanted = hit.Pick, hit.Wanted
	}
	for _, n := range nested {
		if effort == "" && n.Rule != nil {
			effort, wanted = n.Rule.Pick, n.Rule.Wanted
		}
	}
	// A vision rule may choose a vision model even when the group has
	// text-only fallbacks. A failure must not send a current user image to
	// one of them. Historical images and tool results are omitted per
	// candidate below, so a text-only fallback can still answer those.
	// With a model to describe them, a text-only member is given the images
	// described instead.
	// Described only when such a member is tried: a rule that sends the
	// images to a model that sees asks for no description.
	var seenGroup func() ([]byte, error)
	// groupUnknown is whether the member the images are first described
	// for is counted text-only for knowing nothing of it (CallFor.Unknown)
	groupUnknown := false
	if isGroup && provider.HeldSettings().Vision != "off" && picture.HasImage(from, body) {
		if see, ok := seeing(); ok {
			seenGroup = sync.OnceValues(func() ([]byte, error) {
				return s.seenBody(withDescribeFor(r.Context(), call.Agent, call.Model, sessionOf(r.Header), groupUnknown), from, body, see)
			})
		}
	}
	if isGroup && seenGroup == nil {
		// without a model to describe it, a new image goes only to the
		// members that see it (#756) — to members magpie knows nothing
		// of when none is known to see, as a model of its own would be
		// sent it. With one, the members keep their order, a text-only
		// one given it described.
		if _, currentImage := picture.TextOnlyBody(from, body); currentImage {
			var sees, unknown []candidate
			var seesAt, unknownAt []Weighed
			for i, c := range cands {
				in := membersImageInput([]provider.Member{{Provider: c.p, Model: c.model}})
				switch {
				case !s.blindTo(c.p.ID, c.model, in):
					sees, seesAt = append(sees, c), append(seesAt, pl.order[i])
				case in == nil && !s.sightRefused(c.p.ID, c.model):
					// one that has turned an image away is known not
					// to see, whatever its list says (aaron0x10 on X)
					unknown, unknownAt = append(unknown, c), append(unknownAt, pl.order[i])
				}
			}
			cands, pl.order = sees, seesAt
			if len(sees) == 0 {
				cands, pl.order = unknown, unknownAt
			}
			if len(cands) == 0 {
				call.Status, call.Error = 400, "model does not support image input"
				writeError(w, from, 400, fmt.Sprintf("model %q does not support image input%s%s", call.Model, textOnlyNote(p, model, g.Name), noSeerNote()))
				turnedAway()
				return
			}
		}
	}
	if isGroup && hasCurrentVideo(from, body) {
		// a video goes only to the members that take one, else to those
		// magpie knows nothing of, else is turned away: a member that takes
		// none would answer the words alone (#6135)
		var takes, unknown []candidate
		var takesAt, unknownAt []Weighed
		for i, c := range cands {
			switch v := videoInput(c.p.ID, c.model); {
			case v == nil:
				unknown, unknownAt = append(unknown, c), append(unknownAt, pl.order[i])
			case *v:
				takes, takesAt = append(takes, c), append(takesAt, pl.order[i])
			}
		}
		cands, pl.order = takes, takesAt
		if len(takes) == 0 {
			cands, pl.order = unknown, unknownAt
		}
		if len(cands) == 0 {
			call.Status, call.Error = 400, "model does not support video input"
			writeError(w, from, 400, videoRefused(call.Model, g.Name))
			turnedAway()
			return
		}
	}
	pin := strings.TrimSpace(r.Header.Get(AccountHeader))
	if pin != "" {
		var status int
		var msg string
		// an account turned off is reached by this machine, or a key
		// held to nothing (pinOff)
		if cands, pl, status, msg = pinTo(pin, cands, pl, from, !keyHeld && !accHeld, pinScopeOf(r)); status != 0 {
			call.Status, call.Error = status, "account pinned: "+pinnedName(pin)
			writeError(w, from, status, msg)
			finishCapture()
			s.record(call)
			return
		}
	}
	// a member whose model is known to take less than the request isn't
	// asked: it would only refuse it. Those left out are the last resort,
	// once every one with room is out of its allowance (small, below)
	cands, pl, small, smallW := roomy(cands, pl, from, body)
	// a member whose model refused this very conversation as too long at
	// no more than this size is asked last: what it refused once the
	// grown conversation is refused again, and the member that answered
	// is asked first (#3453)
	cands, pl = behindOverflow(stuck, cands, pl, len(body))
	// requests that came together go to as many keys or accounts as are
	// alike for them, each counted where it goes until it ends (#5242);
	// one kept, pinned, sealed to its account, or a new conversation
	// leastHeld spread is counted where it is
	poolRouting, poolGroup := p.Routing, (*provider.Group)(nil)
	if isGroup {
		poolRouting, poolGroup = g.Routing, &g
	}
	leastHeldIt := aff.Why == "first" && (rotate || spread)
	reorder := !aff.Kept && aff.Why != "strict" && pin == "" && leadAccount == "" && checkpoint == nil && !leastHeldIt
	cands, pl, unburst := burstSpread(poolRouting, poolGroup, hit != nil && hit.Use != "", reorder, cands, pl)
	defer unburst()
	// of those resting, only the one back soonest is asked (#1799); the
	// whole list still finds a Codex account to spend a reset on
	all := cands
	var restLeft []candidate
	cands, restLeft = probeLeft(cands)
	strictLeft, _ = probeLeft(strictLeft)
	// those it left out resting only for a while magpie guessed are asked
	// next, once every one asked has failed for itself (briefLeftOf)
	briefLeft := briefLeftOf(restLeft)
	var cacheReport *Request
	if claude.WantsClientCache(r, from) && slices.ContainsFunc(cands, func(c candidate) bool { return c.p.Account != nil && c.p.Account.Agent == "claude" }) {
		var err error
		cacheReport, err = parseAnthropicRequest(body, true)
		if err != nil {
			call.Status, call.Error = 400, err.Error()
			writeError(w, from, 400, err.Error())
			turnedAway()
			return
		}
		// Tool drops are known before a queue or slow run selection can
		// send streaming headers. Message drops wait for that selection.
		cacheReport.clientCache.Fresh = true
	}
	shown := aff
	if len(cands) == 1 && aff.Why != "strict" {
		shown = nil // nobody else to stay away from; strict left one alone (#1797)
	}
	link := s.titlePrompts.observe(r, body, metadata, call.Kind, start)
	turn, tools := agentTurnOf(r, call.Kind)
	if turn {
		capture.tools = tools
	}
	tierAsked := bodyTier(from, body) // the service tier the client asked for (#1784)
	tr := s.trace.beginFor(r, Route{turn: turn, dirOf: dirOf(from, plain), tools: tools, imageTurn: drawingTurnID(metadata.Turn), imageCaller: codex.TurnKey(r, call.Agent), TitleLink: link, Pinned: pinnedName(pin), Time: start, Agent: call.Agent, Session: sessionOf(r.Header), Conv: convOfBy(r.Header, call.Agent, plain, convID), LastConvs: dshLastConvs(call.Agent, body), ParentSession: titleParentSession(r.Header, metadata, call.Kind), Kind: call.Kind, For: call.For, Model: call.Model, Effort: requestEffort(from, body), Tier: tierAsked, Provider: p.ID, Group: group, Rule: hit, Nested: nested, SealedTask: sealedTask, LeadAccount: leadAccount, Compaction: compactionWho(checkpoint), Subagent: subagent, Moved: moved, SubagentEffort: subagentEffort, Sub: subOf(r.Header), SubagentID: subagentID, Affinity: shown, Order: pl.order, Left: append(slices.Clip(pl.left), smallW...)})
	if watched != nil {
		watched.routeID = tr.ID
	}
	// what masking swapped, recorded for Settings → Privacy, unless the
	// request went as written. The record names the provider and model
	// the last try went to, not the group's first member, which a
	// failover may never have reached
	noteChecked(r, sentWhole, maskedHits)
	if !sentWhole {
		m, done := noteMaskedUntil(r, "chat", maskedHits, sentOf(maskedHits, body), tr.ID, p.ID, call.Model)
		if m != nil {
			s.trace.update(tr, func(t *Route) { t.Masked = m })
		}
		defer func() { done(call.Provider, model) }()
	}
	// the card's text is the masked body, even where the request went
	// unmasked: masked by PromptText when it went whole (#3973)
	promptRead := s.inspectPrompt(tr, from, body, body, sentWhole)
	var lastTried provider.Provider // the last try's, for its model's context window and the usage's endpoint
	var skipped []string
	sent := ""       // the reasoning the last try's model was asked for
	wentAt := ""     // and the level that went, once translated (wireEffort, #1636)
	wentTier := ""   // the service tier the last try went out at (noteWireTier, #1784)
	wentAs := ""     // the model id the last try went out under, when another than its model (wire.SentName)
	where := ""      // the last try's provider.Where, for the usage
	again := 0       // times the last one left has been tried again
	planAgain := 0   // times a group's member was asked again in place for the Qwen Token Plan's concurrency 429 (qwenPlanBusy)
	resealed := 0    // what of the conversation another account sealed was taken out: what it sealed (1), then all reasoning (2), then its compaction (3)
	repicked := 0    // times Copilot's Auto was asked again for a model the account is served
	floored := false // the reply's length raised to what the provider takes
	plainFor := ""   // the account and model asked again without effort updates (#617)
	// the account and model asked again for a reply that fits the window
	// the prompt leaves, and how long that is (roomCap)
	roomFor, roomCap := "", 0
	// the account and model asked again for the room its model has after
	// its API's default cut a reply void (noteVoid), once a request
	voidFor := ""
	// the key or subscription account the last try went to (#557)
	providerKeyID, providerKeyName, providerAccount := "", "", ""
	var other *Try                          // the first failure that wasn't an allowance run out
	var resort *Try                         // the failure that had the members roomy left out asked after all
	var forbade []forbidden                 // the plain 403s and 5xx rested so far (forbiddenAlike)
	sameRefusal := false                    // the last try's 5xx was a mate's word for word: the request's
	autoReset := resetFirst != nil          // a Codex or Claude reset looked at, once a request
	creditsAsked := map[string]bool{}       // Codex accounts asked again onto their credits, once each (creditsAgain)
	emptied := map[string]map[string]bool{} // a provider's model's accounts whose reply said nothing, this request (emptyAccounts)
	regionAsked := map[string]int{}         // a provider's model refused for where the request came from, times this request (#5182)
	unreachedAsked := map[string]int{}      // a way to a subscription's host that gave no reply, times this request (unreached.go)
	lastCutDone, freshNext := false, false  // the last one left let go at FirstToken, once a request, and asked again on a new connection
	// the subscription/model pairs an account refused as a model it doesn't
	// serve, for the accounts whose own list lacks it to be asked next
	// (unlistedNext); none for a request pinned to an account, a
	// conversation sealed to one or kept strictly on one
	unservedBy := map[string]bool{}
	unlisted, unlistedW := pl.unlisted, pl.unlistedW
	if pin != "" || checkpoint != nil || aff.Why == "strict" {
		unlisted, unlistedW = nil, nil
	}
	// what the tries' held streams sent the agent ahead of a reply (#751)
	kept := &keptAlive{proto: from, model: askedFor, told: start, whole: codex.WantsWhole(r.Context()), clientEnd: clientEnd(r.Header, start)}
	if k := handedOnOf(r); k != nil && !kept.whole {
		// Codex's own sign-in waited for first, with Codex kept alive
		kept = k
	}
	var sentMs int64 // ms from the request to its answering try going to the vendor
	// of it, magpie's own, the tries that failed first and the wait for a
	// slot (usage.Record.Own, Retried, Queued: #1532)
	var ownMs, retriedMs, queuedMs int64
	var firstBegan time.Time // when the first try began
	streams := streamOf(body)
	kept.streams = streams
	kept.codex = fromCodex(r.Header) || codexForHost(r.Header)
	if from == provider.Gemini {
		streams = strings.Contains(r.URL.Path, "streamGenerateContent")
	}
	gaveWay := map[string]bool{} // keys and accounts that gave way, full, to one free (laneMate, waitMate)
	// the slot a request waiting in a full lane took of the key or account
	// it went to instead (waitMate), for that one's try; given back if it
	// isn't the one tried next, or when serve ends with it unused
	var handed struct {
		who     string
		release func()
		waited  time.Duration // how long it waited where it was, the first try's
	}
	defer func() {
		if handed.release != nil {
			handed.release()
		}
	}()
	// a group's members that failed in a way that passes are asked again,
	// once each has been, for up to its Patience (#1418): a member of a
	// group in the group uses the innermost that sets Patience (#2410)
	var patience, patienceFallback time.Duration
	if isGroup {
		patienceFallback = g.Waits()
	} else {
		// one provider asked for, not a group: its accounts busy are kept
		// for its own Patience, as long by default as a group that sets
		// none (zoecats on Discord: a relay's short 429 went straight to
		// the agent once the few same-one retries were spent)
		patienceFallback = waitsOf(p.Patience, singlePatience)
	}
	patience = maxWaits(cands, patienceFallback)
	if patienceSpared(r) {
		patience = 0 // a classifier with another after it (askChat)
	}
	var busyNow []busyTry  // the members of this round that failed so
	rounds := 0            // the rounds they were asked again in
	var waitFrom time.Time // when every member had first failed so
	refusals := 0          // the tries the safety filter refused so
	// a reply passed through whose reasoning looped before it said a word,
	// asked again (loopReasks); reasked, the times a translated one was
	// asked again in place, tries the route doesn't list (#2436)
	reloops, reasked := 0, 0
	// the try whose plugin ended the turn on its upstream's stream dying
	// mid-call (plugins#38), asked again where it stood (cutReasks, #2873)
	cuts := 0
	// the conversation's own key or account, kept for what its vendor
	// cached, asked once more after a moment for a failure that passes
	// before it moves (keptAgain, jiabubu)
	keptAsked := false
	// how many times this request asked each model on its account its
	// vendor said is overloaded (overloadAsks), by restID
	overAsked := map[string]int{}
	// ended is when the last try's reply ended: the request's ms end there,
	// not after what magpie writes down of it once it has (#1939: sticks
	// and the provider's last answer, saved to disk, took seconds on a busy
	// disk, and the reply's speed counted them as its own)
	var ended time.Time
	// the compaction a provider set to compact natively seals, read on the
	// way to Codex, and who sealed it remembered once it has answered
	// (#1099)
	var sealedBy *candidate
	wantWhole := codex.WantsWhole(r.Context())
	if from == provider.Responses && (compactionTriggerIn(body) || wire.UnaryCompact(r)) {
		watch := &compactionWatch{w: w}
		w = watch
		defer func() {
			if sealedBy != nil {
				if enc := watch.sealed(); enc != "" {
					wroteCheckpoint(enc, *sealedBy)
				}
			}
		}()
	}
	// the plan as it stands for the tries: whether the one that answers
	// stood in for a member listed ahead of its own (standsInFor)
	plannedCs, plannedOrder := slices.Clone(cands), pl.order
	// the row of the try before, when it failed and handed the request
	// on, written once the next try begins
	var failedRow func()
	walkBegan := time.Now() // the serial walk's start, for groupBudget (#5113)
	// the turn near its cap the try before took, given back as the next
	// begins or the request ends (cap_near.go)
	var nearDone func()
	defer func() {
		if nearDone != nil {
			nearDone()
		}
	}()
	nearBehind := map[string]bool{} // accounts near their cap moved behind the rest once
	var nearInKey time.Duration     // the key's slot waited for before an account's turn near its cap
	takeKeyBeforeCap := func() error {
		if r.Context().Value(keyHoldKey{}) == nil {
			return nil
		}
		hw := newHoldWriter(w, false)
		hw.ctx, hw.alive, hw.streams = r.Context(), kept, streams
		stop := hw.keepQueued()
		defer stop()
		waited, err := keySlot(r.Context())
		nearInKey += waited
		return err
	}
	keyRefused := func(err error) bool {
		var full *keyQueueFull
		if !errors.As(err, &full) || r.Context().Err() != nil {
			return false
		}
		call.Status, call.Error, call.Usage.ErrType = http.StatusTooManyRequests, full.Error(), "gateway_key_concurrency"
		writeKeySlotFull(w, r, kept, from, full)
		call.Millis = time.Since(start).Milliseconds()
		logged()
		return true
	}
	// onWay takes back a turn counted out on its account from its
	// near-cap check (lanes.plan) once its lane counts it, or it leaves
	var onWay func()
	defer func() {
		if onWay != nil {
			onWay()
		}
	}()
	// the conversation counted on the try's key or account, for its
	// provider's MaxSessions (session_cap.go): let go as the next try
	// begins, as one never answered there, and kept on the one that
	// answers as the request ends. Told only when a limit asks: it may
	// hash the conversation's opening
	var convo, convoAt string
	var convoLeave func(kept bool)
	defer func() {
		if convoLeave != nil {
			answered := call.Status > 0 && call.Status < 400
			convoLeave(answered)
			if answered {
				s.acctSessions.movedFrom(convo, convoAt)
			}
		}
	}()
	// the group's reviewer (provider.Group.Review, review.go): another
	// member's answer is held for it to read while one of its candidates
	// is left, and a turn whose answer it sent back goes to it first
	reviewer, reviewKey, reviewTurnN, reviewOpen := "", "", 0, ""
	reviewAnswer, reviewStalled := false, false
	var reviewReq *Request
	if isGroup && g.Review != "" && !wantWhole && reviews(from) && !ownReview(r) {
		reviewReq = ruleReq
		if reviewReq == nil {
			reviewReq, _ = parse(from, body)
		}
		if reviewReq != nil {
			key := ruleKey(g, r.Header, reviewReq)
			turn, _, at := turnBegun(reviewReq)
			open := turnOpening(reviewReq, at)
			t := reviewedOf(key, turn, open, time.Now())
			if t.redo {
				cands = reviewerFirst(cands, 0, g.Review)
			} else {
				// only a turn of work is reviewed, and a turn once: an
				// answer to a question streams as it comes. A turn of
				// many steps is checked once for a stall, its next
				// reply held whole whatever it is
				reviewAnswer = turnResults(reviewReq, at) >= reviewLeast && !t.answer
				reviewStalled = turnRounds(reviewReq, at) >= reviewStall && !t.stall
			}
			if reviewAnswer || reviewStalled {
				reviewer, reviewKey, reviewTurnN, reviewOpen = g.Review, key, turn, open
			}
		}
	}
	// the ask of a model resting after slow starts this request holds
	// (takeSlowAsk), given back as another candidate is asked or the
	// request ends
	var slowAsk string
	defer func() {
		if slowAsk != "" {
			letSlowAsk(slowAsk)
		}
	}()
	// what a try of a provider with a budget holds of it (budgetTake),
	// let go once the try's call is in the usage log: as the next
	// candidate is asked, its row written, or as the request ends, after
	// its record
	var budgetLet func()
	defer func() {
		if budgetLet != nil {
			budgetLet()
		}
	}()
	for i := 0; i < len(cands); i++ {
		if failedRow != nil {
			failedRow()
			failedRow = nil
		}
		if budgetLet != nil {
			budgetLet()
			budgetLet = nil
		}
		if nearDone != nil {
			nearDone()
			nearDone = nil
		}
		if convoLeave != nil {
			convoLeave(false)
			convoLeave = nil
		}
		c := cands[i]
		if q, ok := provider.Readdressed(c.p); ok {
			// a Remote magpie saved at another address since the
			// request read it is asked there, a retry of it too
			// (le13ure on X), its overload at the old address
			// forgotten
			c.p = q
			forgetOverload(c)
		}
		if i < len(cands)-1 && lanUnreachable(c.p) {
			// a Remote magpie on a network this computer isn't on now
			// (AlanWang1027713 on X): the next is asked at once, and
			// nothing is held against this one (lan_reach.go)
			skipped = append(skipped, c.label()+": "+unreachableSaid)
			continue
		}
		if slowAsk != "" && slowAsk != c.restID() {
			letSlowAsk(slowAsk)
			slowAsk = ""
		}
		if slowAsk == "" {
			// a model slow to start again and again, shared by groups, is
			// asked whether it is back by one request at a time; the
			// others go on to their next candidate (takeSlowAsk)
			if held, ok := takeSlowAsk(c); ok {
				slowAsk = held
			} else if i < len(cands)-1 {
				skipped = append(skipped, c.label()+": "+slowAskedSaid)
				continue
			}
		}
		if handed.release != nil && handed.who != c.who() {
			handed.release()
			handed.release = nil
		}
		if handed.release != nil {
			// it holds a slot of this one already: no giving way
		} else if staysWithin(aff, c) {
			// a kept turn's tool result waits for its own lane, below,
			// not given way: another account would replay the
			// conversation (#9058)
		} else if j := s.laneMate(cands, i, isGroup, gaveWay); j > i {
			// its key or account is full, and another of its provider's,
			// or of its group, has a slot free: that one is asked first,
			// this one keeps its place after it (#892)
			gaveWay[c.who()] = true
			cs := slices.Clone(cands)
			cands = slices.Insert(slices.Delete(cs, i, i+1), j, c)
			i--
			continue
		}
		timedCandidates := cands[i:]
		if i < len(cands)-1 {
			_, _, spent := quotaHeld(cands[i:])
			_, _, over := overloadHeld(cands[i:])
			if _, _, timed := timedHeld(cands[i:]); spent || timed || over {
				// every key left is out of its allowance, resting until it
				// is back, or every one left is limited till a time its
				// vendor named, or overloaded: none is asked, and the agent
				// is told so at once (#1772; hsjzg58958 on X; 希莉綾 on
				// Discord)
				cands = cands[:i+1]
			} else if _, back, held := timedHeld([]candidate{c}); held {
				// The rest covers this model, or its whole key or account.
				skipped = append(skipped, c.label()+": resting until "+failwords.HeldClock(back, time.Now()))
				continue
			}
		}
		if len(restLeft) > 0 {
			// asked while it rests, as the one back soonest is, it isn't
			// handed another request for a while (handOnEvery)
			noteAskedResting(c)
		}
		if i < len(cands)-1 && overloadResting(c) {
			// its vendor said it is overloaded, and its rest isn't over
			// (restOverload): it isn't asked through it, as the one back
			// soonest (probeLeft) or a round's member asked after those
			// back (replan), while another is left to ask (希莉綾 on
			// Discord: a ChatGPT account answering 529 was asked again on
			// every request for days, until it was banned). The last one
			// left is answered from its rest (overloadHeld)
			skipped = append(skipped, c.label()+": overloaded, resting")
			continue
		}
		if by := accountSkipped(r.Context(), c.p, c.model); by != "" {
			// a middleware's onAccount passed the account over for this
			// request: the next is asked, as past one that can't be used,
			// before anything of this try is done (no reset spent, no rest,
			// nothing held against it)
			skipped = append(skipped, c.label()+": passed over by middleware "+by)
			if i < len(cands)-1 {
				continue
			}
			// every one left was passed over: never sent to one all the
			// same (no fail-open). The agent is told the failure of one
			// asked before, else what it is told with none ready
			msg := ""
			switch {
			case other != nil:
				call.Status, call.Error, call.Usage.ErrType = other.Status, other.Error, other.errType
				s.trace.update(tr, func(t *Route) { t.Fail = toldFail(other) })
			case call.Status < 400:
				call.Status, call.Error = 404, "every account passed over by a middleware"
				msg = fmt.Sprintf("none of %s's models is ready", call.Model)
			}
			failTo(w, kept, from, call.Status, cmp.Or(msg, call.Error))
			break
		}
		if n := c.p.SessionLimit(); n > 0 {
			if convo == "" {
				convo = capSession(who.agent, r.Header, body)
			}
			leave, full, _ := s.acctSessions.enter([]sessionCap{{c.who(), n}}, convo)
			if full != nil {
				// a conversation new to it, past the conversations its
				// provider lets each key or account serve at once: the
				// next is asked, as past one at capacity, with nothing
				// held against this one (gakiclin1 on X)
				msg := acctSessionsSaid(c.label(), n)
				skipped = append(skipped, c.label()+": "+msg)
				if i < len(cands)-1 {
					continue
				}
				// every one left is full: the agent is told the failure
				// of one asked before, else the limit. Not to be retried
				// at once, nor to rest a magpie that uses this one as its
				// remote for its conversations that go on here
				switch {
				case other != nil:
					call.Status, call.Error, call.Usage.ErrType = other.Status, other.Error, other.errType
					s.trace.update(tr, func(t *Route) { t.Fail = toldFail(other) })
				default:
					call.Status, call.Error, call.Usage.ErrType = http.StatusTooManyRequests, msg, "account_sessions"
					if !kept.sent {
						w.Header().Set("X-Should-Retry", "false")
					}
				}
				failTo(w, kept, from, call.Status, call.Error)
				break
			}
			convoLeave, convoAt = leave, c.who()
		}
		if onWay != nil {
			onWay()
			onWay = nil
		}
		var nearUsed, nearAhead float64
		var near bool
		if nearPlanned != nil {
			nearPlanned()
		}
		if _, _, watched := capWatched(c); watched {
			// a turn found not near its cap is out on the account from
			// its check, not from its lane, and the check and that count
			// are one step: turns of sessions sent together each checked
			// before any took its lane, saw none of the others, and went
			// past the cap together (#6958: 93% of a 90% cap). The key's
			// slot is taken first, as the near path below takes it, so a
			// turn counted out never waits for a key slot a turn near the
			// cap holds while it waits for the count to drop
			if err := takeKeyBeforeCap(); err != nil {
				if !keyRefused(err) {
					call.Status, call.Error = canceled(r.Context())
				}
				break
			}
			s.nearCap.check.Lock()
			nearUsed, nearAhead, near = s.nearCapOf(c, time.Now())
			if !near {
				onWay = s.lanes.plan(c.who())
			}
			s.nearCap.check.Unlock()
			if nearChecked != nil {
				nearChecked(near)
			}
		}
		// an account at its cap as its try begins was let in past it on
		// purpose when a reset was spent for it (letPast), and goes. Any
		// other was planned under its cap and came to it since, as the
		// turns of other sessions came back and were read: it is held
		// now, not sent as though let in, counted out nowhere (#6958: two
		// sessions' turns planned at 88.5% of a 90% cap, checked once a
		// reading said 90%, both went, to 93%)
		var atCap *capHold
		gate := near && aff.Why != "strict" && (len(cands) > 1 || userCapped(c))
		if gate {
			atCap = capHeld(c.p, c.p, c.model, time.Now())
		}
		if gate && (atCap == nil || !c.letPast) {
			// within nearCapPoints of its usage cap, the account takes one
			// turn at a time (dyzdyz010 on Discord): busy, the turn goes to
			// the next one first, this one kept behind them, else waits for
			// the turn before it and is held by what that one left. A
			// conversation kept strictly on it goes on past its cap, as
			// strictKeep keeps it.
			h := atCap
			if h == nil {
				// The slot of its gateway key's is taken first, as every try
				// takes it before its lane: a turn kept on this account after
				// a passing failure holds the key's slot, and one that took
				// the account's turn it gave back, then waited for the key's,
				// left each waiting for the other's till the agents hung up
				// (ox0pine on X: a key held to one provider stuck in routing)
				err := takeKeyBeforeCap()
				if err != nil {
					if !keyRefused(err) {
						call.Status, call.Error = canceled(r.Context())
					}
					break
				}
				done, ok := s.nearCap.tryTake(c.who())
				// a slot of its lane this request took already, handed it
				// as it left another's queue (waitMate), is its own turn,
				// not one out on the account
				own := 0
				if handed.release != nil && handed.who == c.who() {
					own = 1
				}
				out, _, _ := s.lanes.out(c.who())
				if (!ok || out > own) && i < len(cands)-1 && !nearBehind[c.who()] {
					if ok {
						done()
					}
					nearBehind[c.who()] = true
					cands = append(slices.Delete(slices.Clone(cands), i, i+1), c)
					i--
					continue
				}
				held := false
				if !ok {
					// the wait is a known one (noteWait), and the Routing page
					// says the turn is queued, not that routing goes on
					// (tmr11235 on X: "路由中" until the turn before it ended)
					stopQueue := s.showQueued(r.Context(), tr)
					done, err = s.nearCap.take(r.Context(), c.who())
					stopQueue()
					if err != nil {
						// the agent went away while it waited: nothing was sent
						call.Status, call.Error = canceled(r.Context())
						break
					}
					held = true
				}
				if out, _, _ := s.lanes.out(c.who()); out > own {
					// turns sent before it came near its cap are still out
					// on it, other sessions' among them: no reading has what
					// they spend, so they end first (yalifesign on X: capped
					// at 90%, five sessions at once, used to 100%)
					stopQueue := s.showQueued(r.Context(), tr)
					err = s.lanes.idle(r.Context(), c.who(), own)
					stopQueue()
					if err != nil {
						done()
						call.Status, call.Error = canceled(r.Context())
						break
					}
					held = true
				}
				_, ended, back := s.lanes.out(c.who())
				if nearCapAgain(r.Context(), c, nearUsed, nearAhead, held, ended, back > s.lanes.inReading(c.who())) {
					// every turn back before it was read is in it
					s.readTold(c.who(), back)
				}
				nearDone = done
				// let in, the turn is out on the account from here, as a turn
				// found far from its cap is from its check: a turn checked
				// before this one took its lane saw none out, was found far
				// at a reading 6 points under its cap, and the two went past
				// it together. One step with the far turns' check and count
				s.nearCap.check.Lock()
				h = s.nearCapHeld(c, time.Now())
				if h == nil {
					onWay = s.lanes.plan(c.who())
				}
				s.nearCap.check.Unlock()
			}
			if h != nil {
				if nearDone != nil {
					nearDone()
					nearDone = nil
				}
				c.capped = h
				ws := barredOf([]candidate{c}, c.p, false, from, nil)
				msg, back := cappedError(call.Model, ws, time.Now())
				skipped = append(skipped, c.label()+": "+msg)
				if i < len(cands)-1 {
					continue
				}
				// held at its cap by the turn before it: the agent is told
				// the failure of one asked before, else the cap
				if other != nil {
					call.Status, call.Error, call.Usage.ErrType = other.Status, other.Error, other.errType
					s.trace.update(tr, func(t *Route) { t.Fail = toldFail(other) })
					failTo(w, kept, from, call.Status, call.Error)
					break
				}
				if d := time.Until(back); d > 0 && !kept.sent {
					w.Header().Set("Retry-After", strconv.Itoa(int(d.Seconds())+1))
				}
				call.Status, call.Error, call.CapHeld = 429, cappedRecord(ws), capHeldOne(ws)
				if from == provider.Anthropic && !kept.sent && i == 0 && len(all) == 1 && len(pl.capped) == 0 && len(pl.held) == 0 {
					msg = quotaResetHint(msg, cappedQuotaResetBack(ws, time.Now()))
				}
				failTo(w, kept, from, 429, msg)
				break
			}
		}
		if c.p.Account == nil && len(c.p.BudgetsOn()) > 0 {
			// a provider's budget is checked again as its try begins, the
			// tries under way counted: tries planned together, or a long
			// wait since, could take it past (provider_budget.go). Held,
			// it goes as one at its budget at plan time does
			let, h := budgetTake(c.p, c.model, int64(len(body)), time.Now())
			if h == nil {
				budgetLet = let
			} else {
				c.capped = h
				ws := barredOf([]candidate{c}, c.p, false, from, nil)
				msg, back := cappedError(call.Model, ws, time.Now())
				skipped = append(skipped, c.label()+": "+msg)
				if i < len(cands)-1 {
					continue
				}
				if other != nil {
					call.Status, call.Error, call.Usage.ErrType = other.Status, other.Error, other.errType
					s.trace.update(tr, func(t *Route) { t.Fail = toldFail(other) })
					failTo(w, kept, from, call.Status, call.Error)
					break
				}
				if d := time.Until(back); d > 0 && !kept.sent {
					w.Header().Set("Retry-After", strconv.Itoa(int(d.Seconds())+1))
				}
				call.Status, call.Error = 429, cappedRecord(ws)
				failTo(w, kept, from, 429, msg)
				break
			}
		}
		if !autoReset && c.onCredits() {
			// going to the account on its credits, its week used up: a
			// reset it spends by itself when the week runs out goes
			// first (resetBeforeCredits)
			if out, ok := s.resetBeforeCredits(r.Context(), c); ok {
				autoReset = true
				resetFirst = &AutoReset{Who: c.p.Account.User, Text: out.Text(), Agent: c.p.Account.Agent}
			}
		}
		last := i == len(cands)-1
		// the last one's failure is held too when an earlier one failed,
		// for its allowance running out to be told as that one's error
		// and once the agent has the stream's headers from an earlier try's
		// keepalives, for a failure to be told as the stream's error
		// a provider whose errors the user leaves to the client
		// (errors=pass, ne9ko9 on Discord) is held for nothing: its reply,
		// an error too, goes to the agent as it comes, and nothing is
		// asked again, of it or of the next candidate. Only a stream the
		// agent has the headers of already is held, to be told in it
		pass := c.p.PassesErrors()
		// an answer of a member the group's reviewer reads is held whole
		// for it (review.go)
		reviewed := !pass && reviewsAfter(cands, i, reviewer)
		// a member of a group in the group is timed by the innermost
		// group that sets a FirstToken (#2246), else by the group asked
		// for, which follows the default for every group when it sets none
		firstToken := c.firstToken
		if firstToken == 0 && isGroup {
			firstToken = g.FirstTokenOr()
		}
		if c.p.FirstToken > 0 {
			// the provider's own, in a group or not: its next key or
			// account, or the next member, is asked (GoForceX on X)
			firstToken = c.p.FirstToken
		}
		// the last one left, slow to start, is let go once at FirstToken
		// and asked again on a connection of its own, the second time
		// waited for (uk.jent on Discord): a stream stalled before its
		// first token on a vendor's busy connection mostly starts at once
		// on a new one. Not when a group's walk has less than that left
		lastCut := firstToken > 0 && last && streams && !pass && !lastCutDone &&
			(!isGroup || groupBudget-time.Since(walkBegan) >= time.Duration(firstToken)*time.Second)
		hw := newHoldWriter(w, kept.sent || !pass && (!last || lastCut || len(briefLeft) > 0 || len(strictLeft) > 0 || again < max(lastRetries, rateRetries) || other != nil || autoPicks(c) && repicked < 2 ||
			patience > 0 && rounds < replanRounds && (waitFrom.IsZero() || time.Since(waitFrom) < patience) || wantWhole || reviewed))
		// a compaction's summary is held to its end, for a cut or an
		// error halfway to go to the next candidate (#2274)
		hw.wantWhole = (wantWhole || reviewed) && !pass
		hw.review = reviewed
		hw.reviewCalls = reviewed && reviewStalled
		// a group member's reply that said nothing at all goes to the
		// next member while one is left (emptyEnded, #6712); the last
		// one's goes as it came
		hw.emptyFails = isGroup && !last && !pass
		// WorkBuddy's 400 11133 goes to the next one too
		// (failwords.WorkBuddyModelState)
		hw.p = c.p
		// Claude's and GPT's reasoning is held for a refusal after it only
		// while another candidate could answer instead: the last one's
		// refusal isn't asked again, so holding it only kept a lone relay's
		// thinking from Claude Code and Codex until the text began, all at
		// once (iTianbao on X). Gemini's goes as it comes there too: a
		// reply that only reasoned is asked again in place, its reasoning
		// kept and the next try's after it (streamTranslated, #667), so
		// holding it kept Codex on a Gemini model with nothing at all,
		// not even response.created, for the whole of its thinking
		// (LuckymanJC on Discord). DeepSeek's goes as it comes there too
		// once its member has gone on from its thinking to an answer
		// thoughtCleanMost times running (holdsThinking, #4512): its
		// filter refuses after thinking hardly ever, and held, the agent
		// waited every request's whole thinking out.
		// Claude's, GPT's and Gemini's go as they come the same way while
		// a refusal after them can still be handed over (hw.over): held,
		// a group's Claude showed Claude Code its thinking only with its
		// text, all at once, and never its "thinking with <effort>
		// effort" (#4166). Set below, once hw.over is.
		hw.ctx, hw.alive, hw.streams = r.Context(), kept, streams
		// a Claude subscription account's refusal of a big conversation
		// isn't told again to the subscription's other accounts
		// (tooBigToRetell), decided before the try, for its refusal not to
		// be handed over to nobody
		retell, noRetell := 0, false
		if !last && c.claudeAccount() && slices.ContainsFunc(cands[i+1:], candidate.claudeAccount) {
			retell, noRetell = tooBigToRetell(from, body)
		}
		// the last of a strict conversation's own isn't, for a refusal,
		// while Strict left others out (strictLeft)
		refusedLast := last && len(strictLeft) == 0
		if !pass && handsOver(streams, refusedLast || noRetell && len(otherThanClaudeAccounts(cands[i+1:])) == 0, wantWhole || reviewed, from, refusals) {
			// reasoning that went through as it came, and a refusal after
			// it with nothing yet said: the next candidate answers in the
			// same stream (refusalHandover; yhwangl on X)
			hw.over = &refusalHandover{proto: from, seq: -1}
		}
		// the reasoning's hold, above, once the handover is known
		hw.thinkingShown = !s.holdsThinking(c, hw.over != nil) || refusedLast
		report := cacheReport
		if c.p.Account == nil || c.p.Account.Agent != "claude" {
			report = nil
		}
		cacheReportTry(hw, report)
		if streams && !settings.Shared().NoLoopGuard {
			// a reply stuck in a loop is ended, not let run to its limit
			// (#1359)
			hw.loop = &loopGuard{}
			hw.loopLang = conversationLang(from, body)
			hw.reloop = reloops < loopReasks && !pass
		}
		if firstToken > 0 && (!last || lastCut) && streams && !pass {
			// slow to start, the next member is asked (Group.FirstToken)
			hw.firstWait = time.Duration(firstToken) * time.Second
			if left := groupBudget - time.Since(walkBegan); isGroup && left < hw.firstWait {
				// the members before it used the walk's time: it gets
				// what is left, so the walk ends before the client's
				hw.firstWait, hw.budgeted = max(left, time.Millisecond), true
			}
		}
		call.Provider, call.To, call.Usage = c.p.ID, "", ir.Usage{}
		// Codex is told its usage counts every turn's reasoning when this
		// model said so last (reasoning_included.go, #9984)
		claimReasoning(hw, r, agent, from, c)
		model = c.model
		lastTried = c.p
		where = c.p.Where()
		providerKeyID, providerKeyName = "", ""
		if c.p.Account == nil && c.p.Key != "" {
			providerKeyID, providerKeyName = provider.KeyID(c.p.Key), c.p.KeyName
		}
		providerAccount = accountOf(c.p)
		began := time.Now()
		ended = time.Time{}
		if firstBegan.IsZero() {
			firstBegan = began
		}
		hw.first.start = began
		hw.first.onFirst = s.trace.firstContent(tr)
		// when the request that last went out began to (GetConn), and
		// when its body was written
		var asking, asked, wrote atomic.Int64
		var nt netTrace // where the try's time went (TryNet)
		attemptBody := body
		if from == provider.Responses {
			// what another sealed, which this one refused earlier in the
			// conversation, isn't sent to be refused again; its own is
			if b, ok := withoutRefused(stuck, c.vendor(), attemptBody); ok {
				attemptBody = b
			}
		}
		if isGroup {
			in := membersImageInput([]provider.Member{{Provider: c.p, Model: c.model}})
			if seenGroup != nil && s.blindTo(c.p.ID, c.model, in) {
				groupUnknown = in == nil
				b, err := seenGroup()
				if err != nil {
					// only an image of the latest turn fails to be described
					call.Error = "image not described"
					if !last {
						skipped = append(skipped, c.label()+": "+call.Error)
						continue
					}
					see, _ := seeing()
					call.Status = 502
					if r.Context().Err() != nil {
						call.Status, call.Error = canceled(r.Context())
					}
					failTo(w, kept, from, call.Status, fmt.Sprintf("model %q can't see images, and %s couldn't describe the image for it: %v%s%s", c.p.ID+"/"+c.model, see, err, missingSeerNote(), autoSeerNote(see)))
					break
				}
				attemptBody = b
			} else if in != nil && !*in {
				attemptBody, _ = picture.TextOnlyBody(from, body) // omit images in prior turns and tool results
			}
		}
		if s.sightRefused(c.p.ID, c.model) && picture.HasImage(from, attemptBody) {
			// one that turned an image away, with nothing to describe it
			// (else it was described above), is given its tool results'
			// and earlier turns' images omitted, as one its list says is
			// text-only is: a Codex session's screenshot in the history
			// had every later turn refused (aaron0x10 on X). A new image
			// stays, for it to turn away and the next to be asked
			attemptBody, _ = picture.TextOnlyBody(from, attemptBody)
		}
		// sightBody is the try's images where the client put them, before
		// a tool's are moved into a user turn: a moved one is the tool's
		// still, not an image of the user's to be turned away for
		sightBody := attemptBody
		if s.toolImagesRefused(c.p.ID, c.model) {
			// a model that took a tool's image only as text ("Only text
			// tool outputs are supported") is sent it in a user turn after
			// the output, where it sees it (tool_images.go)
			attemptBody = toolImagesAsUserTurn(from, attemptBody)
		}
		// a middleware's onProvider changes what this provider is sent
		attemptBody = triedOn(r.Context(), c.p, c.model, attemptBody)
		// the system prompt the user gave this model goes after the
		// agent's own (model_system.go)
		attemptBody = withModelSystem(r, c.p, c.model, from, attemptBody)
		if !s.fits(c.p.ID, picture.WebPRefused, from) {
			// a provider that took a webp picture for one it can't read
			// (picture/webp.go) has every one of its requests' webps written again
			// before they leave, its later turns not paying the refusal
			// again (#4732)
			attemptBody = picture.WebPAsJPEG(from, attemptBody)
		}
		// Codex's detail "original" goes only where it is taken (qiu_eth)
		if from == provider.Responses && !picture.TakesOriginalDetail(c.p) {
			attemptBody = picture.OriginalAsHigh(attemptBody)
		}
		// a value masking swapped for a placeholder: the model is told to
		// use it as written (treeMan on Discord). A conversation's values
		// are masked again on every turn, so once one is, every later
		// turn is told the same, and its cached prefix holds
		if maskedHits.n > 0 && notesPlaceholders(c.p, from, attemptBody) {
			attemptBody = withPlaceholderNote(from, attemptBody)
		}
		if hint := s.antigravityForeseen(c.p, from, attemptBody); !last && hint != "" {
			// Antigravity would only turn it away, as it did lately, and
			// someone after it may answer: it isn't asked, and nothing is
			// held against the account (#2156). If nobody after it answers
			// but with a quota, the agent is told this, as it would be had
			// Antigravity been asked
			if other == nil {
				other = &Try{Status: antigravity.TurnedAwayStatus, Error: c.p.Name + ": " + hint, errType: antigravity.TurnedAwayErrType}
			}
			skipped = append(skipped, c.label()+": "+hint)
			continue
		}
		// a group tells agents the longest reply a member of it gives
		// (groupEntries); each member is asked for no more than its own.
		// Outside a group only the user's own Max output lowers a request
		// (userOutput): a vendor's figure may be stale, the user's is asked
		if isGroup {
			if n := outputLimit(c.p, c.model); n > 0 {
				attemptBody = withMaxOutput(from, attemptBody, n)
			}
		} else if n := userOutput(c.p, c.model); n > 0 {
			attemptBody = withMaxOutput(from, attemptBody, n)
		}
		// a request naming no reply limit, to an API that would cut it
		// short (DeepSeek's 8K), asks for the model's own, relayed or
		// translated (withOwnOutput)
		attemptBody = withOwnOutput(c.p, c.model, from, attemptBody)
		// a request naming no reply limit, to a model whose API's own
		// default cut a reply having said nothing (noteVoid), asks for
		// the room the model has
		roomless := !namesOutput(from, attemptBody)
		attemptBody, voidRoomed := s.withVoidRoom(c.p, c.model, from, attemptBody)
		attemptBody = withThinkingRoom(c.p, c.model, from, attemptBody)
		if roomFor == c.who()+"|"+c.model {
			if b, ok := withReplyCap(from, attemptBody, roomCap); ok {
				attemptBody = b
			}
		}
		picked := false // the effort asked for in place of the agent's
		// a member fixed at an effort (#189), else the model asked for at
		// one (#536)
		// the levels the group offers (Group.Levels) bound what the agent,
		// a model's suffix or the turn's pick asks for (#671); a member the
		// user fixed at an effort is asked for it
		var levels []string
		if isGroup {
			levels = groupLevels(g, ms, c)
		}
		fixed := cmp.Or(c.effort, withinLevels(askedEffort, levels))
		// the reasoning the rule that put this member first asks it for
		// (#2633), over the agent's, a suffix's and the turn's pick; a
		// member fixed at an effort keeps its own
		ruled := ""
		if c.effort == "" {
			if ruled = ruleEffort(c, hit, nested, ms); ruled != "" {
				fixed = ""
			}
		}
		if fixed == "" && ruled == "" && effort == "" && agentPick != "" && !agyLevelAsked(agent, from, attemptBody) && c.p.Thinks(c.model) {
			// the effort picked in magpie for an agent whose config can't
			// carry one (Cursor Private Inference, #1003), in place of the
			// level it sent, on a model that reasons; a member fixed at
			// one, a suffix and the turn's pick are more particular
			fixed = withinLevels(agentPick, levels)
		}
		// a member that sends another level than the one asked (its
		// EffortMaps, LuckymanJC on Discord: one vendor's high is
		// another's xhigh) is sent that, whoever asked: a suffix, the
		// agent's pick in magpie, the turn's pick or the agent itself. A
		// rule's effort is the user's for this member already
		mappedFrom, mapped := "", ""
		if c.effort == "" && ruled == "" && len(c.effortMap) > 0 {
			in := fixed
			if in == "" && effort != "" {
				in = withinLevels(effort, levels)
			}
			if in == "" {
				in = withinLevels(askedLevel(from, attemptBody), levels)
			}
			if to, ok := mappedLevel(c.effortMap, in); ok {
				mappedFrom, mapped = in, to
			}
		}
		if mapped != "" {
			// "none" turns its reasoning off; another level is asked at
			// the one its model has nearest, as a fixed member's is
			efforts := c.p.Efforts(c.model)
			if mapped != "none" {
				mapped = fitLevel(mapped, efforts)
			}
			attemptBody = withModelEffort(from, attemptBody, c.model, mapped, efforts)
		} else if ruled != "" {
			// asked even of a request that asked for no reasoning, as a
			// member fixed at an effort is; already fitted to its levels
			attemptBody = withModelEffort(from, attemptBody, c.model, ruled, c.p.Efforts(c.model))
		} else if fixed != "" {
			// a member fixed at an effort is asked for it, at the level its
			// model has nearest, whatever the agent asked or the turn's
			// pick: even a request that asked for no reasoning
			efforts := c.p.Efforts(c.model)
			attemptBody = withModelEffort(from, attemptBody, c.model, fitLevel(fixed, efforts), efforts)
		} else if effort != "" {
			// the level this model has nearest to the one picked; one whose
			// levels aren't known isn't asked for more than high, which
			// every vendor with levels takes. The conversation kept a
			// higher one for its cache (keepsEffort) unless an effort
			// update carries the turn's own without losing it.
			pick := effort
			if wanted != "" && from == provider.Responses && plainFor != c.who()+"|"+c.model && takesEffortUpdates(c.p, c.model) {
				pick = wanted
			}
			if b := withEffort(from, attemptBody, fitLevel(withinLevels(pick, levels), c.p.Efforts(c.model))); !bytes.Equal(b, attemptBody) {
				attemptBody, picked = b, true
			}
		} else if e := agentEffort(from, attemptBody); e != "" && e != "none" {
			// the agent's own level, where the group doesn't offer it
			if want := withinLevels(e, levels); want != e {
				attemptBody = withEffort(from, attemptBody, want)
			}
		}
		if isGroup && !c.p.HasPersistent(c.model) {
			attemptBody = persistentFor(from, attemptBody, c.p.Efforts(c.model))
		}
		// a member sent fast is, in its vendor's words, where its model
		// has a fast mode; else it goes as the agent asked
		fast := c.fast && provider.CanFast(c.p, c.model)
		ownFast := fast && provider.OwnFast(c.p, c.model)
		if fast && (!ownFast || from == provider.Chat || from == provider.Responses) {
			// the user's own provider is never sent Claude's speed "fast"
			// in the agent's words, which a relay of theirs may turn
			// away: it is asked for priority on its OpenAI API (#1615,
			// forwardTranslated)
			attemptBody = withFast(from, attemptBody)
		}
		// a pick sent Ultrafast (#1954) asks for it in OpenAI's words; in
		// Claude's, which have none, the try carries it (withUltra). So
		// does one sent fast on a provider whose extra body asks for
		// Ultrafast itself (KoiLx0 on X): fast is never sent slower than
		// the user asked of the provider, and a tier the extra body forces
		// ("!service_tier") goes over both as it says (WithExtraBody). On
		// a provider the user added by its address it is asked for as its
		// Fast is (OwnFast), and turned away, asked again without it
		ultra := fast && (c.ultra || extraUltra(c.p))
		if ultra && (from == provider.Chat || from == provider.Responses) {
			attemptBody = fastjson.WithFields(attemptBody, map[string]any{"service_tier": "ultrafast"})
		}
		// a member known not to think is sent no reasoning ask (#950): the
		// group reasons for the members that do, and asking one that can't
		// is what some vendors turn away with a 400. Every other field goes
		// as the agent sent it, and which member goes first is unchanged.
		// One the user fixed at an effort is left as it is: that is the
		// user saying this model does think, over a catalog that may be
		// wrong about it (the Trae plugin's own model, #950)
		quiet := isGroup && c.effort == "" && len(c.levels) == 0 && quietTo(c.p.ID, c.model)
		if provider.Reasonless(c.p.ID, c.model) {
			// a model the user said takes no reasoning ask is sent none,
			// in a group or not, at a fixed effort or not: not even
			// reasoning turned off (yuexian7 on Discord: its vendor
			// answers reasoning_effort with 422)
			quiet = true
			attemptBody, picked = withoutAnyReasoning(from, attemptBody), false
		} else if quiet {
			attemptBody, picked = withoutReasoningAsk(from, attemptBody), false
		}
		// the reasoning the model is asked for, whoever chose it
		sent = sentEffort(from, attemptBody, c.p, c.model)
		if !takesEffort(c, sent) {
			if j := effortMate(cands[i+1:], c, sent); j >= 0 {
				// its plan doesn't take this level, which another account
				// of its member may (#520): that one first, this one after
				j += i + 1
				cs := slices.Clone(cands)
				cands = slices.Insert(slices.Delete(cs, i, i+1), j, c)
				i--
				continue
			}
		}
		// Ultrafast goes first to an account whose plan offers it, and an
		// account whose own list doesn't is asked for priority (Fast)
		// instead, which every plan with Fast takes (yxinyu715 on X): asked
		// by the client in either of OpenAI's APIs, or by a pick (#1954)
		// OpenAI's own Chat Completions turns Ultrafast away, which its
		// Responses take (OoopsHh on X), so there it goes as Fast too
		openAI := from == provider.Chat || from == provider.Responses
		if (openAI && askedTier(attemptBody) == "ultrafast" || ultra && from == provider.Anthropic) && (!takesTier(c, "ultrafast") || from == provider.Chat && chatNoUltra(c.p)) {
			if j := tierMate(cands[i+1:], c, "ultrafast"); j >= 0 {
				j += i + 1
				cs := slices.Clone(cands)
				cands = slices.Insert(slices.Delete(cs, i, i+1), j, c)
				i--
				continue
			}
			if openAI {
				attemptBody = fastjson.WithFields(attemptBody, map[string]any{"service_tier": "priority"})
			}
			ultra = false
		}
		// an effort changed mid-thread goes as an update in the history,
		// which keeps the prompt the upstream cached (#617)
		updated := false
		if from == provider.Responses && !quiet && plainFor != c.who()+"|"+c.model && takesEffortUpdates(c.p, c.model) {
			if b, ok := withEffortUpdates(stuck, c.who(), c.model, sent, attemptBody); ok {
				attemptBody, updated = b, true
			}
		}
		window := windowOf(c.p, c.model) // as the route's end reads it
		s.trace.update(tr, func(t *Route) {
			t.imageProvider = c.p.ID
			t.Tries = append(t.Tries, Try{ID: c.rest, Model: c.model, Effort: sent, Picked: picked, Fixed: fixed, RuleEffort: ruled, MappedFrom: mappedFrom, Fast: fast, Start: began})
			t.window = window
			if t.Prompt != nil && !t.Done {
				t.Prompt = livePrompt(t.Prompt, window)
			}
		})
		held := false           // answered as its vendor did a moment ago, without asking
		heldRestricted := false // held as an account its vendor restricted (restrictedHeld)
		var heldBack time.Time  // when the first of those held out of their allowance is back
		heldOver := false       // held as overloaded (overloadHeld)
		var queued int64        // ms it waited for a slot of its key's or account's
		var laneErr error       // turned away by its key's or account's queue
		at := &wire.SentAt{}    // the level a translated request was built at
		// the models Copilot's Auto picked for it, where from, and which
		// were refused (#256)
		autoPicked := func() []copilot.AutoPick { return nil }
		entryOf := func() (string, string) { return "", "" }
		var earlyRest Rest
		var spentBeforeTry bool
		restAfterTry := func() Rest {
			if vendorTimed(earlyRest) {
				return earlyRest
			}
			return s.restAfterMarked(c, hw.code(), hw.header, hw.errBody(), hw.sharedPool)
		}
		holdTimed := func(rested Rest, back time.Time) {
			said := cmp.Or(rested.Error, http.StatusText(rested.Status))
			what := "rate limited"
			if rested.Why != failRate {
				what = "out of its allowance"
			}
			msg := fmt.Sprintf("%s (%s: not asked again before %s)", said, what, failwords.HeldClock(back, time.Now()))
			held, heldBack, call.Status, call.Error = true, back, rested.Status, media.NameOnce(c.p, msg)
			if wait := time.Until(back); wait > 0 {
				hw.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
			}
			noteMember(hw, r, c.p, c.model)
			if rested.out != nil && from == provider.Responses {
				// Codex reads usage_limit_reached with the backend's plan and reset.
				writeCodexOut(hw, rested.outHeader, call.Status, msg, rested.out)
			} else {
				writeError(hw, from, call.Status, msg)
			}
		}
		if said, ok := verifyHeld(c); ok && last {
			// the account must be verified first (#152): the agent's
			// reconnects are told so again, not sent on to a vendor that
			// just refused it
			held, call.Status, call.Error = true, http.StatusForbidden, said
			noteMember(hw, r, c.p, c.model)
			writeError(hw, from, call.Status, said)
		} else if status, said, ok := restrictedHeld(c); ok && last {
			// its vendor restricted the account, and it rests so: the
			// refusal is given again without asking (restrictedHeld),
			// until the rest ends or is lifted
			held, heldRestricted, call.Status, call.Error = true, true, status, said
			noteMember(hw, r, c.p, c.model)
			writeError(hw, from, call.Status, said)
		} else if rested, back, ok := quotaHeld(cands[i:]); ok && last {
			// it rests out of its allowance, and so does every key that
			// was left (#1772: four Ollama Cloud keys out for the week,
			// each asked again, and refused, on every request): its
			// refusal is given again without asking, with when the first
			// of them is back as Retry-After, for an agent that waits as
			// told to ask then rather than at once
			msg := fmt.Sprintf("%s (out of its allowance: not asked again before %s)", rested.said, failwords.HeldClock(back, time.Now()))
			held, heldBack, call.Status, call.Error = true, back, rested.Status, media.NameOnce(c.p, msg)
			// the answer names who held it, as one asked would: a magpie
			// using this one rests that model of it alone (remoteModelRest)
			noteMember(hw, r, c.p, c.model)
			writeError(hw, from, call.Status, msg)
		} else if rested, back, ok := timedHeld(timedCandidates); ok && last {
			// it rests on a 429 till the time its vendor named, and so
			// does every one that was left (hsjzg58958 on X: limited for
			// 300 seconds, each account was asked again about every half a
			// second as the agent retried, until the vendor flagged them):
			// the agent is answered here, with when the first of them is
			// back as Retry-After. Set on the held answer too, so it isn't
			// taken for a moment's limit and asked again in a second
			// (passing) or in the patience's rounds (busy)
			holdTimed(rested, back)
		} else if rested, back, ok := overloadHeld(cands[i:]); ok && last {
			// its vendor said it is overloaded, and it rests so, as does
			// every one that was left, or out of its allowance or limited
			// till a time named: the agent is answered the overload here,
			// with when the first of them is back as Retry-After, rather
			// than the vendor asked again on every retry of the agent's
			// (希莉綾 on Discord: two ChatGPT Business accounts banned
			// after days of 529s, each asked again as Codex retried)
			said := rested.Error
			if said == "" {
				said = http.StatusText(rested.Status)
			}
			msg := fmt.Sprintf("%s (overloaded: not asked again before %s)", said, failwords.HeldClock(back, time.Now()))
			held, heldOver, heldBack, call.Status, call.Error = true, true, back, rested.Status, media.NameOnce(c.p, msg)
			if wait := time.Until(back); wait > 0 {
				hw.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
			}
			noteMember(hw, r, c.p, c.model)
			writeError(hw, from, call.Status, msg)
		} else {
			// a stream that fails before anything is said is let go at
			// once (hw.stop), not read on until the vendor hangs up
			ctx, stop := context.WithCancel(wire.WithSentAt(r.Context(), at))
			if isGroup {
				ctx = groupTry(ctx)
			}
			if ownFast {
				ctx = withOwnFast(ctx)
			}
			if ultra && from == provider.Anthropic {
				ctx = withUltra(ctx)
			}
			if !last {
				// another candidate is asked if this one can't answer
				// now: a plugin whose vendor queues the request says so
				// at once instead of waiting in the queue (FallbackHeader)
				ctx = withFallback(ctx)
			}
			if freshNext {
				// asked again after a slow start (lastCut): not on the
				// connection it stalled on
				ctx, freshNext = netproxy.Fresh(ctx), false
			}
			hw.stop, hw.name = stop, c.p.Name
			if magpieAsks(r) {
				// another magpie asked: its log is told the tier this
				// one sent (stampTier)
				p := c.p
				hw.tierStamp = func(h http.Header) { stampTier(h, p, at.Tier) }
			}
			if sentBy(c.p) == "claude" {
				// the entry point its Claude Code run takes, for the
				// try's row (Try.Entry)
				ctx, entryOf = claude.WithEntry(ctx)
			}
			if autoPicks(c) {
				// the reply names the pick it went as last (#256: it
				// named one Copilot refused)
				p := c.p
				ctx, autoPicked = copilot.WithAutoPicks(ctx, func(m string) { noteMember(hw, r, p, m) })
			}
			// when the request last went out to the vendor, its body
			// written: what came after is the vendor's (Record.Sent).
			// Before it, from when it began to go out, is connecting and
			// sending the body, and before that magpie's (#1532); and each
			// step of its way out, for the Routing page to say whose time
			// a slow turn was (TryNet)
			ctx = httptrace.WithClientTrace(ctx, nt.hooks(&asking, &asked, &wrote))
			// the headers of its vendor's reply the provider passes on go
			// with the try's own, to the agent if it is the one it gets
			// (#4145)
			ctx = withReplySink(ctx, c.p.ID, hw.heardUpstream)
			if from != provider.Responses {
				// the reasoning its calls carry that this one refused
				// earlier in the conversation isn't sent to be refused
				// again (reasoning_carry.go, #4798)
				ctx = withSealScope(ctx, c.p.ID, stuck, c.vendor())
			}
			// a key or account with a MaxConcurrency is asked once one of
			// its slots is free, in turn; the agent gone while it waits,
			// nothing is sent (the 499 below)
			// its queue full, or waited out (QueueLimit, QueueWait), it is
			// turned away below
			// queued is only the time it stood in its lane's queue and
			// waited for its minute, not the keepalive's start and stop
			// around them: a provider with no limit, or a slot and room
			// free at once, never reads as queued (#2153: 1ms on a busy
			// machine)
			// a streaming agent waiting is kept alive meanwhile
			queuedAlive := hw.keepQueued()
			var release func()
			var inLane time.Duration
			var mate candidate
			// the slot of its gateway key's first, once for the request
			// (key_slots.go): its agent gone meanwhile, nothing is sent
			inKey, err := keySlot(ctx)
			inKey, nearInKey = inKey+nearInKey, 0
			if err == nil && handed.release != nil {
				// it left a full lane's queue for this one, whose slot it
				// took as it did (waitMate): the wait there is its queue
				release, handed.release = handed.release, nil
				inLane, handed.waited = handed.waited, 0
			} else if err == nil {
				// waiting, it goes to the first other key or account with
				// room, not resting, once there is one (01huadalang on
				// Discord: the requests already waiting for a third ZCode
				// account waited on once the first two were back), unless
				// it is a kept turn's tool result, which waits for its
				// own (staysWithin, #9058)
				var move func() (bool, time.Time)
				if !staysWithin(aff, c) {
					move = func() (bool, time.Time) {
						m, rel, next, ok := s.waitMate(cands, i, isGroup, gaveWay, all)
						if !ok {
							return false, next
						}
						mate, handed.who, handed.release = m, m.who(), rel
						return true, time.Time{}
					}
				}
				queue := c.p.QueueLimit
				if c.p.NoQueue {
					queue = noLaneQueue
				}
				release, inLane, err = s.lanes.take(ctx, c.who(), c.p.LaneLimit(), queue, time.Duration(c.p.QueueWait)*time.Second, move)
			}
			if err == nil {
				// the reply's reading has the turns come back by now
				// (turnSpends), and its lane counts it. A Codex reply
				// tells it in its headers (toldReading), a Claude run in
				// its rate_limit_event (readOutput, #9148); any other
				// reply, or no reply, is taken to have it now, as before
				// #9137
				claim := s.lanes.began(c.who())
				if c.p.Account != nil && (c.p.Account.Agent == "codex" || c.p.Account.Agent == "claude") {
					ctx = withReadClaim(ctx, claim)
				} else {
					claim.told()
				}
				if onWay != nil {
					onWay()
					onWay = nil
				}
			}
			if errors.Is(err, errMoved) {
				// nothing was sent, and nobody failed: the one with room is
				// asked now, this one keeps its place after it. The try
				// never went out, so the route lists it no more
				queuedAlive()
				stop()
				s.trace.update(tr, func(t *Route) { t.Tries = t.Tries[:len(t.Tries)-1] })
				if firstBegan.Equal(began) {
					// the first try's wait is the next one's queue, not a
					// failed try's time
					firstBegan, handed.waited = time.Time{}, inKey+inLane
				}
				gaveWay[c.who()] = true
				cands = movedAhead(cands, i, mate)
				i--
				continue
			}
			var inMinute time.Duration
			var rested Rest
			var back time.Time
			var cooled bool
			if err == nil {
				rested, back, cooled = timedHeld([]candidate{c})
			}
			if err == nil && !cooled && c.p.RPMLimit() > 0 {
				// with a MaxRPM, it then waits for room in the minute, and
				// goes counted in it; the requests it makes on the way
				// count too (rpm.go)
				if inMinute, err = s.rpms.wait(ctx, c.who(), c.p.RPMLimit(), rpmWait(c.p)); err != nil {
					release()
				} else {
					ctx = s.paidFor(ctx, c.p, c.who())
					rested, back, cooled = timedHeld([]candidate{c})
				}
			}
			queuedAlive()
			queued = (inKey + inLane + inMinute).Milliseconds()
			if err != nil && keyRefused(err) {
				stop()
				s.trace.update(tr, func(t *Route) {
					tt := &t.Tries[len(t.Tries)-1]
					tt.Done, tt.Status, tt.Error, tt.Queued, tt.Millis = true, call.Status, call.Error, queued, time.Since(began).Milliseconds()
				})
				break
			}
			var tooMany *errRPM
			if errors.Is(err, errQueueFull) || errors.Is(err, errQueueWait) || errors.As(err, &tooMany) {
				laneErr = err
			}
			if cooled {
				// The previous occupant may have published a limit while this
				// request waited for its lane. Return the slot without sending.
				release()
				if !last {
					if allRested, firstBack, allHeld := timedHeld(cands[i:]); allHeld {
						rested, back = allRested, firstBack
						cands, last = cands[:i+1], true
					} else {
						stop()
						s.trace.update(tr, func(t *Route) { t.Tries = t.Tries[:len(t.Tries)-1] })
						if firstBegan.Equal(began) {
							firstBegan, nearInKey = time.Time{}, inKey+inLane+inMinute
						}
						skipped = append(skipped, c.label()+": resting until "+failwords.HeldClock(back, time.Now()))
						continue
					}
				}
				holdTimed(rested, back)
			} else if err == nil {
				if queued > 0 {
					s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1].Queued = queued })
				}
				if isGroup && len(busyNow) > 0 {
					// This try can publish its own rest before releasing the lane.
					spentBeforeTry = spentAfter([]candidate{c})
				}
				func() {
					// the slot is the vendor's until the reply is read to
					// its end or the agent has gone: attempt returns then
					defer release()
					func() {
						defer hw.watch()()
						defer notePhase(ctx, "upstream")()
						call.Status, call.Error = s.attempt(hw, r.WithContext(ctx), from, c.p, c.model, attemptBody, &call)
					}()
					if hw.code() == http.StatusTooManyRequests && hw.failed() && !hw.refused && !hw.turnedAway && !hw.modelState {
						body := hw.errBody()
						if !promptRefused(hw.code(), body) && !qwenPlanBusy(c.p, hw.code(), body) && !creditsAgain(c, hw.code(), body) {
							earlyRest = s.restAfterFailure(c, hw.code(), hw.header, body, hw.sharedPool, true)
						}
					}
				}()
			}
			stop()
		}
		if handed.release != nil && handed.who == c.who() {
			// answered without asking (verifyHeld, restrictedHeld,
			// quotaHeld): the slot taken for it goes back
			handed.release()
			handed.release = nil
		}
		if laneErr != nil {
			// its key's or account's queue was full, or it waited as long
			// as it may: nobody failed, and nobody rests; the next is
			// asked, else the agent is told (#892)
			call.Status, call.Error = http.StatusTooManyRequests, laneMessage(c, laneErr, queued)
			s.trace.update(tr, func(t *Route) {
				tt := &t.Tries[len(t.Tries)-1]
				tt.Done, tt.Status, tt.Error, tt.Queued, tt.Millis = true, call.Status, call.Error, queued, time.Since(began).Milliseconds()
			})
			if !last {
				// a reserve of its provider is not asked in its place: a
				// full lane fails nobody, and the reserve is held back for
				// the provider not to be used from one account more at
				// once (keepAtOnce)
				cands = dropReserves(cands, i, c.p.ID)
			}
			if i < len(cands)-1 {
				skipped = append(skipped, c.label()+": "+call.Error)
				continue
			}
			if !kept.sent {
				after := "1"
				if e := (*errRPM)(nil); errors.As(laneErr, &e) {
					after = e.retryAfter() // when the minute has room
				}
				w.Header().Set("Retry-After", after)
			}
			failTo(w, kept, from, call.Status, call.Error)
			// nobody was asked, and the agent is told: the ledger gets
			// the row, as any other turn-away leaves one, and the usual
			// entry in Recent calls is the one serve writes at its end
			call.Millis = time.Since(start).Milliseconds()
			logged()
			break
		}
		hw.settle()
		if hw.code() > 0 && hw.code() < 400 && !hw.refused {
			heardReasoning(r, agent, call.Kind, from, c, call.To, call.Usage)
		}
		if hw.handedOver {
			// its refusal came after its reasoning went to the agent: the
			// next try's stream follows it as the same reply
			w = spliceAfter(w, hw.over)
		}
		reasked += hw.reasked
		if hw.code() > 0 && hw.code() < 400 && !hw.refused {
			// an answer, passing or held whole: the model holds a prompt
			// this size (tooLongUnsaid)
			s.noteHeld(c.p.ID, c.model, call.Usage.Prompt())
		}
		if hw.passing {
			clientResponseID = call.Usage.ResponseID
		}
		if !hw.passing && !hw.refused && modelRetired(hw.code(), hw.errBody()) {
			// the vendor's list may still name it (OpenCode Zen's
			// exo-free): it leaves the lists of this provider's models; a
			// refusal is about the request, whatever it says (#3274)
			provider.Retire(c.p.ID, c.model)
		}
		outgrew := false // a failure that didn't say so was the request's length
		if !hw.passing && !hw.refused && hw.code() >= 400 {
			size := func() int {
				req, err := parse(from, attemptBody)
				if err != nil {
					return -1
				}
				return estimate(req)
			}
			if msg, ok := tooLongUnsaidOf(c.p, c.model, size, s.heldOf(c.p.ID, c.model), hw.code(), hw.errBody()); ok {
				// told as an overflow: not asked again, of this one or
				// another, and nobody rests
				hw.failure, hw.failMsg, outgrew = http.StatusBadRequest, msg, true
			}
		}
		reviewedAs := ""
		if hw.review && !hw.passing && hw.failure == 0 && hw.code() >= 200 && hw.code() < 300 && r.Context().Err() == nil {
			// an answer that ends the turn, held whole: the reviewer reads
			// it before the agent has it. Or the next step of a long
			// turn's work, read for a stall
			var ask *Request
			what, sentBack := "", ""
			said, final := finalAnswer(from, hw.held.Bytes())
			switch {
			case final && reviewAnswer:
				ask, what, sentBack = reviewFor(reviewReq, said, reviewRoom(cands, reviewer)), reviewedAnswer, reviewRedo
			case reviewStalled:
				if step, ok := stepOf(from, hw.held.Bytes()); ok {
					ask, what, sentBack = stallFor(reviewReq, step, reviewRoom(cands, reviewer)), reviewedStall, reviewStuck
				}
			}
			if ask != nil {
				redo, why, err := s.review(r, ask, reviewer)
				switch {
				case err != nil:
					// not counted: a later reply of the turn is read
					reviewedAs = "unreviewed"
				case redo:
					reviewedAs = "redo"
					hw.failure, hw.failMsg = http.StatusBadGateway, sentBack+": "+why
					noteReviewed(reviewKey, reviewTurnN, reviewOpen, what, true, time.Now())
				default:
					reviewedAs = "approved"
					noteReviewed(reviewKey, reviewTurnN, reviewOpen, what, false, time.Now())
				}
			}
		}
		if hw.failure != 0 { // the stream failed before any of it was sent
			call.Status, call.Error = hw.failure, media.NameOnce(c.p, hw.failMsg)
			if hw.turnedAway {
				// Antigravity's refusal said as the stream's error event:
				// its words, and why, as its 429 is told (#1425)
				call.Error = providerError(c.p, hw.failMsg, []byte(hw.failMsg))
			}
		}
		if hw.turnedAway {
			s.agTurnedAway.Store(time.Now().UnixNano())
		}
		if hw.turnedAway && !strings.HasSuffix(call.Error, hw.turnedAwayHint) {
			call.Error += " — " + hw.turnedAwayHint
		}
		if hw.refused {
			// the vendor's safety filter, with nothing said (#248)
			call.Error = refusedError(c.p, c.model, hw.failMsg)
		}
		if hw.looped != "" {
			// ended for looping (#1359): the agent had its 200 and the
			// stream's error; logged apart from the vendor's own errors
			call.Status, call.Error, call.Usage.ErrType = hw.status, c.p.Name+": "+hw.looped, loopErrType
		}
		if wentAt = sent; at.Set {
			wentAt = at.Effort
		}
		wentTier = at.Tier
		if t, ok := hw.sentThere(); ok && c.p.IsRemoteMagpie() {
			// the tier the remote magpie sent its vendor (stampTier)
			wentTier = t
		}
		ended = time.Now()
		try := Try{ID: c.rest, Model: c.model, Effort: wentAt, Picked: picked, Fixed: fixed, RuleEffort: ruled, MappedFrom: mappedFrom, Fast: fast, Start: began, Done: true, Status: call.Status, Millis: ended.Sub(began).Milliseconds(), Error: call.Error, Queued: queued,
			Served: call.Usage.Served, Upstream: call.Usage.Upstream, Counted: call.Usage.Counted, Pin: c.p.ClinePassAsked(c.model), Tier: wentTier, TierServed: call.Usage.Tier, Auto: autoPicked(),
			Net: nt.timing(began, queued), SentBy: sentBy(c.p)}
		if resetFirst != nil {
			// the reset spent for it before it was asked
			try.Reset, resetFirst = resetFirst, nil
		}
		asName := provider.SentNameOnIn(wiresOf(r.Context()), c.p.ID, accountAgent(c.p), c.model, sent)
		wentAs = wire.SentName(c.model, at.Model, asName)
		try.Wire = wentAs
		try.Entry, try.EntryWhy = entryOf()
		try.Swapped, try.Routed = swapped(asName, call.Usage.Served) && !usage.ListedAs(c.p.ID, c.model, call.Usage.Served), usage.GroupRouted(asName, call.Usage.Served)
		try.TTFT, try.FirstText = hw.first.ms()
		// the reply's first reasoning, or, when its stream didn't show the
		// reasoning being written, the time it went to the vendor
		// (reasonedFrom, Anotiaww on X)
		sentAt := nt.sentAt(began)
		try.FirstReasoning = hw.first.reasonedFrom(began, sentAt, call.Usage.Billed().Reasoning)
		try.ReasoningHidden = hw.first.hidesReasoning(call.To, call.Usage.Billed().Reasoning)
		call.ReasoningHidden = try.ReasoningHidden
		try.Flow = hw.first.flowFor(call.Usage.Reasoning)
		call.Flow = try.Flow
		// the request's, from when it came as its ms are: the time before
		// this try, the ones that failed first, is in it
		call.TTFT, call.FirstText = sinceStart(began.Sub(start), hw.first.first), sinceStart(began.Sub(start), hw.first.text)
		call.FirstReasoning = hw.first.reasonedFrom(start, sentAt, call.Usage.Billed().Reasoning)
		// A try that fails from here and hands the request on, to another
		// account or member or the same one again, is in the ledger with
		// what its vendor billed for it, as a refusal's is: a Claude
		// subscription run that failed after Anthropic began its reply had
		// written the whole conversation to that account's cache, and the
		// next account wrote it again, while the Usage page counted the
		// second alone, "2 tries" the only sign of the first (hhxk233 and
		// Kayrainforest on X). So is one that billed nothing, with its
		// status and the vendor's words: a member's 429 or 529 the
		// Routing page showed for a moment was nowhere on the Requests
		// page, the answer's "2 tries" the only sign of it (Dazzle_sys on
		// X), while Codex's own sign-in already kept a row for each try
		// it handed on (codexUpstreamOn's handOn). A try that never went
		// out (call.To empty) has none.
		failedRow = func() {
			if call.To == "" {
				return
			}
			u := call.Usage.Billed()
			rec := usage.Record{RouteID: tr.ID, Time: began, Agent: call.Agent, Via: call.Via, Provider: call.Provider, Host: where, Model: c.model,
				ProviderKeyID: providerKeyID, ProviderKeyName: providerKeyName, ProviderAccount: providerAccount,
				Requested: call.Model, Served: call.Usage.Served, Wire: wentAs, Upstream: call.Usage.Upstream,
				Input: u.Input, Output: u.Output, CacheRead: u.CacheRead,
				CacheWrite: u.CacheWrite, CacheWrite1h: u.CacheWrite1h, CacheUnknown: u.CacheNotCounted(), Reasoning: u.Reasoning, Credits: call.Usage.Credits, Effort: wentAt, Millis: try.Millis, Status: call.Status,
				TierAsked: tierAsked, TierSent: wentTier, TierServed: call.Usage.Tier,
				TTFT: try.TTFT, FirstText: try.FirstText, FirstReasoning: try.FirstReasoning, ReasoningHidden: try.ReasoningHidden, Flow: try.Flow, Session: sessionOf(r.Header), NativeSession: nativeSessionOf(r.Header), Kind: call.Kind,
				RequestID: call.Usage.RequestID, Endpoint: endpointOf(r, from, call.To, c.p, c.model), Archive: call.archiveName(), HandedOn: true}
			failedWith(&rec, call.Status, call.Error, call.Usage.ErrType)
			failed := &Call{RequestBody: call.RequestBody, RequestTruncated: call.RequestTruncated, ResponseBody: string(hw.errBody()), maskIn: call.maskIn}
			if call.wholeIn != nil {
				failed.wholeIn, failed.wholeOut = call.wholeIn, hw.errBody()
			}
			withBodies(&rec, failed)
			appendAdvised(r, rec, call.Usage)
		}
		sentMs, ownMs, retriedMs, queuedMs = 0, 0, 0, 0
		if at := wrote.Load(); at > 0 && call.TTFT > 0 {
			sentMs = min(max(time.Unix(0, at).Sub(start).Milliseconds(), 1), call.TTFT)
			ownMs, retriedMs, queuedMs = splitSent(sentMs, start, firstBegan, began, asked.Load(), queued)
		}
		if r.Context().Err() != nil && !hw.ended {
			// the agent went away: nobody failed, and nobody else is asked
			call.Status, call.Error = canceled(r.Context())
			try.Status, try.Error, try.Fail = call.Status, call.Error, failCanceled
			watched.attempt(call, try, c.p.ID, sent, hw, capture)
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			break
		}
		if hw.stuck != "" {
			// the vendor said nothing for translatedQuietLongest while the
			// agent was kept alive (keepQuiet): it is told so, and nobody
			// else is asked after it has waited that long
			call.Status, call.Error = http.StatusGatewayTimeout, hw.stuck
			try.Status, try.Error = call.Status, call.Error
			watched.attempt(call, try, c.p.ID, sent, hw, capture)
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			if !hw.ended {
				failTo(w, kept, from, call.Status, hw.stuck)
			}
			break
		}
		if hw.slow {
			// no first content in the group's FirstToken, and nothing of
			// it sent: the next member is asked, and this one doesn't
			// rest the first time, a long prompt being slow to start
			// anywhere; slow again and again, its model rests on this
			// account (restSlow)
			call.Status, call.Error = http.StatusGatewayTimeout, fmt.Sprintf("%s: no first token in %ds", c.p.Name, firstToken)
			try.Status, try.Error, try.Fail = call.Status, call.Error, failSlow
			// a member left out as resting only for a while (briefLeftOf)
			// is asked next, as after a failure, before the last one is
			// asked again (#9166): it is not the last one left
			leftOut := false
			if last && len(briefLeft) > 0 {
				if m, more, ok := nextBrief(briefLeft, false); ok {
					cands, briefLeft, leftOut = append(slices.Clip(cands), m), more, true
				}
			}
			if lastCut && !leftOut {
				// the last one left: asked again, once, on a connection
				// dialled for it (netproxy.Fresh), and waited for. It
				// doesn't rest: it is the only one there is, and one slow
				// start is the stalled connection's as much as its own.
				// Its vendor may bill the try let go
				lastCutDone, freshNext = true, r.Context().Err() == nil
			} else if hw.budgeted {
				// cut short by the walk's budget, not slow of its own
				// accord: nobody rests for it
				call.Error = fmt.Sprintf("%s: no first token within the group's %ds budget", c.p.Name, int(groupBudget.Seconds()))
				try.Error = call.Error
			} else if rest, ok := restSlow(c, time.Now()); ok {
				try.Rest = &rest
			}
			call.TTFT, call.FirstText, call.Flow, call.FirstReasoning = 0, 0, 0, 0
			watched.attempt(call, try, c.p.ID, sent, hw, capture)
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			if freshNext {
				i--
				continue
			}
			if hw.budgeted || isGroup && time.Since(walkBegan) >= groupBudget {
				// the group's time is spent: no further member is asked
				// to start after the client has given up, and the error
				// names the budget (#5113)
				msg := fmt.Sprintf("no member of the group answered within its %ds budget", int(groupBudget.Seconds()))
				call.Status, call.Error = http.StatusGatewayTimeout, msg
				failTo(w, kept, from, call.Status, msg)
				break
			}
			if other == nil {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			skipped = append(skipped, c.label()+": "+call.Error)
			continue
		}
		if hw.relooped {
			// its reasoning ran into a loop before it said a word (#1359),
			// and it was let go: asked again, once, of the same one, as a
			// translated reply is in place; asked again, it mostly doesn't
			// loop. The agent keeps what it has, and the next try's stream
			// follows it. Nobody rests: the model looped, not the account
			// (#2436: pi's Chat to WorkBuddy was ended at once)
			reloops++
			call.Error = c.p.Name + ": " + replyread.Relooped
			try.Status, try.Error, try.Fail = call.Status, call.Error, failLoop
			call.TTFT, call.FirstText, call.Flow, call.FirstReasoning = 0, 0, 0, 0
			watched.attempt(call, try, c.p.ID, sent, hw, capture)
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			select {
			case <-time.After(retryPause):
			case <-r.Context().Done():
			}
			i--
			continue
		}
		try.Reviewed = reviewedAs
		watched.attempt(call, try, c.p.ID, sent, hw, capture)
		// its vendor said it is overloaded (vendorOverloaded): it rests,
		// longer each time (restOverload), and is asked no more than
		// overloadAsks times in this request (overSpent), never again at
		// once but for a kept conversation's one ask after a moment
		// (keptAgain, jiabubu), and in a round not before its rest is
		// over (noteBusy)
		overTry := heldOver || hw.failed() && !hw.refused && !hw.turnedAway && overloadedFailure(c, hw.code(), hw.header, hw.errBody())
		if overTry && !heldOver {
			overAsked[c.restID()]++
		}
		overSpent := heldOver || overTry && overAsked[c.restID()] >= overloadAsks
		if reviewedAs == "redo" {
			// the reviewer sent the answer back: it answers in its place,
			// its candidates next, and the rest of the turn goes to it
			// first. Nobody rests: the answer was the model's, not the
			// account's
			if other == nil {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			cands = reviewerFirst(cands, i+1, reviewer)
			try.Fail = failOther
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			continue
		}
		if hw.stream && hw.failure != 0 && !hw.passing && !hw.refused && !c.p.PassesErrors() &&
			streamEffortRefused(hw.failure, hw.errBody(), wentAt) && !s.turnedAway(c.p, c.model, wentAt, call.To) {
			// A refusal of none can be an error event inside a 200 stream
			// (#4311), after the HTTP retry path returned. Nothing reached
			// the client, so learn the refusal and ask this one at its
			// lowest level, as for an HTTP 400. The learned mark bounds
			// the retry even when the next stream refuses that level too.
			refused := offRefused(c.model)
			if otherOffNamed[wentAt].Match(hw.errBody()) {
				refused = levelRefused(c.model, wentAt)
			}
			s.markUnfit(c.p.ID, refused, call.To)
			try.Fail = failEffort
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			i--
			continue
		}
		if last && len(briefLeft) > 0 && hw.failed() && !hw.refused && !hw.turnedAway && hw.mayAskAgain() &&
			!routedThere(hw.header) {
			// the last one asked failed for something of its own, not
			// the request's (failed: rate limited, busy, a 5xx, no
			// connection, its key or allowance), and a member left out
			// as resting only for a while magpie guessed may answer now
			// (briefLeftOf): it is asked next, as one after this in the
			// order would be, rather than this one again until the agent
			// has its error (justforlxz on X). This one fails over as
			// any before the last does, and rests as it would. A
			// failure about the request (a 400) isn't failed, and the
			// vendor's safety filter (refused) or a prompt turned away
			// is the request's too. A member asked while it rested in
			// the last handOnEvery isn't handed it, so a group down whole
			// isn't asked every member a request (#1799)
			if m, more, ok := nextBrief(briefLeft, busyFor(c, hw.code(), hw.errBody())); ok {
				cands, briefLeft = append(slices.Clip(cands), m), more
				last = false
			}
		}
		if autoPicks(c) && repicked < 2 && !hw.passing && hw.code() == http.StatusBadRequest &&
			(copilot.Refusal(hw.errBody()) || wrongEndpoint(hw.code(), hw.errBody())) {
			// Copilot refused the model its Auto picked, and Auto has
			// picked another, which is asked for on the APIs it is
			// served on (#256)
			repicked++
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			i--
			continue
		}
		if resealed < 3 && from != provider.Responses && !hw.passing && hw.code() >= 400 && foreignReasoning.Match(hw.errBody()) {
			// the same refusal of a client of another API: the sealed
			// reasoning its calls' ids carry (reasoning_carry.go), which
			// a Responses upstream other than the one that sealed it
			// can't read, and which every later turn of the client's
			// history carries again. Asked again without it, and never
			// sent here again in the conversation (#4798): first what
			// another sealed, its own kept (sealedWho); refused still, all
			// of it
			others := resealed == 0
			resealed = 3
			if others && refuseCarried(stuck, c.vendor(), from, attemptBody, true) {
				resealed = 1
			}
			if resealed == 1 || refuseCarried(stuck, c.vendor(), from, attemptBody, false) {
				try.Fail = failForeign
				s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
				i--
				continue
			}
		}
		if resealed == 0 && from == provider.Responses && !hw.passing && hw.code() >= 400 && foreignReasoning.Match(hw.errBody()) {
			// a conversation back on an account it was on before carries
			// what that one sealed itself beside another's: asked again
			// first with only the other's left out (sealedWho), for its
			// cache to read on past them
			resealed = 1
			if others, all := refuseOthers(stuck, c.vendor(), attemptBody); others {
				if all {
					// nothing of its own kept: asked as without every seal,
					// whoever is asked next, and only the compaction is
					// left to take out
					resealed = 2
					if b, ok := withoutSeals(body); ok {
						body = b
					}
				}
				try.Fail = failForeign
				s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
				i--
				continue
			}
		}
		if resealed < 3 && from == provider.Responses && !hw.passing && hw.code() >= 400 && foreignReasoning.Match(hw.errBody()) {
			// the conversation moved here from another account or vendor,
			// whose seals this one can't read: asked again without them
			// (its reasoning, and each message's, call's and web search's
			// sealed copy, #3887), and what it refused isn't sent here
			// again. xAI says so as a 400, or as the stream's error, which
			// may be read as another status. Refused again, or with
			// nothing else sealed to leave out, it's the compaction OpenAI
			// sealed that goes (waroy: Codex compacted on GPT, then
			// switched to Grok)
			b, ok := []byte(nil), false
			if resealed == 1 {
				resealed = 2
				if b, ok = withoutSeals(body); ok {
					refused(stuck, c.vendor(), attemptBody, b)
				}
			}
			// a compaction sealed where native compaction is on is never
			// left out: its writer's refusal goes back as it came (#1099)
			if !ok && checkpoint == nil && !s.compactsNatively(c.p, c.model) {
				resealed = 3
				if b, ok = withoutRefusedCompaction(body); ok {
					refused(stuck, c.vendor(), attemptBody, b)
				}
			}
			if ok {
				body = b
				try.Fail = failForeign
				s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
				i--
				continue
			}
		}
		if updated && !outgrew && !hw.passing && hw.code() == 400 {
			// the upstream turned the update items away: asked again as
			// the agent sent it, and if that goes, never sent them again
			plainFor = c.who() + "|" + c.model
			try.Fail = failUpdate
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			i--
			continue
		}
		if plainFor == c.who()+"|"+c.model && call.Status > 0 && call.Status < 400 {
			effortUpdatesRefused(c.who(), c.model)
		}
		if !hw.passing && !s.toolImagesRefused(c.p.ID, c.model) && toolImageRefused(hw.code(), hw.errBody()) && picture.HasToolImage(from, sightBody) {
			// the model takes an image from the user but not in a tool's
			// output ("Only text tool outputs are supported"): it is asked
			// again at once with the tool's images in a user turn after
			// it, as every later request to it is, keeping its place, and
			// doesn't rest
			s.refuseToolImages(c.p.ID, c.model)
			try.Fail = failToolImages
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			i--
			continue
		}
		if !hw.passing && !s.sightRefused(c.p.ID, c.model) && imageRefused(hw.code(), hw.errBody()) && picture.HasImage(from, attemptBody) {
			// the model turned the image away, its list or models.dev
			// having said it sees: it is text-only from now on (blindTo),
			// and with a model to describe images it is asked again with
			// them described, before any other candidate — the user picked
			// this one, and the Image recognition model is what they set
			// for it. A pick of DeepSeek-V4.1-Flash at a relay serving it
			// text-only went on to the same model at another provider
			// (xyenon). With nothing to describe them it goes on as
			// before, to a candidate that may see.
			s.refuseSight(c.p.ID, c.model)
			if isGroup && seenGroup != nil {
				try.Fail = failSight
				s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
				i--
				continue
			}
			if see, ok := seeing(); ok && !isGroup {
				if seen, err := s.seenBody(withDescribeFor(r.Context(), call.Agent, call.Model, sessionOf(r.Header), false), from, body, see); err == nil {
					body = seen
					try.Fail = failSight
					s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
					i--
					continue
				}
			} else if _, current := picture.TextOnlyBody(from, sightBody); !current {
				// nothing describes them, and the images are a tool's or
				// an earlier turn's: it is asked again with them omitted
				// (sightRefused above), keeping its place (aaron0x10 on X)
				try.Fail = failSight
				s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
				i--
				continue
			}
		}
		if !floored && !hw.passing && hw.code() == 400 {
			// asked for fewer tokens than this provider answers with (#64)
			if b, ok := withTokenFloor(body, tokenFloor(hw.errBody())); ok {
				floored, body = true, b
				try.Fail = failFloor
				s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
				i--
				continue
			}
		}
		if voidRoomed && !hw.passing && outputFieldRefused(hw.code(), hw.errBody()) {
			// the room asked for after a void (noteVoid) turned away as
			// more than the model takes: asked again naming none, as the
			// client did, and so from then on
			s.forgetVoidRoom(c.p.ID, c.model)
			try.Fail = failRoom
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			i--
			continue
		}
		if voidFor != c.who()+"|"+c.model && roomless && !voidRoomed && !hw.passing && hw.failed() && fastjson.BodyHas(hw.errBody(), cutVoidWords) && s.voidRoomOf(c.p.ID, c.model) > 0 {
			// the request named no reply limit and the API's own default
			// cut the reply having said nothing (noteVoid): the same one
			// is asked again, at once, for the room its model has —
			// another ask, not the same budget burnt twice (#2972)
			voidFor = c.who() + "|" + c.model
			try.Fail = failRoom
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			i--
			continue
		}
		if roomFor != c.who()+"|"+c.model && !hw.passing && (hw.code() == 400 || hw.code() == 422) {
			// the window holds the prompt but not the reply asked for with
			// it: DeepSeek counts max_tokens in its 1M window, and a client
			// asking its full 384K for a 700K conversation (max_completion_
			// tokens, passed as max_tokens since #2355) was refused as too
			// long, where every other member of its group answered
			// (molvqingtai on Discord). The same one is asked again for what
			// the window has left, as the vendor counted it
			if left := replyLeft(failwords.Of(hw.errBody())); left >= leastReplyLeft {
				if _, ok := withReplyCap(from, attemptBody, left); ok {
					roomFor, roomCap = c.who()+"|"+c.model, left
					try.Fail = failRoom
					s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
					i--
					continue
				}
			}
		}
		if hw.failed() && hw.refused {
			refusals++
			// the member's filter refused beside its thinking: its
			// reasoning is held again (holdsThinking, #4512)
			s.thoughtRefused(c)
			if !refusalAsksAgain(refusals) {
				// asked as many times as Settings' RefusalRetries lets a
				// refusal be: nobody else is, and the agent has it now
				cands = cands[:i+1]
				last = true
			} else if last && len(strictLeft) > 0 && hw.mayAskAgain() {
				// the last of a strict conversation's own refused it: the
				// others Strict left out are asked, as a group's members
				// or a provider's accounts are for any other conversation.
				// The one that answers keeps the conversation, whose
				// words this one refuses. Not a Claude subscription's
				// other accounts for a big conversation (tooBigToRetell)
				left := strictLeft
				if _, big := tooBigToRetell(from, body); big && c.claudeAccount() {
					left = otherThanClaudeAccounts(left)
				}
				cands, strictLeft = append(slices.Clip(cands), left...), nil
				last = i == len(cands)-1
			} else if noRetell {
				// another Claude subscription account is a new Claude Code
				// told the whole conversation, a cache written again on that
				// account, for a refusal about the request's content that it
				// most likely gives too: a 900K conversation refused cost a
				// Pro account most of its 5 hours (Aisiverto on X). Other
				// members are still asked
				cands = append(cands[:i+1], otherThanClaudeAccounts(cands[i+1:])...)
				last = i == len(cands)-1
				log.Printf("claude: %s refused a conversation of ~%dK tokens; the subscription's other accounts aren't told it again", c.label(), retell/1000)
			}
		}
		if !last && hw.failed() && hw.refused {
			// another account or model may answer what this one refused;
			// this one isn't set aside, as nothing is wrong with it, and
			// what the refusal cost is logged on its own
			try.Fail = failRefused
			s.trace.update(tr, func(t *Route) {
				t.Tries[len(t.Tries)-1] = try
				if call.To != "" {
					t.Usage = append(t.Usage, routeUsage(call.Provider, c.model, providerKeyID, call.Usage, try.Tier, try.TierServed)...)
				}
			})
			skipped = append(skipped, c.label()+": "+call.Error)
			matesFirst(cands[i+1:], c)
			if call.To != "" {
				rec := usage.Record{RouteID: tr.ID, Time: began, Agent: call.Agent, Via: call.Via, Provider: call.Provider, Host: where, Model: c.model,
					ProviderKeyID: providerKeyID, ProviderKeyName: providerKeyName, ProviderAccount: providerAccount,
					Requested: call.Model, Served: call.Usage.Served, Wire: wentAs, Upstream: call.Usage.Upstream,
					Input: call.Usage.Billed().Input, Output: call.Usage.Billed().Output, CacheRead: call.Usage.Billed().CacheRead,
					CacheWrite: call.Usage.Billed().CacheWrite, CacheWrite1h: call.Usage.Billed().CacheWrite1h, CacheUnknown: call.Usage.Billed().CacheNotCounted(), Reasoning: call.Usage.Billed().Reasoning, Credits: call.Usage.Credits, Effort: wentAt, Millis: try.Millis, Status: call.Status,
					TierAsked: tierAsked, TierSent: wentTier, TierServed: call.Usage.Tier,
					TTFT: try.TTFT, FirstText: try.FirstText, FirstReasoning: try.FirstReasoning, ReasoningHidden: try.ReasoningHidden, Flow: try.Flow, Session: sessionOf(r.Header), NativeSession: nativeSessionOf(r.Header), Kind: call.Kind,
					RequestID: call.Usage.RequestID, Endpoint: endpointOf(r, from, call.To, c.p, c.model), Archive: call.archiveName(), HandedOn: true}
				failedWith(&rec, call.Status, call.Error, call.Usage.ErrType)
				// what this account answered is its refusal, the reply
				// captured so far being no one's yet
				refusal := &Call{RequestBody: call.RequestBody, RequestTruncated: call.RequestTruncated, ResponseBody: string(hw.errBody()), maskIn: call.maskIn}
				if call.wholeIn != nil {
					refusal.wholeIn, refusal.wholeOut = call.wholeIn, hw.errBody()
				}
				withBodies(&rec, refusal)
				appendAdvised(r, rec, call.Usage)
			}
			failedRow = nil // its row is written
			continue
		}
		if !last && hw.failed() && hw.turnedAway {
			// another member may answer what this account was turned away
			// from, and this one isn't set aside: Antigravity refused the
			// request, whatever quota the account has left, so nothing is
			// wrong with it and no usage is asked again (#666). Its own
			// mates are asked last, not first: they carry the same system
			// prompt, so each is turned away just the same before the group
			// reaches a member that answers. It is told as the agent's prompt
			// turned away, as WorkBuddy's is, not a quota (#1425); and if
			// nobody after it answers but with a quota of its own, that is
			// what the agent is told, at a status it doesn't retry
			if other == nil {
				other = &Try{Status: antigravity.TurnedAwayStatus, Error: call.Error, errType: antigravity.TurnedAwayErrType}
			}
			try.Fail = failPrompt
			s.trace.update(tr, func(t *Route) {
				t.Tries[len(t.Tries)-1] = try
				if call.To != "" {
					t.Usage = append(t.Usage, routeUsage(call.Provider, c.model, providerKeyID, call.Usage, try.Tier, try.TierServed)...)
				}
			})
			skipped = append(skipped, c.label()+": "+call.Error)
			matesLast(cands[i+1:], c)
			if call.To != "" {
				rec := usage.Record{RouteID: tr.ID, Time: began, Agent: call.Agent, Via: call.Via, Provider: call.Provider, Host: where, Model: c.model,
					ProviderKeyID: providerKeyID, ProviderKeyName: providerKeyName, ProviderAccount: providerAccount,
					Requested: call.Model, Served: call.Usage.Served, Wire: wentAs,
					Input: call.Usage.Billed().Input, Output: call.Usage.Billed().Output, CacheRead: call.Usage.Billed().CacheRead,
					CacheWrite: call.Usage.Billed().CacheWrite, CacheWrite1h: call.Usage.Billed().CacheWrite1h, CacheUnknown: call.Usage.Billed().CacheNotCounted(), Reasoning: call.Usage.Billed().Reasoning, Credits: call.Usage.Credits, Effort: wentAt, Millis: try.Millis, Status: call.Status,
					TierAsked: tierAsked, TierSent: wentTier, TierServed: call.Usage.Tier,
					TTFT: try.TTFT, FirstText: try.FirstText, FirstReasoning: try.FirstReasoning, ReasoningHidden: try.ReasoningHidden, Flow: try.Flow, Session: sessionOf(r.Header), NativeSession: nativeSessionOf(r.Header), Kind: call.Kind,
					RequestID: call.Usage.RequestID, Endpoint: endpointOf(r, from, call.To, c.p, c.model), Archive: call.archiveName(), HandedOn: true}
				failedWith(&rec, call.Status, call.Error, call.Usage.ErrType)
				// what this account answered is its refusal, the reply
				// captured so far being no one's yet
				refusal := &Call{RequestBody: call.RequestBody, RequestTruncated: call.RequestTruncated, ResponseBody: string(hw.errBody()), maskIn: call.maskIn}
				if call.wholeIn != nil {
					refusal.wholeIn, refusal.wholeOut = call.wholeIn, hw.errBody()
				}
				withBodies(&rec, refusal)
				appendAdvised(r, rec, call.Usage)
			}
			failedRow = nil // its row is written
			continue
		}
		if !last && hw.failed() && promptRefused(hw.code(), hw.errBody()) {
			// WorkBuddy's "Illegal API invocation from an unapproved
			// channel": its security policy turns away the agent's system
			// prompt (Claude Code's own, #182), whichever account and
			// reasoning level it is asked at (Discord, lemon: both WorkBuddy
			// AI accounts rested over an agent's chat, for every agent).
			// Nothing is wrong with the account, so it doesn't rest; its
			// mates, carrying the same prompt, are asked last
			if other == nil {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			try.Fail = failPrompt
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			matesLast(cands[i+1:], c)
			continue
		}
		if c.p.Account != nil && !hw.passing && hw.code() >= 400 && hw.code() < 500 && modelTakes(c, sent) {
			if takes, ok := effortRefused(hw.errBody(), sent); ok {
				// the account's plan doesn't take the level, which the
				// model has (#520: a Free ChatGPT account, gpt-6-luna at
				// high): another account is asked, and this one doesn't
				// rest, as it serves the model at other levels
				noteEffortRefused(c, sent, takes)
				try.Fail = failEffort
				s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
				skipped = append(skipped, c.label()+": "+call.Error)
				if !last {
					matesFirst(cands[i+1:], c)
					continue
				}
				call.Status, call.Error = http.StatusBadRequest, effortError(c, sent, takes, call.Error)
				failTo(w, kept, from, call.Status, call.Error)
				break
			}
		}
		if !last && !hw.passing && !hw.refused && (hw.code() == http.StatusRequestEntityTooLarge || overflowed(hw.code(), hw.errBody())) {
			// too long for this member's model, and as long on every
			// account of it, but another member — another model, or this
			// one at another vendor — may hold it (#700: the overflow went
			// to Kimi Code, which took 0.85 of the request for the model's
			// window, where the next member would have answered). Only
			// those not known to be too small are left to ask; none, and
			// the agent is told, to compact. A byte cap (413) also belongs
			// to this member: another vendor may take the same body. It
			// doesn't say the request exceeds another model's window, so
			// no token estimate filters those members. Nobody rests.
			tokens := 0
			if hw.code() != http.StatusRequestEntityTooLarge {
				if req, err := parse(from, attemptBody); err == nil {
					tokens = estimate(req)
				}
			}
			if left := withRoom(cands[i+1:], c, tokens); len(left) > 0 {
				if other == nil {
					other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
				}
				try.Fail = failOverflow
				if hw.code() == http.StatusRequestEntityTooLarge {
					try.Fail = failOther
				} else {
					// the conversation is remembered what this model
					// refused as too long, to ask it last next time
					// (#3453); a byte cap (413 above) isn't the
					// conversation too long for the model, and isn't one
					noteOverflow(stuck, c, len(body))
				}
				s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
				skipped = append(skipped, c.label()+": "+call.Error)
				cands = append(cands[:i+1:i+1], left...)
				continue
			}
		}
		if !hw.passing && badRequest(hw.code()) && hw.mayAskAgain() && picture.ZhipuRefusal.Match(failwords.Of(hw.errBody())) {
			if b := picture.WebPAsJPEG(from, attemptBody); !bytes.Equal(b, attemptBody) {
				// GLM can't read a webp picture (Claude Desktop's browser
				// screenshot, #4732), and the session's history carries it,
				// so every turn was refused again: written here as a JPEG,
				// which it takes, and this member asked once more — from
				// then on written before the request leaves (picture.WebPRefused).
				// A picture gone as an URL is none's to write: the member
				// falls through, and the next is asked (shapeRefused)
				s.markUnfit(c.p.ID, picture.WebPRefused, from)
				try.Fail = failShape
				s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
				i--
				continue
			}
		}
		if !last && (hw.failed() && shapeRefused(hw.code(), hw.errBody()) || !hw.passing && pluginShapeRefused(hw.code(), hw.header)) {
			// a request this vendor's API can't read (xAI's 422 over an
			// input item it doesn't know, #350) another's may: the next is
			// asked once, as each is, and this one doesn't rest. A plugin
			// saying so of its own refusal (pluginShapeRefused: agy-tui's
			// 400 over what agy can't be given, mayne_wong on X) is one
			if other == nil {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			try.Fail = failShape
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			continue
		}
		if !last && !hw.passing && !hw.refused && imageRefused(hw.code(), hw.errBody()) && picture.HasImage(from, attemptBody) {
			// the model can't take the image it was sent, and nothing
			// describes it (else it was asked again above): a 400 over
			// the image, not the request, so the next candidate, which may
			// see, is asked, and this one doesn't rest (it isn't retryable).
			// CatPaw's text-only prompt refused a Codex screenshot, and the
			// group ended there (aaron0x10 on X). Its other accounts hold
			// the same model and aren't sent it; refuseSight keeps it from
			// the next turn's new images (#756's pick)
			if other == nil {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			try.Fail = failSight
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			cands = append(cands[:i+1:i+1], notMates(cands[i+1:], c)...)
			busyNow = slices.DeleteFunc(busyNow, func(b busyTry) bool { return b.c.p.ID == c.p.ID && b.c.model == c.model })
			if i < len(cands)-1 {
				continue
			}
			last = true
		}
		if !last && hw.failed() && failure(hw.code(), hw.errBody()) == failProxy {
			// the proxy didn't take the connection: the request never got
			// to the vendor, so this one doesn't rest, and a member that
			// goes another way (or the proxy back up) may still answer (#381)
			if other == nil {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			try.Fail = failProxy
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			continue
		}
		if !last && hw.failed() && s.offlineFailure(c, hw.code(), hw.errBody()) {
			// this computer has no network (usrname1833 on Discord): the
			// request never reached the vendor, so this one doesn't rest,
			// and is asked first again once the network is back
			if other == nil {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			try.Fail = failOffline
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			continue
		}
		if !last && hw.failed() && lanUnreached(c, hw.code(), hw.errBody()) {
			// a Remote magpie on a LAN took no connection: the network's
			// doing, not its own, so it doesn't rest; it is passed over
			// while it can't be reached (lan_reach.go)
			if other == nil {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			continue
		}
		// the account's sign-in is gone, refused by Anthropic or not had
		// by Claude Code: neither a pause nor a rest brings it back
		signInLost := hw.failed() && failureOf(c, hw.code(), hw.errBody()) == failAuth
		if !last && signInLost {
			// no rest is told; it is passed over until it is signed in
			// again (provider/claude_auth.go), and the next one is asked
			if other == nil {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			try.Fail = failAuth
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			continue
		}
		// the ChatGPT backend's 502 "response protection is unavailable"
		// (vs on Discord): the same history fails the same on every one
		// of its accounts and models, so none of them is asked it again,
		// nor this one after a moment, and nobody rests — 62 compactions
		// had cost 616 tries, and the accounts their allowances. Another
		// vendor left in the group is asked, once
		protected := !hw.passing && !hw.refused && protectionRefused(hw.code(), hw.errBody())
		// Command Code's Zero Data Retention setting refused the model
		// (plugins #246): every account of the provider is sent the same
		// header, so none of them is asked the model again, and nobody
		// rests — it answers as soon as the switch is off. Another member,
		// its other models among them, is asked
		zdr := !hw.passing && !hw.refused && hw.code() >= 400 && hw.header.Get(zdrHeader) != ""
		// no room on this computer for another Claude Code process
		// (#2956): no account's fault, and each Claude account would wait
		// for the same room, so none rests, none is asked next, nor this
		// one again after a moment. Another provider left is asked
		noRoom := hw.failed() && claude.NoRoom(hw.code(), hw.errBody())
		if protected || zdr || noRoom {
			if other == nil {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			try.Fail = failOther
			left := elsewhere(cands[i+1:], c)
			if zdr {
				left = notMates(cands[i+1:], c)
			}
			if len(left) > 0 {
				if !noRoom {
					try.Fail = failShape
				}
				s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
				skipped = append(skipped, c.label()+": "+call.Error)
				cands = append(cands[:i+1:i+1], left...)
				continue
			}
			cands = cands[:i+1]
			last = true
		}
		// nor is it asked again after a moment
		protected = protected || zdr || noRoom
		if !hw.passing && !hw.refused && hw.failed() && regionRefused(hw.code(), failwords.Of(hw.errBody())) {
			// the vendor refused the model for where the request came from
			// (regionWords). Once, it may be the edge a kept-alive
			// connection reached: the next account, or this one again, is
			// asked on a new connection (regionFresh) and may answer
			// (#5182, ggdayup: answered 12s on). Refused again, it is the
			// place: Google serves some models to no request from it
			// (taoxiaoxin: gemini-3.8-flash refused, Claude models on the
			// same account answered), so none of the provider's other
			// accounts is asked that model, nor this one again. Nobody
			// rests (restAfterMarked); another provider or model left is
			// asked, and the agent is told why (regionNote)
			regionAsked[c.p.ID+"\x00"+c.model]++
			if regionAsked[c.p.ID+"\x00"+c.model] > 1 {
				cands = append(cands[:i+1:i+1], notMates(cands[i+1:], c)...)
				busyNow = slices.DeleteFunc(busyNow, func(b busyTry) bool { return b.c.p.ID == c.p.ID && b.c.model == c.model })
				last = i == len(cands)-1
				protected = true
			}
		}
		if !hw.passing && !hw.refused && hw.failed() && unreached(c, hw.code(), hw.errBody()) {
			// the account's request got no reply, its connection to the
			// vendor's host broken or never made (unreached.go): the way
			// there failed, not the account, and nobody rests
			// (restAfterMarked). The same one is asked again after a
			// moment, on a new connection, keeping the conversation where
			// it was, as often as the last one left is (lastRetries);
			// failing so each time, the subscription's other accounts that
			// go the same way aren't asked it (Conan on Discord: one conversation went
			// across six ChatGPT accounts on EOF, each rested in turn).
			// Another member that goes another way still is; none left,
			// the agent is told
			route := wayOf(c)
			unreachedAsked[route]++
			// (none on a provider set never to be asked again in place,
			// provider.RetryInPlaceOff)
			if unreachedAsked[route] <= lastRetries && !c.p.RetryInPlaceOff && hw.mayAskAgain() {
				if other == nil {
					other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
				}
				// and not asked once more as the conversation's own
				// (keptAgain)
				keptAsked = true
				try.Fail = failUnreached
				s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
				skipped = append(skipped, c.label()+": "+call.Error)
				select {
				case <-time.After(retryPause):
				case <-r.Context().Done():
				}
				i--
				continue
			}
			cands = append(cands[:i+1:i+1], offRoute(cands[i+1:], route)...)
			busyNow = offRouteBusy(busyNow, route)
			small, smallW = offRouteWeighed(small, smallW, route)
			last = i == len(cands)-1
			protected = true
		}
		if !hw.passing && !hw.refused && hw.failed() && riskRefused(c, hw.code(), hw.header, hw.errBody()) {
			// the vendor's risk control restricted the account (WorkBuddy's
			// 403 11140, ZCode's 3012): its risk control reads the same
			// request on whichever account it comes from, so none of the
			// provider's other accounts is sent it, now or in a later
			// round of this request (_teamtaylor_ on Discord: one request
			// sent on from account to account got each restricted in
			// turn, until its tries ran out). It rests as restricted;
			// another provider left is asked, else the agent is told
			cands = append(cands[:i+1:i+1], elsewhere(cands[i+1:], c)...)
			busyNow = slices.DeleteFunc(busyNow, func(b busyTry) bool { return b.c.p.ID == c.p.ID })
			small, smallW = elsewhereWeighed(small, smallW, c)
			last = i == len(cands)-1
		}
		if !hw.passing && !hw.refused && hw.failed() && imageSizeLimitRefused(hw.code(), hw.errBody()) {
			// the image is over this model's size cap (#7870): the
			// provider's other accounts hold the same cap for that model,
			// so none of them is sent it; another member is asked, and
			// nobody rests (restAfterMarked)
			cands = append(cands[:i+1:i+1], notMates(cands[i+1:], c)...)
			busyNow = slices.DeleteFunc(busyNow, func(b busyTry) bool { return b.c.p.ID == c.p.ID && b.c.model == c.model })
			last = i == len(cands)-1
		}
		if wait, ok := passingFor(c, hw.code(), hw.header, hw.errBody(), planAgain); ok && !protected && !last && !hw.passing && !hw.turnedAway && hw.failed() && qwenPlanBusy(c.p, hw.code(), hw.errBody()) && !kept.tooQuiet(wait) && !kept.outlives(wait) {
			// the Qwen Token Plan turned the request away for its
			// concurrency, its quota far from used (pelikanade on X): the
			// same account is asked again after a jittered moment, a few
			// times, before the group moves on to its next member, the
			// account resting then as for a rate limit (failwords.DashScopeRate)
			try.Fail, try.Again = failRate, wait.Milliseconds()
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			planAgain++
			if pauseUntilReaddressed(r.Context(), wait, readdressedOf([]candidate{c})) {
				i--
				continue
			}
			call.Status, call.Error = canceled(r.Context())
			try.Gone = true
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			break
		}
		planAgain = 0
		if overTry && !protected && !last && spentAfter(cands[i+1:]) {
			// overloaded, and the others left are out of their
			// allowance: this one is the last that may answer, and is
			// waited for as the last one is, after its rest
			// (restOverload), not asked again at once, nor the spent ones
			// after it, whose usage limit the agent would be told
			cands, last = cands[:i+1], true
		}
		if wait, ok := passing(hw.code(), hw.header, hw.errBody(), again); ok && !c.p.RetryInPlaceOff && !protected && !last && !overTry && hw.failed() && spentAfter(cands[i+1:]) {
			// the others left are out of their allowance (Discord, waroy: a
			// Codex account run out, Grok busy a moment): this one is the
			// last that may answer, and is tried again as the last is
			try.Fail, try.Again = failureOf(c, hw.code(), hw.errBody()), wait.Milliseconds()
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			again++
			if pauseUntilReaddressed(r.Context(), wait, readdressedOf([]candidate{c})) {
				i--
				continue
			}
			call.Status, call.Error = canceled(r.Context())
			try.Gone = true
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			break
		}
		if !last && hw.failed() && (codex.Reset(hw.code(), hw.errBody()) || bodyArrivalTimeout(hw.code(), hw.errBody())) {
			// ChatGPT closed the connection before answering a large
			// request (#1628), or Command Code didn't receive its body in
			// time (#8848): it may on any account, it often passes, and
			// no account is at fault for it, so the next is asked and this
			// one doesn't rest (ylorn on Discord: acct-1 had rested for it).
			// The last one left is asked again after a moment, as for any
			// 503, before the agent is told
			if other == nil {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			try.Fail = failOther
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			continue
		}
		if !last && hw.failed() && hw.wantWhole && strings.HasPrefix(hw.failMsg, replyread.IncompleteReply) {
			// a summary the model cut short — its output limit reached —
			// is the model's doing, not the account's: the next is asked,
			// and nobody rests (#2274)
			if other == nil {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			try.Fail = failOther
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			continue
		}
		if !last && hw.failed() && strings.Contains(call.Error, replyread.Empty) {
			// said by a second account of the model, it is about the
			// request and no account: the rest of that model's accounts
			// are not asked (emptyAccounts); other providers and models
			// still are
			ek := c.p.ID + "\x00" + c.model
			if emptied[ek] == nil {
				emptied[ek] = map[string]bool{}
			}
			emptied[ek][c.who()] = true
			if len(emptied[ek]) >= emptyAccounts {
				cands = append(cands[:i+1:i+1], notMates(cands[i+1:], c)...)
				last = i == len(cands)-1
			}
		}
		if !last && hw.failed() && strings.Contains(call.Error, replyread.Empty) {
			// a reply that said nothing is a failure of the model or
			// request, not the account (#1221): the account doesn't rest,
			// and mates of the same model, likely to end empty too, are
			// asked last
			if other == nil {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			try.Fail = failOther
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			matesLast(cands[i+1:], c)
			continue
		}
		plain403 := hw.failed() && !hw.refused && plainForbidden(c, hw.code(), hw.errBody())
		// a 5xx that says nothing of why, from a provider answering other
		// requests: alike from two accounts, it is the request's too
		var words5xx string
		sameRefusal = false
		if !plain403 && hw.failed() && !hw.refused && !hw.turnedAway && plainUnavailable(c, hw.code(), hw.errBody()) && answeredLately(c.p.ID) {
			words5xx = refusalWords(hw.code(), hw.errBody())
		}
		if alike, others := forbiddenAlike(forbade, c, words5xx); (plain403 || words5xx != "") && len(alike) > 0 {
			// a mate refused this request with a plain 403 too, or the
			// same 5xx in the same words: the request is what is refused,
			// not each account (plugins#243, mycf_711's 503s). Neither
			// rests, the mate's rest taken back, and its other mates are
			// asked last, as for a prompt turned away; the last one left
			// isn't asked again after a moment, as one busy is
			sameRefusal = words5xx != ""
			for _, f := range alike {
				unforbid(f)
			}
			forbade = others // each taken back once
			try.Fail = failOther
			s.trace.update(tr, func(t *Route) {
				for _, f := range alike {
					if f.try >= 0 && f.try < len(t.Tries) {
						t.Tries[f.try].Rest = nil
					}
				}
				if !last {
					t.Tries[len(t.Tries)-1] = try
				}
			})
			if !last {
				if other == nil {
					other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
				}
				skipped = append(skipped, c.label()+": "+call.Error)
				matesLast(cands[i+1:], c)
				continue
			}
		}
		if hw.failed() && !hw.passing && !hw.turnedAway && !hw.refused && !creditsAsked[c.rest] && creditsAgain(c, hw.code(), hw.errBody()) {
			// a Codex account that holds credits, refused as out of its
			// allowance: ChatGPT may turn away the turn that uses the
			// window up before it spends the credits, and answers the
			// next on them (Zhenzhen on Discord: the running session
			// ended "usage exhausted" while a new one answered). It is
			// asked again at once, once a request, rather than the turn
			// moved off it or ended
			creditsAsked[c.rest] = true
			try.Fail, try.Credits = failQuota, true
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error+" (asked again, to spend its credits)")
			i--
			continue
		}
		if hw.failed() && !hw.passing && len(unlisted) > 0 && unservedTry(c, hw.code(), hw.errBody()) {
			unservedBy[c.p.ID+"/"+c.model] = true
		}
		if key := c.p.ID + "/" + c.model; unservedBy[key] && hw.failed() && !hw.passing && !hw.turnedAway && !hw.refused && !outgrew &&
			!slices.ContainsFunc(cands[i+1:], func(x candidate) bool { return x.p.ID+"/"+x.model == key }) {
			// every account of the subscription that lists the model has
			// been asked, and one refused it as a model it doesn't serve:
			// its accounts whose own list lacks it are asked next, before
			// any other member, as a list fetched before the account was
			// given the model is stale (01huadalang on Discord: Gemini 4
			// on one Antigravity account of several), rather than the
			// agent told the first one's error. The one that refused
			// rests, for that model alone
			var next []candidate
			var nextW []Weighed
			next, nextW, unlisted, unlistedW = unlistedNext(unlisted, unlistedW, key)
			if len(next) > 0 && last {
				if f := failure(hw.code(), hw.errBody()); other == nil && f != failQuota && f != failCredit {
					other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
				}
				rest := restAfterTry()
				try.Fail, try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
				s.trace.update(tr, func(t *Route) {
					t.Tries[len(t.Tries)-1] = try
					t.Order, t.Left = askUnlisted(t.Order, t.Left, c, nextW)
				})
				skipped = append(skipped, c.label()+": "+call.Error)
				cands = append(cands[:len(cands):len(cands)], next...)
				continue
			}
			if len(next) > 0 {
				// the rest of the order after them; this try is rested below
				cands = slices.Concat(cands[:i+1], next, cands[i+1:])
				s.trace.update(tr, func(t *Route) { t.Order, t.Left = askUnlisted(t.Order, t.Left, c, nextW) })
			}
		}
		if !last && hw.failed() && (strings.Contains(call.Error, replyread.FinishFailed) || strings.Contains(call.Error, replyread.EmptyCompleted)) {
			// a 200 stream the vendor ended with finish_reason "error"
			// (#2471), or with a response.completed that carried nothing
			// and counted no token (also #2471): the turn failed, as the
			// words say, but the account is at fault no more than one
			// whose reply said nothing (#1221) or was cut short by its
			// output limit (#2274): the next is asked, and nobody rests
			if other == nil {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			try.Fail = failOther
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			continue
		}
		if !last && hw.failed() && failure(hw.code(), hw.errBody()) == failCut {
			// a plugin ended the turn on purpose, its upstream's stream
			// having died mid-call (plugins#38: "the gateway can retry or
			// fail over"). Nobody rests: the parser reads the same but the
			// cut doesn't come again, so the same one is asked again once,
			// then the next member as any failure's is (#2873)
			try.Fail = failCut
			if other == nil {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			if cuts < cutReasks {
				cuts++
				select {
				case <-time.After(retryPause):
				case <-r.Context().Done():
				}
				i--
			}
			continue
		}
		if wait, ok := keptAgain(aff, c, hw, keptAsked); ok && !last && !overSpent && !kept.tooQuiet(wait) {
			// the one the conversation is kept on, for what its vendor
			// cached of it, failed a way that passes — overloaded, a 5xx,
			// timed out, not a rate limit, quota or sign-in: it is asked
			// once more after a moment, without resting, before the
			// conversation moves and the next one is sent it all uncached
			// (jiabubu on Discord: a channel that errs once and is back a
			// moment later had the conversation moved off it at once)
			keptAsked = true
			try.Fail, try.Again = failureOf(c, hw.code(), hw.errBody()), wait.Milliseconds()
			try.Kept = true
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			select {
			case <-time.After(wait):
				i--
				continue
			case <-r.Context().Done():
				call.Status, call.Error = canceled(r.Context())
				try.Gone = true
				s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			}
			break
		}
		if !last && hw.failed() {
			if f := failure(hw.code(), hw.errBody()); other == nil && f != failQuota && f != failCredit {
				other = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
			}
			var rest Rest
			if hw.modelState {
				// WorkBuddy's 400 11133, its code gone from the body
				// told in the agent's shape: nobody rests (failwords.WorkBuddyModelState)
				rest = modelMoment(failureOf(c, hw.code(), hw.errBody()), hw.code(), time.Now())
			} else {
				rest = restAfterTry()
			}
			try.Fail, try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
			at := -1
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1], at = try, len(t.Tries)-1 })
			if plain403 || words5xx != "" {
				forbade = append(forbade, forbidden{c: c, rest: rest, try: at, words: words5xx})
			}
			skipped = append(skipped, c.label()+": "+call.Error)
			if waitsOf(c.patience, patienceFallback) > 0 && !hw.turnedAway && busyFor(c, hw.code(), hw.errBody()) && !routedThere(hw.header) && !overSpent {
				busyNow = noteBusy(busyNow, c, hw.header)
			}
			continue
		}
		// (a plain provider's: not ChatGPT's reset of a large request,
		// which Codex is told at its 503 with what may help, as Codex's
		// own one-account relay leaves it, codexBusy)
		// The last one left out of its allowance, after a member before it
		// failed in a way that passes, has those asked again as well, and
		// rests as they did: the relay's moment of 503 had the agent told
		// it, or the last one's 429, while the relay would answer a moment
		// on (dbydd on Discord: an in-order group of sub2api relays, a
		// Codex account out of its quota last). One already resting out of
		// its allowance, asked only as the one back soonest, isn't: the
		// members before it were asked again as the last that may answer
		// (spentAfter) and the agent is told theirs
		lastSpent := last && isGroup && len(busyNow) > 0 && !held && !spentBeforeTry && !hw.passing && hw.failed() && !busyFor(c, hw.code(), hw.errBody()) &&
			slices.Contains([]string{failQuota, failCredit}, failure(hw.code(), hw.errBody()))
		if _, same := passingFor(c, hw.code(), hw.header, hw.errBody(), again); last && patience > 0 && !protected && !sameRefusal && !signInLost && !hw.turnedAway && !hw.refused && hw.failed() && (busyFor(c, hw.code(), hw.errBody()) && (!routedThere(hw.header) || len(busyNow) > 0) || lastSpent) &&
			(isGroup || !codex.Reset(hw.code(), hw.errBody())) &&
			(len(busyNow) > 0 || waitsOf(c.patience, patienceFallback) > 0 && (!same || overTry)) {
			// every member has failed, each in a way that passes — busy,
			// overloaded, rate limited for a moment — with nothing of a
			// reply sent: after a pause, longer each round and no shorter
			// than a Retry-After, those back by then are asked again in
			// turn, while each member's Patience for the request lasts
			// (#1418: Codex's turn ended on server_is_overloaded, to be
			// told "continue" by hand; #2410: a nested group's own).
			// Another member busy too, this one isn't asked again alone
			// first, as the last one left is: they take turns. The
			// patience is counted from the first time every member had
			// failed, when the agent would have had the error
			if waitFrom.IsZero() {
				waitFrom = time.Now()
			}
			if overTry && !held && try.Rest == nil {
				// overloaded, the last one left too: it rests, for the
				// round to wait it out (noteBusy) and the agent's retries
				// to be answered from it (overloadHeld)
				rest := restAfterTry()
				try.Fail, try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
				s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			}
			if waitsOf(c.patience, patienceFallback) > 0 && !lastSpent && !routedThere(hw.header) && !overSpent {
				// (another magpie's routed answer isn't asked again:
				// its own patience had its turn, routedThere)
				busyNow = noteBusy(busyNow, c, hw.header)
			}
			// nor once Codex would hang up in the pause, for want of an
			// event (agentQuietMost): it has the error instead
			memberWait := waitsOf(c.patience, patienceFallback)
			if memberWait == 0 {
				memberWait = patience
			}
			if next, wait, ok := replan(busyNow, rounds, waitFrom, patienceFallback); ok && !kept.tooQuiet(wait) && !kept.outlives(wait) {
				try.Fail, try.Again = failureOf(c, hw.code(), hw.errBody()), wait.Milliseconds()
				if lastSpent {
					rest := restAfterTry()
					try.Fail, try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
				}
				if isGroup {
					// a plain provider's is told as the last one left
					// asked again: it has no members taking turns
					try.Replan, try.Patience = len(next), int(memberWait/time.Second)
				}
				s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
				skipped = append(skipped, c.label()+": "+call.Error)
				rounds, busyNow = rounds+1, carriedOver(busyNow, next)
				if pauseAlive(r.Context(), w, kept, streams, start, wait, readdressedOf(next)) {
					cands = append(cands[:i+1:i+1], next...)
					continue
				}
				call.Status, call.Error = canceled(r.Context())
				try.Gone = true
				s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
				break
			}
		}
		if wait, ok := passingFor(c, hw.code(), hw.header, hw.errBody(), again); ok && !protected && !sameRefusal && !signInLost && !hw.turnedAway && !overTry && hw.failed() && waitFrom.IsZero() && !kept.tooQuiet(wait) && !kept.outlives(wait) {
			// nobody else is left: the same one again, after a moment (not
			// what Antigravity turned away: it turns it away again; nor
			// once the group's patience is spent; nor an account whose
			// sign-in is gone: a 502 of Claude Code's "Not logged in" was
			// asked six times in a minute, gakiclin1 on X)
			try.Fail, try.Again = failureOf(c, hw.code(), hw.errBody()), wait.Milliseconds()
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			skipped = append(skipped, c.label()+": "+call.Error)
			again++
			if pauseUntilReaddressed(r.Context(), wait, readdressedOf([]candidate{c})) {
				i--
				continue
			}
			call.Status, call.Error = canceled(r.Context())
			try.Gone = true
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			break
		}
		// (not for one account pinned: the others weren't asked)
		if !autoReset && pin == "" && last && other == nil && hw.failed() && !hw.passing && !hw.turnedAway && failure(hw.code(), hw.errBody()) == failQuota {
			// everyone is out of their allowance: a Codex or Claude account
			// the user lets spend its resets by itself, its week used up,
			// spends one and is asked again
			autoReset = true
			if pick, out, ok := s.autoReset(r.Context(), all, c, pl.held); ok {
				try.Fail = failQuota
				try.Reset = &AutoReset{Who: pick.p.Account.User, Text: out.Text(), Agent: pick.p.Account.Agent}
				s.trace.update(tr, func(t *Route) {
					t.Tries[len(t.Tries)-1] = try
					t.Order, t.Left = unhold(t.Order, t.Left, pick)
				})
				skipped = append(skipped, c.label()+": "+call.Error, pick.label()+": used one of its resets by itself ("+out.Text()+")")
				cands = append(cands[:len(cands):len(cands)], pick)
				continue
			}
		}
		// the body is read for why last, once the try is known to have
		// failed: a reply held whole that passed is the whole reply, and
		// failure over a 24MB one held its client past its timeout
		if last && len(small) > 0 && pin == "" && (other == nil || upstreamDown(other.Status, []byte(other.Error))) && hw.failed() && !hw.passing && !hw.turnedAway && !hw.refused && !outgrew &&
			(try.Fail == failQuota || try.Fail == failCredit ||
				slices.Contains([]string{failQuota, failCredit}, failure(hw.code(), hw.errBody())) ||
				upstreamDown(hw.code(), hw.errBody())) {
			// every one with room is out of its allowance, or its upstream
			// failed the request before any of it went (a 503, #7367):
			// those roomy left out as too small for the request are asked
			// after all, those not resting, for the agent to be told to
			// compact rather than to wait for an allowance hours away (Kai
			// on Discord: Claude's two accounts spent, its Fallback a
			// Codex model of 272K), or to end the turn on the upstream's
			// error with the narrower member never asked (sunburst89757:
			// an ordered group's wide member answered 503, the request
			// fit no other member, and the 8k fallback never received it).
			// The first failure stays the trace's first try, the cause.
			// This one rests, as one before the last does
			var next []candidate
			var nextW []Weighed
			for k, x := range small {
				if _, resting := restingOf(x); resting {
					continue
				}
				next = append(next, x)
				if len(smallW) == len(small) {
					w := smallW[k]
					w.Window = 0 // asked after all: weighed, not left out
					nextW = append(nextW, w)
				}
			}
			small = nil
			if len(next) > 0 {
				resort = other
				if resort == nil {
					resort = &Try{Status: call.Status, Error: call.Error, errType: call.Usage.ErrType}
				}
				rest := restAfterTry()
				try.Fail, try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
				s.trace.update(tr, func(t *Route) {
					t.Tries[len(t.Tries)-1] = try
					t.Order = append(slices.Clip(t.Order), nextW...)
					t.Left = slices.DeleteFunc(slices.Clone(t.Left), func(l Weighed) bool {
						return l.Window > 0 && slices.ContainsFunc(nextW, func(w Weighed) bool { return w.ID == l.ID && w.Model == l.Model })
					})
				})
				skipped = append(skipped, c.label()+": "+call.Error)
				cands = append(cands[:len(cands):len(cands)], next...)
				continue
			}
		}
		if last && !held && !hw.passing && hw.failed() && quotaStatus(hw.code()) && (c.p.Account == nil || !hw.turnedAway && try.Fail != failPrompt) && (try.Fail == failQuota || try.Fail == failCredit || failure(hw.code(), hw.errBody()) == failQuota || failure(hw.code(), hw.errBody()) == failCredit) {
			// the last key left is out of its allowance: it rests as the
			// ones before it did, for the next request to be answered
			// from the rests until the first of them is back (#1772). An
			// account too: not resting, it stayed the one a relay's moment
			// of failure went on to, and its 429 the agent's, request
			// after request, while the relay before it would answer
			// (dbydd on Discord), once its own refusal is read as out of
			// quota or credit (not Antigravity's 429 to a prompt).
			// quotaHeld still holds keys alone, and autoReset lifts the
			// rest of an account it spends a reset of
			rest := restAfterTry()
			try.Fail, try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
		} else if last && !held && !hw.passing && hw.failed() && hw.code() == http.StatusTooManyRequests && !hw.turnedAway && try.Fail != failPrompt && failure(hw.code(), hw.errBody()) == failRate && vendorSaidWhen(hw.header, hw.errBody()) {
			// the last one left is rate limited till a time its vendor
			// named: it rests till then too, for the agent's retries to be
			// answered from the rest (timedHeld) rather than sent on to
			// the vendor, which flags an account asked so (hsjzg58958 on
			// X). A 429 naming no time rests nobody, as before: a relay's
			// moment of saturation is asked again
			rest := restAfterTry()
			try.Fail, try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
		} else if last && !held && !hw.passing && overTry && try.Rest == nil {
			// the last one left is overloaded, with no patience to wait it
			// out: it rests all the same (restOverload), for the agent's
			// retries to be answered from the rest (overloadHeld) rather
			// than sent on to the vendor (希莉綾 on Discord)
			rest := restAfterTry()
			try.Fail, try.Rest = restFail(rest, hw.code(), hw.errBody()), &rest
		}
		if !hw.passing && !held && overTry && hw.header.Get("Retry-After") == "" {
			// the vendor said nothing of when: the agent is told when
			// magpie asks again, the first of those resting back
			if back, ok := soonestBack(cands[:i+1]); ok {
				if wait := time.Until(back); wait > 0 {
					w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
				}
			}
		}
		if !hw.passing && hw.code() == http.StatusTooManyRequests && hw.header.Get("Retry-After") == "" {
			// the vendor said nothing of when: the agent is told when
			// magpie asks again, the first of those it rested back
			if heldBack.IsZero() {
				heldBack, _ = soonestBack(cands[:i+1])
			}
			if wait := time.Until(heldBack); wait > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
			}
		}
		if hw.refused && !hw.passing && from == provider.Anthropic && hw.handBack() {
			// nobody is left, and the agent speaks Anthropic's Messages:
			// it has the refusal as the vendor said it, stop_reason
			// "refusal" and its stop_details, which Claude Code answers by
			// asking its own fallback model (DD on Discord), where a 400
			// is only an error to it
		} else if hw.refused && !hw.passing {
			// nobody is left: the agent is told it was refused, as a
			// request it shouldn't send again as it is, not handed an empty
			// reply it would ask again for, paying for each
			// told with the vendor's own words first (refusalTold)
			failTo(w, kept, from, replyread.RefusedStatus, refusalTold(c.p, c.model, hw.status, call.Usage.RequestID, hw.failMsg, c.p.IsPlugin()))
		} else if hw.turnedAway && hw.failed() {
			// nobody is left to answer what Antigravity turned away: the
			// agent is told why, at a status it doesn't retry, not the 429
			// it would ask again for ten times over, each turned away the
			// same (#1425). The account isn't at fault, and doesn't rest
			call.Status = antigravity.TurnedAwayStatus
			failTo(w, kept, from, call.Status, call.Error)
		} else if resort != nil && !hw.passing && hw.code() >= 400 && !outgrew && hw.code() != http.StatusRequestEntityTooLarge && !overflowed(hw.code(), failwords.Of(hw.errBody())) {
			// the members left out as too small, asked as the last resort,
			// failed otherwise than as too small for the request: a shorter
			// one wouldn't be answered either, and the agent is told the
			// failure that had them asked, the cause, as it would have been
			// without them (#7367: an outage's 503, not the narrower
			// member's own 500 or 401; a spent allowance's 429, not a
			// signed-out fallback's 401 an agent takes for its own sign-in)
			try.Fail, try.Earlier = failureOf(c, hw.code(), hw.errBody()), true
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			call.Status, call.Error, call.Usage.ErrType = resort.Status, resort.Error, resort.errType
			s.trace.update(tr, func(t *Route) { t.Fail = toldFail(resort) })
			failTo(w, kept, from, call.Status, call.Error)
			break
		} else if f := failure(call.Status, []byte(call.Error)); other != nil && !hw.passing && call.Status >= 400 && (f == failQuota || f == failCredit) {
			// the last one left is out of its allowance, but one before it
			// failed otherwise: the agent is told that one's error, not
			// the allowance's — Codex, told its usage is exhausted, stops
			// taking input though another member would answer next time
			// (Discord, waroy)
			try.Fail, try.Earlier = f, true
			s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
			// and its row says that one's kind too: a 529 overload told
			// beside the last account's usage_limit_reached read as the
			// overload being the quota (蛋仔 on Discord)
			call.Status, call.Error, call.Usage.ErrType = other.Status, other.Error, other.errType
			s.trace.update(tr, func(t *Route) { t.Fail = toldFail(other) })
			failTo(w, kept, from, call.Status, call.Error)
			break
		} else if outgrew {
			// in the agent's own words for it, for it to compact
			failTo(w, kept, from, call.Status, hw.failMsg)
		} else if !hw.passing && hw.code() == http.StatusRequestEntityTooLarge {
			// No member left took the body; only now add the byte-limit hint.
			failTo(w, kept, from, call.Status, call.Error)
		} else if !hw.passing && hw.code() >= 400 && kept.compactsInStream(call.Status, call.Error) {
			// the vendor said the conversation is past the model's window:
			// Codex is told in its stream, the one place it compacts on it
			failTo(w, kept, from, call.Status, call.Error)
		} else {
			var back time.Time
			if from == provider.Anthropic && last && !pass && !hw.passing && !kept.sent && hw.status == http.StatusTooManyRequests && (held || try.Rest != nil) && len(pl.held) == 0 && len(pl.capped) == 0 {
				// Include candidates probeLeft did not ask again, as well as
				// those added to the walk later. Each must be known spent.
				back = quotaResetBack(time.Now(), all, cands)
			}
			hw.releaseWithQuotaReset(back)
			if hw.passing {
				clientResponseID = call.Usage.ResponseID
			}
		}
		if call.Status < 400 && call.Error != "" && r.Context().Err() == nil {
			// the reply had begun, its 200 sent, and broke off (#733:
			// Cursor's "Unable to reach the model provider" after some of
			// the text): not an answer. What the agent got stays as it is,
			// but the conversation isn't kept here for the agent's retry,
			// and a vendor that failed (not a reply too long, nor one its
			// filter refused) rests, so the retry goes to another member. A
			// reply the agent stopped itself is booked as before
			try.Fail = failureOf(c, failedNamed(hw.header, call.Status), []byte(call.Error))
			// a compaction a rule sent to a model of its own isn't a turn of
			// the conversation: it leaves the stick where it was when it
			// answers (below), and breaking off mid-reply forgets nothing
			// either (#776's follow-up). A conversation kept strictly
			// forgets nothing: it never moves, so the retry goes back to
			// the one it is on, its failure the agent's, as any other's
			// there is (imwhatiam123 on Discord: Stays: Strict moved a
			// session from Qoder CN to WorkBuddy AI after a reply broke
			// off, the stick gone and the retry routed as a new one)
			if (hit == nil || !hit.Compact) && aff.Why != "strict" {
				unanswered(stuck, c)
			}
			if hw.looped != "" {
				// the model looped (#1359): its account and key are not at
				// fault, and nobody rests
				try.Fail = failLoop
			} else if hw.refusedAfter {
				// the vendor's filter refused the turn it had begun, as it
				// refused one before any of it was said (#248): the account
				// is at fault no more for it, and nobody rests
				try.Fail = failRefused
			} else if named := failedNamed(hw.header, namedStatus([]byte(call.Error))); named >= 400 && named < 500 && !retryable(named, []byte(call.Error)) {
				// the error frame named a status that is the request's
				// fault, as it would be before the stream: Antigravity's
				// 400 INVALID_ARGUMENT after its thinking (zRain on
				// Discord, sse_bare.go) fails the same on every account,
				// and nobody rests, as for that 400 sent before the 200
			} else if lateRests(call.Error) {
				rest := s.restAfter(c, call.Status, hw.header, []byte(call.Error))
				try.Fail, try.Rest = restFail(rest, call.Status, []byte(call.Error)), &rest
			}
			if hw.looped == "" && !hw.refusedAfter {
				// an upstream's error frame that named its status (#4855,
				// mycf_711: wps-lingxi's "（HTTP 503）" rows read status=200)
				// is booked at it, in the Routing and Usage views, though
				// the agent's 200 went out before it
				if named := failedNamed(hw.header, namedStatus([]byte(call.Error))); named >= 400 {
					// the try too, as a held try's failure is: the last
					// one was booked 200 with its rests' 429 before it
					// (#9464)
					call.Status, try.Status = named, named
				}
			}
		} else if call.Status < 400 {
			servedCandidate(c, call.Usage.Input+call.Usage.Output+call.Usage.CacheRead+call.Usage.CacheWrite)
			// a thinking reply that went on to an answer is one more in the
			// row that trusts the member's reasoning as it comes
			// (holdsThinking, #4512); one whose filter's content_filter
			// ended it with nothing said takes the trust back (plugins #540)
			if hw.refusedAfter {
				s.thoughtRefused(c)
			} else if hw.sawThinking() && call.Usage.Output > 0 {
				s.thoughtAnswered(c)
			}
			// how fast it answered, for Speed first (speed.go)
			noteTrySpeed(c, try, call.Usage.Output, call.Usage.Reasoning, ended)
			// a compaction a rule sent to a model of its own leaves the
			// conversation, and the turn's size, where they were
			if hit == nil || !hit.Compact {
				answeredStanding(stuck, c, aff.Turn, call.Usage, standsInFor(c, plannedCs, plannedOrder), aff.Within)
				// what it answered, it holds: whatever it refused as too
				// long on the way is forgotten (#3453)
				forgetOverflow(stuck, c)
			}
			// the trigger was kept, so whoever answered sealed it: a
			// fallback whose own native compaction is off too, whose seal
			// only it can read (#2271)
			sealedBy = &c
			if hit != nil && !hit.Compact {
				ruleAnswered(ruleAt, call.Usage, coldAfter(c.p), c)
			}
			for _, at := range nestedAt {
				ruleAnswered(at, call.Usage, coldAfter(c.p), c)
			}
		} else if hw.refused {
			try.Fail = failRefused
		} else if hw.turnedAway {
			// Antigravity turned the agent's system prompt away (#666), at
			// whatever quota the account has: not a quota used up (#1425)
			try.Fail = failPrompt
		} else if promptRefused(call.Status, []byte(call.Error)) {
			try.Fail = failPrompt
		} else {
			try.Fail = failureOf(c, call.Status, []byte(call.Error))
			if heldRestricted {
				// its words may be the vendor's alone, read as
				// restricted by its code (WorkBuddy's 11140), gone here
				try.Fail = failRestricted
			}
			if s.offlineFailure(c, call.Status, []byte(call.Error)) {
				// the last one left failed for want of a network
				// (offline.go): told so, and it doesn't rest
				try.Fail = failOffline
			}
			// and one its vendor restricted (riskRefused), for the next
			// request not to be sent to it again
			// A refusal given again without asking (restrictedHeld)
			// rests nobody anew: its rest stands as it was taken, and
			// ends when it would
			// WorkBuddy's 400 11133 is the model's moment, and rests
			// nobody here either (failwords.WorkBuddyModelState)
			if !held && (try.Fail == failVerify || try.Fail == failRestricted || strictAlone) && !hw.modelState {
				// the last one left rests too, for the app to show and the
				// next requests to be held
				rest := earlyRest
				if !vendorTimed(rest) {
					rest = s.restAfter(c, call.Status, hw.header, []byte(call.Error))
				}
				try.Rest = &rest
			}
		}
		if try.Fail == failRefused {
			// the filter refused after (or beside) the try's thinking: the
			// member's reasoning is held again (holdsThinking, #4512)
			s.thoughtRefused(c)
		}
		// its provider passes errors on as they come (errors=pass): the
		// others weren't asked for that, not for the error itself, and the
		// Routing page says so (Boss_Xiaoyin on X: a Token Harbor key's
		// spent allowance read as "an error another account wouldn't fix")
		try.Passed = pass && !last && try.Fail != ""
		s.trace.update(tr, func(t *Route) { t.Tries[len(t.Tries)-1] = try })
		break
	}
	if len(skipped) > 0 {
		call.Fallback = strings.Join(skipped, "; ")
	}
	call.Millis = time.Since(start).Milliseconds()
	if !ended.IsZero() {
		call.Millis = ended.Sub(start).Milliseconds()
	}
	call.Usage.ResponseID = clientResponseID
	finishCapture()
	// a reply the vendor gave that is no use to its caller all the same —
	// a title request answered with no title (#743) — is in the Routing
	// and Usage views with why
	if check := codex.ReplyCheck(r.Context()); check != nil && call.Status < 400 && call.Error == "" && !call.ResponseTruncated {
		call.Error = check(call.ResponseBody)
	}
	replyDigest := ""
	if link != nil && isTitleKind(call.Kind) && call.Status < 400 && call.Error == "" && !call.ResponseTruncated {
		replyDigest = titleReplyDigest([]byte(call.ResponseBody), codex.ReplyTitleShape(r.Context()))
	}
	prompt, window := promptRead(), 0
	if prompt != nil && lastTried.ID != "" {
		window = windowOf(lastTried, model)
	}
	tries := 0 // the request's tries, as its route lists them
	s.trace.update(tr, func(t *Route) {
		t.Done, t.Status, t.Error, t.Millis = true, call.Status, call.Error, call.Millis
		t.CapHeld = call.CapHeld
		// the id the agent reads beside the reply, so the session that
		// keeps it can be found after the fact (dsh's replays)
		t.ResponseID = call.Usage.ResponseID
		tries = len(t.Tries) + reasked
		if t.TitleLink != nil && isTitleKind(t.Kind) && call.Status < 400 && call.Error == "" && !call.ResponseTruncated {
			link := *t.TitleLink
			link.Reply = replyDigest
			t.TitleLink = &link
		}
		if call.To != "" {
			t.Usage = append(t.Usage, routeUsage(call.Provider, model, providerKeyID, call.Usage, wentTier, call.Usage.Tier)...)
		}
		t.Tokens = call.Usage.Input + call.Usage.Output + call.Usage.CacheRead + call.Usage.CacheWrite
		t.FirstReasoning, t.ReasoningHidden = call.FirstReasoning, call.ReasoningHidden
		t.Output, t.Reasoning, t.TTFT, t.FirstText, t.Flow = call.Usage.Output, call.Usage.Reasoning, call.TTFT, call.FirstText, call.Flow
		t.Sent, t.Own, t.Retried, t.Queued = sentMs, ownMs, retriedMs, queuedMs
		t.Masking = maskingMs(r.Context(), ownMs)
		if prompt != nil {
			t.Prompt = prompt.calibrated(promptCounted(t.Usage), window)
		}
		if n := len(t.Tries); n > 0 && call.Status < 400 {
			t.Served, t.Swapped, t.Routed = t.Tries[n-1].Served, t.Tries[n-1].Swapped, t.Tries[n-1].Routed
			t.Upstream, t.Counted = t.Tries[n-1].Upstream, t.Tries[n-1].Counted
		}
		t.Archive = call.archiveName()
	})
	call.Route = tr.ID
	call.Masked = s.trace.maskedOf(tr)
	s.record(call)
	if call.To != "" {
		rec := usage.Record{RouteID: tr.ID, Time: start, Agent: call.Agent, Via: call.Via, Provider: call.Provider, Host: where, Model: model,
			ProviderKeyID: providerKeyID, ProviderKeyName: providerKeyName, ProviderAccount: providerAccount,
			Requested: call.Model, Served: call.Usage.Served, Wire: wentAs, Upstream: call.Usage.Upstream,
			Input: call.Usage.Billed().Input, Output: call.Usage.Billed().Output, CacheRead: call.Usage.Billed().CacheRead,
			CacheWrite: call.Usage.Billed().CacheWrite, CacheWrite1h: call.Usage.Billed().CacheWrite1h, CacheUnknown: call.Usage.Billed().CacheNotCounted(), Reasoning: call.Usage.Billed().Reasoning, Credits: call.Usage.Credits, Effort: wentAt, Millis: call.Millis, Status: call.Status,
			TierAsked: tierAsked, TierSent: wentTier, TierServed: call.Usage.Tier,
			TTFT: call.TTFT, FirstText: call.FirstText, FirstReasoning: call.FirstReasoning, ReasoningHidden: call.ReasoningHidden, Flow: call.Flow, Sent: sentMs, Own: ownMs, Masking: maskingMs(r.Context(), ownMs), Retried: retriedMs, Queued: queuedMs, Session: sessionOf(r.Header), NativeSession: nativeSessionOf(r.Header), Kind: call.Kind,
			RequestID: call.Usage.RequestID, ResponseID: call.Usage.ResponseID, Endpoint: endpointOf(r, from, call.To, lastTried, model), Stop: call.Usage.Stop, Archive: call.archiveName()}
		if tries > 1 {
			// answered, or not, after a try that failed first: the ledger
			// counts it once, as the request it is (小一 on Discord)
			rec.Tries = tries
		}
		if up := upBytesOf(r.Context()); up != nil {
			rec.UpBytes, rec.PlainBytes, rec.Socket = up.wire, up.plain, up.socket
			rec.DownBytes, rec.ImageFilesSaved, rec.ImageFiles = up.downOf(), up.saved, up.images
			rec.UpParts = upParts(prompt, up)
		}
		failedWith(&rec, call.Status, call.Error, call.Usage.ErrType)
		withBodies(&rec, &call)
		appendAdvised(r, rec, call.Usage)
		if call.Status < 400 {
			// what its model searched with its provider's own tool
			websearch.LogNative(r.Context(), call.Usage.Searches, start, call.Agent, call.Provider, where, model)
		}
	}
}
