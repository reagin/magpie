package gateway

import (
	"context"
	"errors"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/backend"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// readRequest reads the request into the bridge's form, with how Claude
// Code is to run it: its effort, cache, instructions and safeguards.
func (st *subscriptionTurn) readRequest() bool {
	w, r, from, name, model := st.w, st.r, st.from, st.name, st.model
	body := st.body
	st.req, st.err = bridgeRequest(r, from, name, body)
	if st.err != nil {
		return st.answer(writeError(w, from, 400, st.err.Error()), st.err.Error())
	}
	// output_config's effort is the level the CLI thinks at (--effort), which
	// works whatever the turn thinks: taken also when the request asks no
	// thinking, which upstream a reasoning ask would turn on though the
	// request never asked for it (Claude Code's title requests carry an
	// effort and no thinking) (#2899). Claude Code's auto mode classifier
	// is still asked at low (#250), whatever effort it carries.
	if from == provider.Anthropic && st.req.Effort == "" && !st.req.ThinkOff && !autoModeClassifier(st.req) {
		if e := outputConfigEffort(body); e != "" {
			st.req.Effort = e
		}
	}
	st.req.Model = model
	if st.req.clientCache != nil {
		// the request as it is now, not the turn, which the request would
		// keep alive: the copies it is replaced with below share its
		// clientCache, all the report reads of it
		req := st.req
		st.req.clientCache.Report = func() { cacheReportReady(w, req) }
	}
	// a client that places its own cache marks keeps Claude Code's prompt:
	// its system marks are placed in the run's first message (#1717). A
	// client Claude Code's instructions are Claude Code's prompt already,
	// which the run's own would only repeat (sendsClaudeCodePrompt)
	st.req.leanPrompt = name == "Claude Code" && st.req.clientCache == nil &&
		(settings.Shared().ClaudeLeanPrompt || sendsClaudeCodePrompt(r, st.req.System))
	// the tools of a caller on another computer run there, not where
	// Claude Code runs (claude.EnvUnknownNote)
	st.req.remoteCaller = !local(r)
	// how long the user of the computer the request's Claude Code runs on
	// keeps its cache, which its marks don't say (runTTLFor)
	st.req.pickedTTL = claudeTTLOf(callerOf(r))
	if bareMarksNoPick(r, st.req) {
		// another client's marks with no ttl pick nothing (#8260)
		st.req.askedTTL = ""
	}
	if st.req.Format != nil && st.req.Format.AnswerSchema() == nil {
		// --json-schema takes a schema only: any JSON object is asked for
		// in words
		st.req = st.req.inSystem()
	}
	if len(st.req.Safeguards) > 0 {
		st.req.SafeguardBeta = "dangerous-tool-use-2026-09-03"
		for _, beta := range strings.Split(r.Header.Get("anthropic-beta"), ",") {
			if beta = strings.TrimSpace(beta); strings.HasPrefix(beta, "dangerous-tool-use-") {
				st.req.SafeguardBeta = beta
				break
			}
		}
	}
	return false
}

// pickMode runs a turn the interactive mode refused or didn't take as
// claude -p, and downloads the images by URL the interactive mode is
// pasted.
func (st *subscriptionTurn) pickMode() bool {
	s, w, r, from, name, redo := st.s, st.w, st.r, st.from, st.name, st.redo
	// a turn whose agent's system prompt Anthropic refused in the
	// interactive mode as a third-party app's runs as claude -p, which is
	// served it: asked again after the refusal, or of a prompt refused
	// within claude.ThirdPartyFor (#4503)
	if name == "Claude Code" && claude.TUIOn() && (redo == claude.ThirdPartyCode || s.subscription.tuiRefused(st.req)) {
		st.req.tuiRefused = true
		if st.req.clientCache != nil {
			st.req.clientCache.Print = true
		}
	}
	// a turn whose message the interactive mode didn't take runs as
	// claude -p, which is sent it whole: asked again after that failure,
	// or, with images, on a machine whose interactive Claude Code didn't
	// take an image pasted into it within claude.UnpastedFor (ok123now on X:
	// Windows 10 LTSC, every image turn a 502 the client asked again)
	if name == "Claude Code" && claude.TUIOn() && !st.req.tuiRefused &&
		(redo == claude.UnpastedCode || claude.CountImages(st.req.Messages) > 0 && s.subscription.imagesUnpasted()) {
		asUnpasted(st.req)
	}
	if name == "Claude Code" && claude.TUIOn() && !st.req.tuiRefused && !st.req.unpasted && keptByPrint(st.req) {
		// the classifier's marks keep more than its fresh interactive
		// run would write again each call: claude -p keeps them
		st.req.clientCache.Print, st.req.clientCache.Kept = true, true
	}
	if name == "Claude Code" && wantTUI(st.req) && claude.URLImages(st.req.Messages) > 0 {
		// the interactive mode is pasted files: an image known by its URL
		// is downloaded first, as -p's Claude Code had Anthropic fetch it
		if err := fetchURLImages(r.Context(), st.req.Messages); err != nil {
			return st.answer(writeError(w, from, 400, "Claude Code: "+err.Error()), err.Error())
		}
	}
	return false
}

// magpieTools gives the turn magpie's own tools: a schema's answer tool,
// web search, web_fetch and the advisor.
func (st *subscriptionTurn) magpieTools() bool {
	s, w, r, from, name, body := st.s, st.w, st.r, st.from, st.name, st.body
	magpieSearch := st.magpieSearch
	if name == "Claude Code" && wantTUI(st.req) && len(st.req.Format.AnswerSchema()) > 0 {
		if st.answerSchema, st.err = claude.CompileAnswerSchema(claude.CLISchema(st.req.Format.AnswerSchema())); st.err != nil {
			return st.answer(writeError(w, from, 400, "Claude Code: "+st.err.Error()), st.err.Error())
		}
		st.answerTool = claude.AnswerTool(st.req.Tools, st.req.Format.AnswerSchema())
		st.req.Tools = append(slices.Clone(st.req.Tools), st.answerTool)
	}
	// Record whether the client asked for web search and which tools the
	// client itself declared before magpie clears req.WebSearch (SearchAll)
	// or appends its own internal tools.
	askedWebSearch := st.req.WebSearch
	clientTools := map[string]bool{}
	for _, t := range st.req.Tools {
		clientTools[t.Name] = true
	}
	if st.req.WebSearch && !searching(r.Context()) && magpieSearch {
		withoutWeb := *st.req
		withoutWeb.WebSearch = false
		st.req = &withoutWeb
		st.search = searchTool(st.req.Tools)
		st.req.Tools = append(slices.Clone(st.req.Tools), st.search)
	}
	// When Settings turns on SearchFetch, give a Claude Code search turn
	// magpie's guarded web_fetch (answered in the gateway) unless this is
	// magpie's own searcher sub-request or the client offers a fetch tool.
	var fetch ir.Tool
	if name == "Claude Code" && askedWebSearch && !searching(r.Context()) && settings.Shared().SearchFetch && !clientOffersFetch(st.req, from, body) {
		fetch = bridgeFetchTool(st.req.Tools)
		st.req.Tools = append(slices.Clone(st.req.Tools), fetch)
	}
	req := st.req
	st.bindFetch = func(run *subscriptionRun) {
		for existing := range run.fetchNames {
			if clientTools[existing] {
				delete(run.fetchNames, existing)
			}
		}
		if fetch.Name != "" {
			if run.fetchNames == nil {
				run.fetchNames = map[string]bool{}
			}
			run.fetchNames[fetch.Name] = true
			run.fetch = s.runWebFetch
			run.fetchFor = &CallFor{Agent: callerOf(r).agent, Model: unprefixed(req.Model)}
			run.asker = access.Caller(r.Context())
		} else {
			run.fetch = nil
			run.fetchFor = nil
		}
	}
	// and asks the advisor with magpie's tool, which magpie answers
	if req.Advisor != "" {
		req.Tools = append(slices.Clone(req.Tools), advisorToolDef())
	}
	return false
}

// watchCancel registers the turn to be cut and rewound when a replacement
// arrives, before a run is claimed or the turn sent.
func (st *subscriptionTurn) watchCancel() bool {
	s, r, name, owner := st.s, st.r, st.name, st.owner
	if name == "Claude Code" && st.req.clientCache == nil {
		key, _ := nextTurn(st.req, owner)
		st.checkpoint, st.err = s.subscription.watchCancel(r.Context(), key)
		if st.err != nil {
			return st.answer(499, st.err.Error())
		}
	}
	return false
}

// matchRun finds the run waiting on the request's tool results, and gives
// it up where it can't take them: another cache or prompt mode, another
// account, or a conversation rewritten since.
func (st *subscriptionTurn) matchRun() {
	s, name, model, owner := st.s, st.name, st.model, st.owner
	st.run, st.results, st.how = s.subscription.match(st.req)
	// Another request has the run's calls answered, or is answering them,
	// or the run ended. Claude Code's fork sub-agents each start from their
	// lead's conversation as it stands, a result for each of its calls and
	// their directive after, so the lead's next turn and every fork it
	// started answer the same calls at once; a client may also send a turn
	// again while the first is still answered. The run takes one set of
	// results only, and is not waiting for this request's once it is past
	// the turn they were for: this request is its own conversation from
	// here and gets a run of its own, told it whole. A 409 isn't retried,
	// and the fork died with it (ylorn on Discord).
	if st.run != nil && st.run.clientMarks != (st.req.clientCache != nil) {
		st.run, st.how = nil, "cache mode changed"
	}
	if st.run != nil && st.run.lean != st.req.leanPrompt {
		st.run, st.how = nil, "system prompt mode changed"
	}
	// Tool-call IDs find the process that made them, independently of the
	// account routing selected. Continuing a different owner's process would
	// spend its quota and report its reply or limit against the chosen account.
	// The first turn on Claude Code's own sign-in, known by no name yet, is
	// the exception: its run's Claude Code puts the account's profile in
	// Claude Code's config, so its tool results come back on the same
	// sign-in named by its email, and the run goes on under that name.
	if st.run != nil {
		was := st.run.owned()
		switch {
		case was != owner && !st.run.takeNamedOwner(owner):
			// The run is not claimed for another account's request: a
			// fork sub-agent routed to another account answers its lead's
			// calls too, and the lead's own results still come on the
			// run's account. Ending the run here ended the lead's turn
			// mid-way, and its results were told whole to a new run
			// (recih, #7852); it goes on waiting, as it does for a fork on
			// its own account. The same login moved between Claude Code's
			// home and a saved one is the run's own caller, whose old
			// process (in a home that now reads another sign-in) is let go.
			if strings.TrimSuffix(was, "\x00"+claude.OwnHome) == strings.TrimSuffix(owner, "\x00"+claude.OwnHome) && st.run.claimResume() {
				st.run.abort()
			}
			st.run, st.how = nil, claude.AccountChanged+": the run was on "+claude.OwnerSaid(was)+", this request goes to "+claude.OwnerSaid(owner)
		case !st.run.claimResume():
			st.run, st.how = nil, claude.AnsweredElsewhere
		}
	}
	// the request's conversation was rewritten since the run's last reply —
	// the client's own, as Pi does compacting it mid-turn, or another
	// session's: Claude Code's fork sub-agents and resumed sessions answer
	// the very calls the run waits on, by their ids, and theirs is the
	// history this request carries. The run's agent holds the conversation
	// from before, would answer from it, and tell the client a context as
	// large as ever, so the client compacted again at each tool call: these
	// results go on in a run of their own, told the conversation as the
	// request has it. The run that made the calls is not ended for them
	// (#2933): the results of the client that has not rewritten anything are
	// still to come, and it goes on waiting for them, claude.ParkLongest more, as a
	// run whose caller stopped does.
	if st.run != nil && !st.run.follows(st.req.Messages) {
		log.Printf("%s on %s: tool results go on in a run of their own: earlier messages changed while the run that made the calls waits for them", name, model)
		st.run.released()
		st.run, st.how = nil, ""
	}
}

// continueRun hands the run that waits the request's tool results, with
// the tools the client newly offers; a run that can't take them is ended.
func (st *subscriptionTurn) continueRun() {
	s, r, name := st.s, st.r, st.name
	bindFetch, results := st.bindFetch, st.results
	// the client offers a tool the run's agent was never told of, as Claude
	// Code's ToolSearch loads a deferred one mid-turn: the run is handed it
	// with the results, as its MCP server's tools changed. A run started
	// anew would be told the conversation in one message, its tool calls as
	// text, and its model went on to write its own calls as text.
	var more []backend.Tool
	if st.run != nil && !st.run.offers(st.req.Tools) {
		more = bridgeTools(st.req)
	}
	if st.run != nil {
		st.req.clientCache.Selected(false)
		if name == "Claude Code" {
			st.err = st.run.setSafeguards(st.req)
		}
		// the tools are the run's before its agent is handed them: from
		// then on it may answer, finish the turn and be shelved, or be
		// asked whether it offers them, before this goroutine goes on
		if st.err == nil && more != nil {
			st.run.mu.Lock()
			for _, t := range st.req.Tools {
				st.run.tools[t.Name] = true
			}
			if st.run.names == nil {
				st.run.names = map[string]string{}
			}
			maps.Copy(st.run.names, claude.BridgeNames(st.req.Tools))
			st.run.mu.Unlock()
		}
		if st.err == nil {
			// the turn may call what this request lets it: a client may
			// choose none once it has its tools' results
			st.run.mu.Lock()
			st.run.allowed = allowedTools(st.req)
			st.run.readClaim, _ = r.Context().Value(readClaimKey{}).(readClaim)
			bindFetch(st.run)
			st.run.mu.Unlock()
			st.run.adviseOn(withAdviseFor(r.Context(), r.Header), st.req, s.adviceRound)
			st.events, st.err = st.run.continueWith(claude.WithTaskNotices(claude.WithSkillBodies(results, st.req.Messages), st.req.Messages), saidWithResults(st.req.Messages), imagesWithResults(st.req.Messages), more)
		}
		if st.err != nil {
			// it ended while it waited, or can't take the results: a new
			// one is told the whole conversation, and the log, and what a
			// later request is told of it (whyLost), say why
			st.run.abortFor(st.err.Error())
			st.run, st.how = nil, claude.RunExpired+": "+st.err.Error()
		}
	}
}

// startFresh logs how the results found their run, and starts a new run
// for a turn no run took, on a branch of a run's session where one fits.
func (st *subscriptionTurn) startFresh() {
	s, r, name, model, owner := st.s, st.r, st.name, st.model, st.owner
	start := st.start
	bindFetch := st.bindFetch
	search, answerTool, answerSchema := st.search, st.answerTool, st.answerSchema
	// how tool results found the run waiting on them, or why a new one is
	// told the conversation; never what was said
	if st.how != "" && st.how != claude.ByExactID {
		if why := s.subscription.whyCallsLost(st.req); why != "" && st.how == claude.NoRunWaiting {
			st.how += ": " + why
		}
		log.Printf("%s on %s: tool results %s", name, model, st.how)
	}
	if st.run == nil && name == "Claude Code" {
		var why string
		if st.req.branch, why = s.subscription.branch(st.req, owner); st.req.branch == nil && why != "" {
			// what the match was, never what was said
			log.Printf("claude: no branch of a run's session for this request: %s", why)
		}
	}
	if st.run == nil {
		// what its agent is told is set before the agent starts: the
		// output reader names a call by it, and Claude Code's first
		// tool_use could be read before start returned (a deferred tool
		// handed over cut, on a loaded CI box)
		tools := map[string]bool{}
		for _, t := range st.req.Tools {
			tools[t.Name] = true
		}
		st.req.runTold = func(run *subscriptionRun) {
			run.mu.Lock()
			run.tools = tools
			run.readClaim, _ = r.Context().Value(readClaimKey{}).(readClaim)
			if search.Name != "" {
				run.search, run.searchName = s.webSearch, search.Name
			}
			bindFetch(run)
			if answerTool.Name != "" && run.tui {
				run.answerName, run.answerSchema = answerTool.Name, answerSchema
			}
			run.mu.Unlock()
		}
		st.run, st.events, st.err = start(r.Context(), st.req)
		if st.err == nil {
			if fn := claude.AfterSubscriptionStart; fn != nil {
				fn()
			}
			// a run resumed is told this request's too
			st.req.runTold(st.run)
			st.run.adviseOn(withAdviseFor(r.Context(), r.Header), st.req, s.adviceRound)
			if name == "Claude Code" {
				s.subscription.supersede(st.req, st.run)
			}
		}
	}
}

// runFailed answers a turn no run could take or start with its error: 503
// for a machine with no room for another Claude Code, 400 for a request
// it can't run.
func (st *subscriptionTurn) runFailed() bool {
	w, from, name := st.w, st.from, st.name
	if st.err != nil {
		// no room for another Claude Code on this machine is no fault of
		// the account: a 503 passes it to the next (#2956)
		code := 502
		var full *claude.Full
		var refused *claude.CLISchemaRefused
		var tui *claude.TUIRefusal
		if errors.As(st.err, &full) {
			code = 503
		} else if errors.As(st.err, &refused) || errors.As(st.err, &tui) {
			code = 400
		}
		return st.answer(writeError(w, from, code, name+": "+st.err.Error()), st.err.Error())
	}
	return false
}

// watchClient stops the run's agent at once when the client goes away
// before the reply is whole; gone says whether the request still has the
// run.
func (st *subscriptionTurn) watchClient() {
	s, r, name, model, owner := st.s, st.r, st.name, st.model, st.owner
	// a caller gone before the reply is whole won't carry it on: its agent
	// is stopped at once, not left to answer no one and wait on tool calls
	// it never handed over
	began := time.Now()
	// A turn resumed in a run kept for it is taken back instead, the run
	// left waiting where it was before it (letGo, #780); the reply's end,
	// which comes of that, leaves the run to it.
	active := st.checkpoint
	st.checkpoint = nil
	stopCancel := context.AfterFunc(r.Context(), func() {
		// said in the log, as the routing trace says it with a 499 (#751)
		log.Printf("%s run on %s stopped: the client went away %s into the reply", name, model, time.Since(began).Round(time.Millisecond))
		if active != nil {
			s.subscription.keepBeforeTurn(st.run, st.req, owner, "", active.Key)
		}
		st.run.letGo()
		s.subscription.finishCancel(active)
	})
	st.gone = func() bool {
		if !stopCancel() {
			return false
		}
		s.subscription.finishCancel(active)
		return true
	}
}

// relayHooks readies what the relay calls, abort for a failed reply,
// keeping the session of a turn refused for the account's limit, and the
// allowance headers as the reply begins, and marks the request
// interactive as its run is.
func (st *subscriptionTurn) relayHooks() {
	s, w, r, name, owner := st.s, st.w, st.r, st.name, st.owner
	st.abort = func(code int, msg string) {
		if r.Context().Err() != nil {
			return
		}
		if code == http.StatusTooManyRequests && name == "Claude Code" {
			// refused for the account's limit, not for the conversation:
			// its session is kept for the turn asked again once the limit
			// resets (#6292)
			s.subscription.keepForReset(st.run, st.req, owner, msg)
		}
		st.run.abort()
	}
	if name == "Claude Code" {
		limitHeaders(w, owner)
		st.begin = func() { limitHeaders(w, owner) }
	}
	st.run.mu.Lock()
	st.req.interactive = st.run.tui
	st.run.mu.Unlock()
}
