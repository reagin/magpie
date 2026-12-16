package gateway

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

// findGroup finds the routing group the request names, keeps a local
// model's request unmasked where the user said so, and turns away what a
// key or group holds it from.
func (rq *serveTurn) findGroup() bool {
	from := rq.from
	capture, ruleAgent, logBody := rq.capture, rq.ruleAgent, rq.logBody
	turnedAway, move := rq.turnedAway, rq.move
	// a routing group's rules pick the member that goes first, looked at
	// before any image is taken out of the request: one may be for images
	rq.g, rq.ms, rq.isGroup = provider.FindGroup(rq.asked)
	rq.g = rq.g.Live() // a manual group's rules wait
	// routed as the calling key says, where it says (justforlxz on X)
	rq.g = keyRouted(access.Caller(rq.r.Context()), rq.g)
	// a model on this machine or the local network that the user set to
	// go unmasked gets the request as written (lc on Discord), and it
	// isn't masked on its way, the request archive on or not: the archive
	// keeps it as it went, its secrets taken out as every archived body's
	// are, and an observer that wants the bodies is handed a copy masked
	// when it is first handed one, after the try (maskIn, #3973)
	if rq.sentWhole = unredactedRoute(rq.p, rq.model, rq.isGroup, rq.ms); !rq.sentWhole {
		if fp, before := maskedBefore(rq.r); before {
			// masked by the magpie that passed it on, by the same
			// settings: it goes on as it came, that magpie puts its
			// values back, and a further magpie is told so too
			rq.r = withMaskedAs(rq.r, fp)
		} else {
			rw, b, done, hits, err := redactedHits(maskedFor(rq.r.Context(), rq.p, rq.model, rq.isGroup, rq.ms), capture.ResponseWriter, rq.body)
			if err != nil { // fails closed: never sent unmasked
				log.Printf("gateway: %v", err)
				rq.call.Status, rq.call.Error = maskStatus(err), err.Error()
				writeError(rq.w, from, rq.call.Status, err.Error())
				return true
			}
			if to := maskRouteFor(rq.r, hits); to != "" {
				// masking would change it, and the user set a model of
				// their own for that (Settings › Privacy, jessyoungyu on
				// X): it goes there as written, the masked copy and its
				// writer let go unused, and on from there only where
				// unmasked requests may go; its failure is the answer
				log.Printf("gateway: %d value(s) masking would change, sent as written to %s (Settings › Privacy)", hits.n, to)
				rq.p, rq.model, _ = provider.Resolve(to)
				rq.g, rq.ms, rq.isGroup = provider.FindGroup(to)
				rq.g = keyRouted(access.Caller(rq.r.Context()), rq.g.Live())
				rq.sentWhole = true
				move(to, movedPrivacy)
			} else {
				capture.ResponseWriter, rq.body, rq.unmask, rq.maskedHits = rw, b, done, hits
				rq.r = withMaskedAs(rq.r, ownMaskedAs(rq.r.Context()))
				if hits.n > 0 {
					// masked: never the agent's words as they came
					rq.r = dropAsSent(rq.r)
				}
			}
		}
	}
	if rq.sentWhole && usage.ObservedBodies() != usage.NoBodies {
		rq.call.maskIn = &laterMasked{ctx: context.WithoutCancel(rq.r.Context()), plain: rq.body}
	}
	rq.maskDone = true
	logBody(rq.body)
	// a routing group held to some accounts holds the request to them
	// from here on, as a gateway key's accounts do
	if rq.isGroup {
		rq.r = heldByGroup(rq.r, rq.g)
	}
	// a gateway key held to some models (#882) is refused another, or a
	// group it wasn't given (groupAllowed)
	rq.keyWho, rq.keyHeld = keyHolds(rq.r)
	_, rq.accHeld = accountHolds(rq.r)
	rq.chose, _ = rq.r.Context().Value(magpieChoseKey{}).(bool)
	if rq.isGroup && !groupGiven(rq.r, rq.keyWho, rq.keyHeld, rq.g, rq.ms) || rq.keyHeld && !rq.isGroup && !modelAllowed(rq.keyWho, rq.p, rq.model) {
		// the model the key was checked against is named, not the one the
		// client sent: an agent that stands a request on another model
		// (Desktop's check on its list's first, a stand-in, a tier) was
		// refused for that one, and the sent one the key may well hold
		// (#4175); a group as the key's lists name it (its ref), a model
		// as provider/model, which a privacy move may have changed since
		checked := rq.p.ID + "/" + rq.model
		if rq.isGroup {
			checked = rq.g.Ref()
		}
		st, msg := keyModelRefusal(rq.w, rq.keyWho, checked)
		if st == http.StatusForbidden && !(rq.isGroup && groupBarred(rq.keyWho, rq.g)) && rq.moved == nil && checked != rq.call.Model {
			// a model no stand-in moved is named as the client sent it,
			// a bare id, an alias or auto/<model>: the provider magpie
			// found it at is not the key's to learn (aiandcloud on X)
			msg = keyModelError(rq.keyWho, rq.call.Model)
		}
		rq.call.Status, rq.call.Error = st, "model not allowed for the gateway key"
		if st == http.StatusTooManyRequests {
			rq.call.Error, rq.call.Usage.ErrType = msg, "gateway_key_limit"
		}
		writeError(rq.w, from, st, msg)
		turnedAway()
		return true
	}
	if rq.isGroup {
		// a pause by folder (#1606) reads the folder the agent says it
		// works in; one that says none is outside every folder
		folder := ""
		if provider.PausesByFolder(rq.g, rq.ms) {
			folder = factsOf(from, rq.body).dir
		}
		rq.ms, rq.paused = provider.PausedOut(rq.g, rq.ms, ruleAgent, folder, ruleClock())
		if len(rq.ms) == 0 && len(rq.paused) > 0 {
			rq.call.Status, rq.call.Error = 503, "every model paused"
			writeError(rq.w, from, 503, pausedError(rq.call.Model, rq.paused))
			turnedAway()
			return true
		}
	}
	return false
}

// sealedTaskLead reads a Codex subagent's task its lead sealed, which
// only the lead's account can open.
func (rq *serveTurn) sealedTaskLead() bool {
	s, from := rq.s, rq.from
	metadata, turnedAway := rq.metadata, rq.turnedAway
	// a Codex subagent's task its lead sealed — the lead answered by a
	// ChatGPT account, the group's own or Codex's — goes only to a ChatGPT
	// account, the lead's first (#619), or back to the Responses provider
	// that answered the lead, a relay of the ChatGPT backend (#1109); a
	// lead's turn with its subagent's sealed reply in it, back to the one
	// that has answered the lead's conversation (#1237); with none, it is
	// turned away before anyone is asked
	rq.sealedTask = from == provider.Responses && codex.HasSealedAgentMessage(rq.body)
	sealedLead := ""
	if rq.sealedTask {
		parent := metadata.Parent
		if parent == "" {
			parent = rq.r.Header.Get("x-codex-parent-thread-id")
		}
		scope := rq.p.ID + "/" + rq.model
		if rq.isGroup {
			scope = provider.GroupPrefix + rq.g.ID
		}
		conv := conversationID(rq.r.Header, rq.body)
		sealedLead = s.leadProvider(scope, parent)
		rq.sealers = []string{sealedLead, s.leadProvider(scope, affinityID(rq.r.Header, rq.body))}
		readable := func() bool {
			return rq.isGroup && slices.ContainsFunc(rq.ms, func(m provider.Member) bool { return s.sealedReader(m.Provider, m.Model, rq.sealers) }) || !rq.isGroup && s.sealedReader(rq.p, rq.model, rq.sealers)
		}
		if !readable() {
			// affinity let the lead go (a day since, a restart, its reply
			// broken off): the usage log still has who answered it (#1367)
			logged := loggedAnswerers(parent, conv)
			rq.sealers = append(rq.sealers, logged...)
			if sealedLead == "" && len(logged) > 0 {
				sealedLead = logged[0]
			}
		}
		if sealedLead == "" {
			sealedLead = rq.sealers[1] // a lead's own turn: who answered it
		}
		if !readable() {
			// a sealed message, not a task, is left out with a note in its
			// place: the lead or subagent it was sent to goes on where it
			// is, and the sender's final result still reaches its lead as
			// text (#1613)
			if b, ok := codex.WithoutSealedMessages(rq.body); ok {
				rq.body = b
				rq.sealedTask = codex.HasSealedAgentMessage(rq.body)
			}
		}
		if rq.sealedTask && !readable() {
			rq.call.Status, rq.call.Error = 400, "sealed subagent task"
			// a lead answered by a chat provider, then on one of Codex's
			// own models, is remembered as answered by the chat provider,
			// which seals nothing: Codex's model sealed it (plugins#70)
			earlier := ""
			if sealedLead != "" && !codex.CanSeal(sealedLead) {
				earlier, sealedLead = sealedLead, ""
			}
			writeError(rq.w, from, 400, codex.SealedTaskError(rq.call.Model, sealedLead, earlier))
			turnedAway()
			return true
		}
	}
	return false
}

// groupRules reads the group's rules for this request, and a classifier's
// own call to a group.
func (rq *serveTurn) groupRules() {
	s, from := rq.s, rq.from
	agent, ruleAgent := rq.agent, rq.ruleAgent
	if rq.r.Header.Get("User-Agent") != RouterAgent && !rq.desktopCheck {
		// a wait magpie knows of, before a route is begun (unrouted.go),
		// one for every group the request goes through
		rq.ask = s.askWaited(rq.r.Context())
	}
	if rq.isGroup && slices.ContainsFunc(rq.ms, func(m provider.Member) bool {
		return rq.g.Ruled() || slices.ContainsFunc(m.Via, provider.Group.Ruled)
	}) {
		if req, err := parse(from, rq.body); err == nil {
			rq.ruleReq, rq.ruleAt, rq.words = req, ruleKey(rq.g, rq.r.Header, req), firstWords(req)
			rq.ruleReq.subagent = subOf(rq.r.Header) != "" ||
				(agent == "codex" || fromCodex(rq.r.Header)) && usage.PurposeOf(rq.call.Kind) == "kind:collab_spawn"
		}
	}
	if rq.ruleReq != nil && rq.g.Ruled() {
		rq.hit = s.ruleFor(rq.ruleAt, rq.g, rq.ms, rq.ruleReq, ruleAgent, rq.ask, "")
	}
	if !rq.isGroup && rq.ask != nil {
		if by := provider.ModelEffortBy(rq.p.ID, rq.model); by != "" {
			// the decision model the user had pick this model's reasoning
			// (GoldenLoaf12h on X): the turn is decided as a group of the
			// model alone whose effort is picked per turn would decide it,
			// and the model stays the one asked for. A failed or missing
			// answer picks nothing, and the agent's effort is sent. A
			// classifier's own call, or Desktop's check, asks nothing
			if req, err := parse(from, rq.body); err == nil {
				req.subagent = subOf(rq.r.Header) != "" ||
					(agent == "codex" || fromCodex(rq.r.Header)) && usage.PurposeOf(rq.call.Kind) == "kind:collab_spawn"
				eg, ems := provider.EffortGroup(rq.p, rq.model, by)
				rq.ruleAt = ruleKey(eg, rq.r.Header, req)
				rq.hit = s.ruleFor(rq.ruleAt, eg, ems, req, agent, rq.ask, "")
			}
		}
	}
}

// mediaFit fits the request's images and video to a model that can't take
// them, describing images where a model that sees can.
func (rq *serveTurn) mediaFit() bool {
	s, from := rq.s, rq.from
	turnedAway, passCaps := rq.turnedAway, rq.passCaps
	// Some clients send images even when the selected model is known to
	// accept text only. Reject a new image and omit images from history.
	var imageInput *bool
	if rq.isGroup {
		// whether a member takes them
		imageInput = membersImageInput(rq.ms)
	} else {
		var known *bool
		for _, m := range rq.p.Available() {
			if m.ID == rq.model {
				known = m.ImageInput
				break
			}
		}
		_, imageInput = provider.ApplyImage(rq.p.ID, rq.model, false, known)
	}
	// Unless a model that sees describes them to it (vision.go).
	rq.seeing = sync.OnceValues(func() (string, bool) {
		if describing(rq.r.Context()) {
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
	if !rq.isGroup && (imageInput == nil || *imageInput) && picture.HasImage(from, rq.body) && s.blindTo(rq.p.ID, rq.model, imageInput) {
		if _, ok := rq.seeing(); ok {
			no := false
			imageInput, unknownSight = &no, imageInput == nil && !s.sightRefused(rq.p.ID, rq.model)
		}
	}
	if imageInput != nil && !*imageInput {
		var currentImage bool
		if see, ok := rq.seeing(); ok && picture.HasImage(from, rq.body) {
			seen, err := s.seenBody(withDescribeFor(rq.r.Context(), rq.call.Agent, rq.call.Model, sessionOf(rq.r.Header), unknownSight), from, rq.body, see)
			if err != nil {
				rq.call.Status, rq.call.Error = 502, "image not described"
				if rq.r.Context().Err() != nil {
					rq.call.Status, rq.call.Error = canceled(rq.r.Context())
				}
				writeError(rq.w, from, 502, fmt.Sprintf("model %q can't see images, and %s couldn't describe the image for it: %v%s%s", rq.call.Model, see, err, missingSeerNote(), autoSeerNote(see)))
				turnedAway()
				return true
			}
			rq.body = seen
		} else {
			rq.body, currentImage = picture.TextOnlyBody(from, rq.body)
		}
		if req, err := parse(from, rq.body); err == nil && !currentImage {
			for _, msg := range req.Messages {
				if slices.ContainsFunc(msg.Parts, func(part ir.Part) bool { return part.Kind == ir.Image }) {
					currentImage = true
					break
				}
			}
		}
		if currentImage {
			rq.call.Status, rq.call.Error = 400, "model does not support image input"
			group := ""
			if rq.isGroup {
				group = rq.g.Name
			}
			writeError(rq.w, from, 400, fmt.Sprintf("model %q does not support image input%s%s", rq.call.Model, textOnlyNote(rq.p, rq.model, group), noSeerNote()))
			turnedAway()
			return true
		}
	}
	// a video for a model its list says takes none is turned away, not
	// left out for the model to answer the words alone (#6135); a group's
	// members are picked by it below
	if !rq.isGroup && fastjson.BodyHas(rq.body, "video") && noVideo(rq.p.ID, rq.model) && hasCurrentVideo(from, rq.body) {
		rq.call.Status, rq.call.Error = 400, "model does not support video input"
		writeError(rq.w, from, 400, videoRefused(rq.call.Model, ""))
		turnedAway()
		return true
	}
	if passCaps {
		// the room a cap keeps on an account or key is the check's to use
		// (maoye_eth on X): its fallbacks and groups are passed in plan
		rq.p.CapsPassed = true
		rq.ms = capsPassing(rq.ms)
	}
	// a careful provider's capped accounts read again now where what is
	// known of their usage is too old to send on (plugins#349)
	if rq.isGroup {
		if ps, models := carefulOf(rq.p, rq.model, rq.ms); anyCareful(ps) {
			readCareful(rq.r.Context(), ps, models)
		}
	} else if rq.p.CapCareful || len(provider.Fallbacks(rq.p)) > 0 {
		if ps, models := carefulOf(rq.p, rq.model, nil); anyCareful(ps) {
			readCareful(rq.r.Context(), ps, models)
		}
	}
	return false
}

// planCandidates plans the candidates: the model's providers or the
// group's members, in the order affinity, checkpoints and held accounts
// leave them.
func (rq *serveTurn) planCandidates() bool {
	s, from := rq.s, rq.from
	agent, ruleAgent, turnedAway := rq.agent, rq.ruleAgent, rq.turnedAway
	keyWho, keyHeld, accHeld := rq.keyWho, rq.keyHeld, rq.accHeld
	chose := rq.chose
	// a conversation's affinity is to one model: another's cache is its
	// own, and an agent's side requests (a title, a summary) to a smaller
	// model leave the conversation where it is
	rq.scope, rq.mode, rq.rotate = rq.p.ID+"/"+rq.model, rq.p.Affinity, routingOf(rq.p.Routing) == provider.Rotate
	rq.spread = spreadsSessions(rq.mode, rq.p.Routing)
	rq.leadScope = rq.scope // where the lead of a subagent is kept
	if rq.isGroup {
		// a routing group: every member's keys or accounts weighed together
		rq.cands, rq.pl = s.planGroup(rq.g, rq.ms, from)
		rq.group = groupRef(rq.g, rq.ms)
		rq.group.Paused = rq.paused
		rq.scope, rq.mode, rq.rotate = provider.GroupPrefix+rq.g.ID, rq.g.Affinity, routingOf(rq.g.Routing) == provider.Rotate
		rq.spread = spreadsSessions(rq.mode, rq.g.Routing)
		rq.leadScope = rq.scope
		if rq.words != "" {
			// a subagent a rule sends elsewhere mustn't take its agent's
			// conversation with it: each keeps where it is on its own
			rq.scope += "|" + rq.words
		}
	} else {
		// a routing group among the fallbacks is routed as a request to it
		// would be, its pause rules too (pausedOut's)
		pausedIn := func(fg provider.Group, fms []provider.Member) []provider.Member {
			folder := ""
			if provider.PausesByFolder(fg, fms) {
				folder = factsOf(from, rq.body).dir
			}
			kept, _ := provider.PausedOut(fg, fms, ruleAgent, folder, ruleClock())
			return kept
		}
		rq.cands, rq.pl = s.planPaused(rq.p, rq.model, from, pausedIn)
		if onlyEveryOnes(rq.cands) && len(rq.pl.capped) > 0 && !rq.p.CapStop && !codex.NamedProvider(rq.r, rq.call.Model) || handedOnOf(rq.r) != nil {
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
			if q, ok := groupsAfter(rq.p, rq.model, s.codexReviewAfter(rq.r, rq.p, rq.model, rq.body)...); ok {
				rq.cands, rq.pl = s.planPaused(q, rq.model, from, pausedIn)
			}
		}
		if handedOnOf(rq.r) != nil {
			// Codex's own sign-in, asked as often as it is asked: only
			// the fallbacks are left (codexFallBack)
			rq.cands, rq.pl = fallbacksOnly(rq.cands, rq.pl, rq.p.ID, rq.model)
			if lead := s.codexReviewLead(rq.r, rq.p, rq.model, rq.body); lead != "" && !strings.Contains(lead, "/") {
				// and an auto-review's, on the conversation's model through
				// that same sign-in, in a group it goes on to
				rq.cands, rq.pl = fallbacksOnly(rq.cands, rq.pl, rq.p.ID, lead)
			}
		}
		if provider.IsFastPick(agent, rq.p.ID+"/"+rq.model) {
			// the agent's pick of it is sent in its vendor's fast mode
			// (#954), as a group's member may be; its fallbacks, other
			// models, go as they are
			fastPick(rq.cands, rq.pl, rq.p.ID, rq.model, provider.IsUltraPick(agent, rq.p.ID+"/"+rq.model))
		} else if tier := provider.ModelTier(rq.p.ID, rq.model); tier != "" {
			// the speed the user gave the model in its Model settings, for
			// every agent that has no pick of its own for it
			fastPick(rq.cands, rq.pl, rq.p.ID, rq.model, tier == "ultrafast")
		}
	}
	rq.agentPick = provider.AgentEffort(agent)
	if rq.sealedTask {
		rq.cands, rq.pl = s.sealedReaders(rq.cands, rq.pl, rq.sealers)
	}
	if from == provider.Responses {
		if cp, ok := checkpointOf(rq.body); ok {
			rq.checkpoint = &cp
			kept, keptPl, left := checkpointReaders(rq.cands, rq.pl, cp)
			if !left && compactionAside(rq.call.Kind, rq.asked) {
				// a call beside the conversation (an approval's review, a
				// memory, a subagent) on a model its writer doesn't serve:
				// asked without the seal, which no other can read (echo_ts:
				// a Copilot compaction sent to codex-auto-review, refused
				// as invalid_encrypted_content every review). The
				// conversation's own turns are still held to the writer
				if b, ok := withoutCompaction(rq.body); ok {
					rq.body, rq.checkpoint, left = b, nil, true
					kept, keptPl = rq.cands, rq.pl
					if p, ok := withoutCompaction(rq.plain); ok {
						rq.plain = p
					}
				}
			}
			rq.cands, rq.pl = kept, keptPl
			if !left {
				rq.call.Status, rq.call.Error = 400, "native compaction sealed elsewhere"
				writeError(rq.w, from, 400, checkpointError(rq.call.Model, cp))
				turnedAway()
				return true
			}
		}
		if compactionTriggerIn(rq.body) {
			var left bool
			if rq.cands, rq.pl, left = s.compactionCarriers(rq.cands, rq.pl); !left {
				rq.call.Status, rq.call.Error = 400, "native compaction not carried"
				writeError(rq.w, from, 400, carrierError(rq.call.Model))
				turnedAway()
				return true
			}
		}
		// /responses/compact goes only where it is the provider's own
		// route, or to a ChatGPT or Copilot account as Codex's trigger
		// (responses_compact.go, #7281, #7285)
		if wire.UnaryCompact(rq.r) {
			var left bool
			if rq.cands, rq.pl, left = s.unaryCompactCarriers(rq.cands, rq.pl); !left {
				rq.call.Status, rq.call.Error = 400, "unary compaction not served"
				writeError(rq.w, from, 400, wire.UnaryCompactError(rq.call.Model))
				turnedAway()
				return true
			}
		}
	}
	if keyHeld || accHeld {
		who := keyWho
		var members map[string]bool
		if chose {
			// magpie's own call for the key — a web search, a picture
			// described, a Codex title: of the models the user picked, so
			// the models don't hold it, but the spend lands on an account,
			// and the accounts hold it too
			who.Models = nil
		} else if rq.isGroup {
			members = groupKeeps(keyWho, rq.g, rq.ms)
		}
		spent, anySpent := spentAmong(keyWho, rq.cands)
		rq.cands, rq.pl, rq.accountHeld = allowedCandidates(who, rq.cands, rq.pl, members)
		if len(rq.cands) == 0 && anySpent {
			// every model left is one a spent limit of the key's counts
			// (zola_xynb): said as the limit, not as a model gone
			st, msg := spentRefusal(rq.w, spent)
			rq.call.Status, rq.call.Error, rq.call.Usage.ErrType = st, msg, "gateway_key_limit"
			writeError(rq.w, from, st, msg)
			turnedAway()
			return true
		}
	}
	return false
}

// noneLeft keeps a strict conversation where it is, and answers a request
// no candidate is left for with why.
func (rq *serveTurn) noneLeft() bool {
	s, from := rq.s, rq.from
	turnedAway, keyWho := rq.turnedAway, rq.keyWho
	// a conversation that stays strictly where it is goes on on its
	// account past the usage cap set on it, and is refused there, not
	// moved, while the account is held as it won't spend its credits
	// (#1797)
	var strictHeld []Weighed
	rq.cands, rq.pl, strictHeld = s.strictKeep(rq.scope, rq.mode, rq.r.Header, rq.body, rq.plain, rq.cands, rq.pl)
	if len(rq.cands) == 0 && len(rq.pl.held) > 0 && strings.TrimSpace(rq.r.Header.Get(AccountHeader)) == "" &&
		(strictHeld != nil || !slices.ContainsFunc(rq.pl.left, func(w Weighed) bool { return !w.Barred && !w.Held && w.Capped == 0 && !w.StandIn })) {
		// every account there is is held, and one held only as it won't
		// spend its credits is out of its allowance at the vendor's own
		// 100%: one that spends its resets by itself, its week used up,
		// spends one and is tried, as one the vendor refused would be
		if pick, out, ok := s.autoReset(rq.r.Context(), nil, rq.pl.held[0], rq.pl.held); ok {
			rq.cands = []candidate{pick}
			rq.pl.order, rq.pl.left = unhold(rq.pl.order, rq.pl.left, pick)
			rq.resetFirst = &AutoReset{Who: pick.p.Account.User, Text: out.Text(), Agent: pick.p.Account.Agent}
		}
	}
	if len(rq.cands) == 0 && (strictHeld != nil || slices.ContainsFunc(rq.pl.left, func(w Weighed) bool { return w.Capped > 0 }) &&
		!slices.ContainsFunc(rq.pl.left, func(w Weighed) bool { return !w.Barred && !w.Held && w.Capped == 0 && !w.StandIn })) {
		// every account there is is held at its usage cap: used up, as far
		// as routing goes, until a window renews — or the one a strict
		// conversation stays on is
		held := rq.pl.left
		if strictHeld != nil {
			held = strictHeld
		}
		var msg, record string
		var back time.Time
		if sealer := checkpointHeld(rq.checkpoint, held, rq.pl); sealer != nil {
			// only the account that sealed the conversation's native
			// compaction was a candidate, and it is held: the others
			// weren't tried for that, not for being held too (#2517)
			msg, back = checkpointCappedError(rq.call.Model, *rq.checkpoint, sealer, time.Now())
			record = checkpointCappedRecord(sealer)
		} else {
			msg, back = cappedError(rq.call.Model, held, time.Now())
			if strictHeld != nil {
				msg += ". The conversation stays strictly on that account (Stays: Strict), so magpie doesn't move it to another"
			}
			record = cappedRecord(held)
			rq.call.CapHeld = capHeldOne(held)
		}
		if d := time.Until(back); d > 0 {
			rq.w.Header().Set("Retry-After", strconv.Itoa(int(d.Seconds())+1))
		}
		rq.call.Status, rq.call.Error = 429, record
		if from == provider.Anthropic {
			msg = quotaResetHint(msg, cappedQuotaResetBack(held, time.Now()))
		}
		writeError(rq.w, from, 429, msg)
		turnedAway()
		return true
	}
	if len(rq.cands) == 0 && rq.accountHeld {
		// every account or key the model had is one the calling key may
		// not use (#905), the plan's left saying so: told before the barred
		// and ready ones it may also have
		rq.call.Status, rq.call.Error = 403, "every account outside the key's accounts"
		if keyWho.AgentOnly() {
			rq.call.Error = "every account outside the agent's accounts"
		} else if keyWho.Group != "" {
			rq.call.Error = "every account outside the group's accounts"
		}
		// those the key or its group may use may leave the model out of
		// their own list, the vendor's for their plan or the user's in
		// magpie: that list is what to change, or the accounts
		writeError(rq.w, from, 403, keyListsError(keyWho, rq.call.Model, rq.pl))
		turnedAway()
		return true
	}
	if len(rq.cands) == 0 && slices.ContainsFunc(rq.pl.left, func(w Weighed) bool { return w.HeldBy != "" }) &&
		!slices.ContainsFunc(rq.pl.left, func(w Weighed) bool { return !w.Barred && !w.Held && w.Capped == 0 && !w.StandIn }) {
		// every one left was held by a group in the group, or a group a
		// fallback reached, held to other accounts
		rq.call.Status, rq.call.Error = 403, "every account outside the group's accounts"
		writeError(rq.w, from, 403, groupsHeldError(rq.call.Model, rq.pl.left))
		turnedAway()
		return true
	}
	if len(rq.cands) == 0 && slices.ContainsFunc(rq.pl.left, func(w Weighed) bool { return w.Barred }) && !slices.ContainsFunc(rq.pl.left, func(w Weighed) bool { return !w.Barred && !w.StandIn }) {
		// every account or key there is was set not to serve the model
		rq.call.Status, rq.call.Error = 403, "every account barred"
		writeError(rq.w, from, 403, barredError(rq.call.Model, rq.pl.left))
		turnedAway()
		return true
	}
	if len(rq.cands) == 0 {
		rq.call.Status, rq.call.Error = 404, "no member ready"
		writeError(rq.w, from, 404, fmt.Sprintf("none of %s's models is ready", rq.call.Model))
		turnedAway()
		return true
	}
	return false
}

// keepAffinity keeps the conversation with who answered it last, while
// its affinity holds.
func (rq *serveTurn) keepAffinity() bool {
	s, from := rq.s, rq.from
	start, turnedAway := rq.start, rq.turnedAway
	// the conversation stays with who answered it last, while its
	// affinity says: what the vendor cached of it is read again. Who
	// answered is remembered with only one to route to as well, so that a
	// key or account added while the conversation runs doesn't take it over
	// (#63): its reasoning, sealed by the account that wrote it, is refused
	// by another.
	before, beforeAff := len(rq.cands), slices.Clone(rq.cands)
	inOrder := routingOf(rq.p.Routing) == provider.Ordered
	if rq.isGroup {
		inOrder = routingOf(rq.g.Routing) == provider.Ordered
	}
	// Affinity and the trace can both need a hash of the same opening.
	rq.convID = sync.OnceValue(func() string { return conversationID(rq.r.Header, rq.body) })
	affinityKey := stickKeyOf(rq.scope, rq.r.Header, affinityIDOf(rq.r.Header, rq.convID))
	rq.cands, rq.pl, rq.aff, rq.stuck = s.affineAt(affinityKey, rq.scope, rq.mode, rq.rotate, rq.spread, inOrder, rq.hit != nil && rq.hit.Ended > 0, rq.r.Header, from, rq.plain, rq.cands, rq.pl)
	if rq.isGroup && rq.g.NoReroute && rq.mode == provider.AffinityStrict && rq.aff.Why == "gone" {
		// the key or account a strict conversation is on is gone from
		// the group, and the user set it to be refused then, not routed
		// anew: on another account it reads the old one's history in a
		// cache of its own (Anifalak on Discord). A 400, which agents
		// don't retry; a new conversation is routed as usual
		rq.call.Status, rq.call.Error = 400, "strict conversation's account gone"
		// on the Routing page with the group and why, not as one
		// turned away before routing (turnedAwayRoute)
		rt := s.trace.beginFor(rq.r, Route{Time: start, Agent: rq.call.Agent, Session: sessionOf(rq.r.Header), Kind: rq.call.Kind, For: rq.call.For, Model: rq.call.Model, Provider: rq.p.ID, Group: rq.group, Affinity: rq.aff})
		s.trace.update(rt, func(t *Route) {
			t.Done, t.Status, t.Error, t.Millis = true, rq.call.Status, rq.call.Error, time.Since(start).Milliseconds()
		})
		rq.call.Route = rt.ID
		writeError(rq.w, from, 400, goneError(rq.g.Name, rq.aff))
		turnedAway()
		return true
	}
	if from == provider.Responses {
		// what this request carries sealed that wasn't known came in
		// the reply of the conversation's last answerer (sealedWho)
		s.attributeSeals(rq.stuck, beforeAff, rq.body)
	}
	// a strict conversation left with its own account of several: its
	// failure rests the account as it would with the others still there,
	// for new conversations to go elsewhere meanwhile (#1797)
	rq.strictAlone = rq.aff.Why == "strict" && len(rq.cands) < before
	if rq.strictAlone {
		rq.strictLeft = notAmong(beforeAff, rq.cands)
	}
	return false
}

// ruleEffort reads the lead account, the rules of the groups in the
// group, and the effort the group's decision picked.
func (rq *serveTurn) ruleEffort() {
	s := rq.s
	ruleAgent, metadata, aff := rq.ruleAgent, rq.metadata, rq.aff
	if rq.sealedTask && !aff.Kept {
		parent := metadata.Parent
		if parent == "" {
			parent = rq.r.Header.Get("x-codex-parent-thread-id")
		}
		rq.cands, rq.pl, rq.leadAccount = s.leadFirst(rq.leadScope, parent, rq.cands, rq.pl)
	}
	if rq.hit != nil && rq.hit.Use != "" {
		// the rule's member first, over whoever answered last, as a turn
		// begins; within it, whoever answered last stays while it is of
		// the rule's member, the member's others behind it (#1946)
		rq.cands, rq.pl = ruleOver(rq.hit, rq.ms, rq.cands, rq.pl, aff, nil)
	}
	// the groups in the group as the rule's has them: a model it shares
	// with a group ahead of it is its, for its rules (#2361)
	ruled := rq.ms
	if led := ruleLed(rq.hit, rq.ms, rq.cands); strings.HasPrefix(led, provider.GroupPrefix) {
		ruled = homed(rq.ms, []string{led})
	}
	if rq.ruleReq != nil && !modelRuled(rq.hit, rq.ms, rq.cands) {
		picked := ""
		if rq.hit != nil {
			picked = rq.hit.Pick
		}
		rq.nested, rq.nestedAt, rq.cands, rq.pl = s.nestedRules(rq.ruleAt, rq.ruleReq, ruleAgent, rq.ask, ruled, rq.cands, rq.pl, aff, picked)
	}
	// the effort a group's decision model picked for the turn: the
	// outermost group's that did
	rq.effort, rq.wanted = "", ""
	if rq.hit != nil {
		rq.effort, rq.wanted = rq.hit.Pick, rq.hit.Wanted
	}
	for _, n := range rq.nested {
		if rq.effort == "" && n.Rule != nil {
			rq.effort, rq.wanted = n.Rule.Pick, n.Rule.Wanted
		}
	}
}

// groupMedia describes a group request's images and video for members
// that can't take them, and holds the request to a pinned account.
func (rq *serveTurn) groupMedia() bool {
	s, from := rq.s, rq.from
	finishCapture, turnedAway := rq.finishCapture, rq.turnedAway
	keyHeld, accHeld, seeing := rq.keyHeld, rq.accHeld, rq.seeing
	if rq.isGroup && provider.HeldSettings().Vision != "off" && picture.HasImage(from, rq.body) {
		if see, ok := seeing(); ok {
			rq.seenGroup = sync.OnceValues(func() ([]byte, error) {
				return s.seenBody(withDescribeFor(rq.r.Context(), rq.call.Agent, rq.call.Model, sessionOf(rq.r.Header), rq.groupUnknown), from, rq.body, see)
			})
		}
	}
	if rq.isGroup && rq.seenGroup == nil {
		// without a model to describe it, a new image goes only to the
		// members that see it (#756) — to members magpie knows nothing
		// of when none is known to see, as a model of its own would be
		// sent it. With one, the members keep their order, a text-only
		// one given it described.
		if _, currentImage := picture.TextOnlyBody(from, rq.body); currentImage {
			var sees, unknown []candidate
			var seesAt, unknownAt []Weighed
			for i, c := range rq.cands {
				in := membersImageInput([]provider.Member{{Provider: c.p, Model: c.model}})
				switch {
				case !s.blindTo(c.p.ID, c.model, in):
					sees, seesAt = append(sees, c), append(seesAt, rq.pl.order[i])
				case in == nil && !s.sightRefused(c.p.ID, c.model):
					// one that has turned an image away is known not
					// to see, whatever its list says (aaron0x10 on X)
					unknown, unknownAt = append(unknown, c), append(unknownAt, rq.pl.order[i])
				}
			}
			rq.cands, rq.pl.order = sees, seesAt
			if len(sees) == 0 {
				rq.cands, rq.pl.order = unknown, unknownAt
			}
			if len(rq.cands) == 0 {
				rq.call.Status, rq.call.Error = 400, "model does not support image input"
				writeError(rq.w, from, 400, fmt.Sprintf("model %q does not support image input%s%s", rq.call.Model, textOnlyNote(rq.p, rq.model, rq.g.Name), noSeerNote()))
				turnedAway()
				return true
			}
		}
	}
	if rq.isGroup && hasCurrentVideo(from, rq.body) {
		// a video goes only to the members that take one, else to those
		// magpie knows nothing of, else is turned away: a member that takes
		// none would answer the words alone (#6135)
		var takes, unknown []candidate
		var takesAt, unknownAt []Weighed
		for i, c := range rq.cands {
			switch v := videoInput(c.p.ID, c.model); {
			case v == nil:
				unknown, unknownAt = append(unknown, c), append(unknownAt, rq.pl.order[i])
			case *v:
				takes, takesAt = append(takes, c), append(takesAt, rq.pl.order[i])
			}
		}
		rq.cands, rq.pl.order = takes, takesAt
		if len(takes) == 0 {
			rq.cands, rq.pl.order = unknown, unknownAt
		}
		if len(rq.cands) == 0 {
			rq.call.Status, rq.call.Error = 400, "model does not support video input"
			writeError(rq.w, from, 400, videoRefused(rq.call.Model, rq.g.Name))
			turnedAway()
			return true
		}
	}
	rq.pin = strings.TrimSpace(rq.r.Header.Get(AccountHeader))
	if rq.pin != "" {
		var status int
		var msg string
		// an account turned off is reached by this machine, or a key
		// held to nothing (pinOff)
		if rq.cands, rq.pl, status, msg = pinTo(rq.pin, rq.cands, rq.pl, from, !keyHeld && !accHeld, pinScopeOf(rq.r)); status != 0 {
			rq.call.Status, rq.call.Error = status, "account pinned: "+pinnedName(rq.pin)
			writeError(rq.w, from, status, msg)
			finishCapture()
			s.record(rq.call)
			return true
		}
	}
	return false
}

// spreadLoad leaves out members too small for the request, and spreads
// requests that came together across keys and accounts.
func (rq *serveTurn) spreadLoad() {
	from := rq.from
	aff, stuck, pin := rq.aff, rq.stuck, rq.pin
	// a member whose model is known to take less than the request isn't
	// asked: it would only refuse it. Those left out are the last resort,
	// once every one with room is out of its allowance (small, below)
	rq.cands, rq.pl, rq.small, rq.smallW = roomy(rq.cands, rq.pl, from, rq.body)
	// a member whose model refused this very conversation as too long at
	// no more than this size is asked last: what it refused once the
	// grown conversation is refused again, and the member that answered
	// is asked first (#3453)
	rq.cands, rq.pl = rq.s.behindOverflow(stuck, rq.cands, rq.pl, len(rq.body))
	// requests that came together go to as many keys or accounts as are
	// alike for them, each counted where it goes until it ends (#5242);
	// one kept, pinned, sealed to its account, or a new conversation
	// leastHeld spread is counted where it is
	poolRouting, poolGroup := rq.p.Routing, (*provider.Group)(nil)
	if rq.isGroup {
		poolRouting, poolGroup = rq.g.Routing, &rq.g
	}
	leastHeldIt := aff.Why == "first" && (rq.rotate || rq.spread)
	reorder := !aff.Kept && aff.Why != "strict" && pin == "" && rq.leadAccount == "" && rq.checkpoint == nil && !leastHeldIt
	rq.cands, rq.pl, rq.unburst = burstSpread(poolRouting, poolGroup, rq.hit != nil && rq.hit.Use != "", reorder, rq.cands, rq.pl)
}
