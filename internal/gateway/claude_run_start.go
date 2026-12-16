package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/bridge/bridgesid"
	"github.com/yetone/magpie/internal/bridge/claudetui"
	"github.com/yetone/magpie/internal/gateway/backend"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/provider"
)

func callbackBaseURL() string {
	a := Addr()
	host, port, ok := strings.Cut(a, ":")
	if !ok {
		return "http://" + a
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	return "http://" + host + ":" + port
}

// from, when set, is the conversation's session a run let go past claude.IdleMost
// saved (unshelve): Claude Code goes on with it, told only the messages
// since. One that can't go on from it is let go with the session, and a
// new Claude Code is told the whole conversation: Claude Code that can't
// load a session ("No conversation found with session ID") exits before it
// reads its input, and the turn was answered 502 "Claude Code ended"
// (FrierenF on Discord).
func (b *subscriptionBridge) start(ctx context.Context, req *Request, model, configDir, owner string, from *claude.SavedSession) (*subscriptionRun, <-chan ir.Event, error) {
	run, events, err := b.startTrusted(ctx, req, model, configDir, owner, from)
	var noStart *claude.TUINoStart
	if errors.As(err, &noStart) {
		// never tried again as -p (claude.TUIErr)
		err := claude.TUIErr("Claude Code's interactive mode didn't start: " + err.Error())
		if noStart.Asked {
			// a question Claude Code asks the same under every account:
			// no account's fault, and the next isn't asked. A 502 was
			// asked of each account in turn, each waiting out its 45s
			// (@ahz2ygnhjmIJ0E0 on X)
			return nil, nil, &claude.TUIRefusal{Err: err}
		}
		return nil, nil, err
	}
	var full *claude.Full
	var refused *claude.CLISchemaRefused
	var tui *claude.TUIRefusal
	if err != nil && (from != nil || req.replayed) && !errors.As(err, &full) && !errors.As(err, &refused) && !errors.As(err, &tui) && ctx.Err() == nil {
		log.Printf("claude: Claude Code could not go on from the conversation's saved session (%v); a new one is told the whole conversation", err)
		req.branch, req.told = nil, true
		return b.startTrusted(ctx, req, model, configDir, owner, nil)
	}
	return run, events, err
}

// startTrusted is startRun, run again in magpie's own folder when the
// caller's is one the user hasn't trusted in their own Claude Code, which
// only they answer: told the caller's folder (envElsewhere), the turn is
// answered. It was a 502, which a Claude Code client asks again and
// again, so the turn hung (lwjef on X).
func (b *subscriptionBridge) startTrusted(ctx context.Context, req *Request, model, configDir, owner string, from *claude.SavedSession) (*subscriptionRun, <-chan ir.Event, error) {
	run, events, err := b.startRun(ctx, req, model, configDir, owner, from)
	var untrusted *claude.TUIUntrusted
	if !errors.As(err, &untrusted) || ctx.Err() != nil {
		return run, events, err
	}
	// passed over from now on (passedOver): this run, and the next,
	// aren't in the caller's folder. The conversation's session, kept
	// (startRun), is gone on with there when it is magpie's folder's: a
	// run started anew replayed the whole conversation once in each
	// folder (sleepy_shibe on Discord)
	b.untrusted.Store(untrusted.Key, time.Now())
	log.Printf("claude: Claude Code asks whether to trust %s, which its user hasn't; the run goes in magpie's own folder, told the caller's", untrusted.Dir)
	return b.startRun(ctx, req, model, configDir, owner, from)
}

// untrustedHere is whether a run in the caller's folder work goes in
// magpie's own instead: in the interactive mode under the account Claude
// Code is signed in to, Claude Code would ask whether to trust it, which
// only the user answers. It is decided for each run as Claude Code
// decides it (claude.Trusts), before the run, so a conversation whose
// session is in magpie's folder goes on with it there instead of being
// replayed in the caller's, asked about and replayed again in magpie's
// every time passedOver's 10 minutes were up (sleepy_shibe on Discord),
// and a folder the user trusts since is run in from the next turn on.
// A folder Claude Code asked about lately all the same stays passed
// over, as one is while the user's answers can't be read.
func (b *subscriptionBridge) untrustedHere(req *Request, binary claude.CLI, configDir, work string) bool {
	if b.passedOver(configDir, work) {
		return true
	}
	if configDir != "" || claudePrintWhy(req, binary) != "" {
		// a saved account's folder is magpie's, which answers yes, and
		// claude -p asks nothing
		return false
	}
	trusted, err := claude.Trusts(work)
	if err != nil {
		log.Printf("claude: whether Claude Code trusts the caller's folder is unknown (%v); the run goes there", claude.LogSafe(err.Error()))
		return false
	}
	if !trusted {
		log.Printf("claude: Claude Code hasn't been told to trust %s; the run goes in magpie's own folder, told the caller's", claude.LogSafe(work))
	}
	return !trusted
}

// startRun is start's Claude Code, from the saved session from when set.
func (b *subscriptionBridge) startRun(ctx context.Context, req *Request, model, configDir, owner string, from *claude.SavedSession) (*subscriptionRun, <-chan ir.Event, error) {
	if from != nil && from.Unpasted {
		// a branch of a claude -p run started for a message the
		// interactive mode didn't take goes on as -p, as the run's next
		// turns do (resume): a new interactive run was told the whole
		// conversation and pasted that message again (#7616). Marked
		// before the folder is chosen: -p asks nothing about the
		// caller's folder (untrustedHere), so the branch runs where the
		// -p run did and keeps its session.
		asUnpasted(req)
	}
	binary, err := claude.Binary()
	if err != nil {
		return nil, nil, err
	}
	exe, err := binary.Exe()
	if err != nil {
		return nil, nil, err
	}
	// a place among the Claude Code processes this machine holds (#2956),
	// freed as the process exits, or here if it never starts
	room, err := claudeRoom.take(ctx, "a Claude Code run on "+model)
	if err != nil {
		return nil, nil, err
	}
	launched := false
	defer func() {
		if !launched {
			room(false)
		}
	}()
	b.sweep.Do(func() {
		go func() {
			claude.SweepBridgeProjects(claude.ConfigDir(), os.TempDir())
			claude.SweepBridgeTemps(os.TempDir())
			b.sweepRunSessions(claude.ConfigDir())
		}()
	})
	tmp, err := os.MkdirTemp("", "magpie-claude-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(tmp) }

	tools := bridgeTools(req)
	toolsPath := filepath.Join(tmp, "tools.json")
	toolBytes, _ := json.Marshal(tools)
	if err := os.WriteFile(toolsPath, toolBytes, 0o600); err != nil {
		cleanup()
		return nil, nil, err
	}

	// the token lets the helper's calls in without a gateway key
	// (ownCallback), so it is handed over in a file of the run's own, which
	// only this user reads, never on Claude Code's command line, which every
	// user of the computer can list
	token := backend.RandomToken()
	callbackPath := filepath.Join(tmp, "callback")
	if err := os.WriteFile(callbackPath, []byte(callbackBaseURL()+claude.MCPPath+token), 0o600); err != nil {
		cleanup()
		return nil, nil, err
	}
	// the interactive mode's first message waits for the file the tool
	// server writes once Claude Code has listed its tools (MinhuWang on X)
	mcpConfig, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{
		"magpie": map[string]any{"command": exe, "args": []string{claudetui.MCPCommand, callbackPath, toolsPath, filepath.Join(tmp, "listed")}},
	}})
	args := claude.CLIArgs(claude.RunName(model), string(mcpConfig), req.Effort, req.WebSearch)
	if req.ThinkOff {
		// the client turned thinking off, as Claude Code's auto mode
		// classifier and its small asks do: a run at Claude Code's own
		// default thought before its 64-token verdict, thousands of output
		// tokens a check on the subscription (0xAncientTwo)
		args = append(args, "--thinking", "disabled")
	}
	// in the caller's own folder when it says which it is and it is one
	// here (clientWorkDir): Claude Code tells the model the folder it runs
	// in as its working directory, and a model told magpie's folder wrote
	// the caller's files there, through tools that run in the caller's
	work := ""
	if binary.Wsl == nil {
		work = clientWorkDir(req)
		if work != "" && b.untrustedHere(req, binary, configDir, work) {
			work = ""
		}
	}
	client := work != ""
	if !client {
		work, err = claude.WorkDir()
		named, inTurns := clientNamedWorkPlace(req)
		req.envElsewhere = named != ""
		req.envInTurns = inTurns
		req.envDir = named
		// a caller on another computer that names no folder: Claude Code's
		// environment is this computer's, and the tools run on the
		// caller's (packinggoods on Discord: a Mac client of a Windows
		// gateway had its commands wrapped in PowerShell)
		req.envUnknown = !req.envElsewhere && req.remoteCaller
	}
	if req.leanPrompt {
		// in a file of the run's own: instructions can be longer than
		// Windows lets a command line be
		systemPath := filepath.Join(tmp, "system.md")
		if err := os.WriteFile(systemPath, []byte(leanSystem(req)), 0o600); err != nil {
			cleanup()
			return nil, nil, err
		}
		args = append(args, "--system-prompt-file", binary.File(systemPath))
	}
	// set below for a run that appends them: a request asked again
	// starts anew
	req.appendPrompt = false
	var sessions []string
	switch {
	case err != nil:
		// a run of its own folder answers all the same, its prompt only
		// read from the cache as far as Claude Code's own part
		log.Printf("claude: working in a folder of the run's own: %v", err)
		work = tmp
	case binary.Wsl == nil:
		// its session is kept on disk, for a turn after it is let go to
		// go on with it (claude.Sessions)
		sessions = claude.Sessions(configDir, work)
		args = slices.DeleteFunc(args, func(a string) bool { return a == "--no-session-persistence" })
		// a caller's folder keeps its own sessions beside the runs': only
		// the runs' are swept there, known by their ids (bridgesid)
		b.sweepSessions(sessions, client)
	}
	// kept is the session from was, for startTrusted to go on with in
	// magpie's folder when Claude Code asks about the caller's
	kept := false
	if from != nil {
		defer func(from *claude.SavedSession) {
			if !kept {
				from.Discard() // unless the run took it
			}
		}(from)
		if sessions == nil || !slices.Equal(from.Sessions, sessions) || !from.Saved() {
			from = nil
		}
	}
	if from != nil && from == req.branch && !from.TUI && wantTUI(req) {
		// a branch of a -p run's session, made before the interactive
		// mode was turned on: -p's prompt isn't the interactive mode's,
		// so the cache has nothing of it; a new interactive Claude Code
		// is told the whole conversation, never a -p run
		log.Printf("claude: a branch of a claude -p run's session goes to a new interactive Claude Code, told the whole conversation")
		from, req.branch = nil, nil
	}
	if from != nil && (from.Cut != "" || len(from.CutCalls) > 0) {
		// a branch is a copy of the run's session as far as the reply
		// that made the calls, a session of its own: Claude Code's
		// interactive mode doesn't take --resume-session-at, and resumes
		// the whole session (Claude Code 2.1.316), so the branch was -p,
		// and its prompt not the one the run's interactive mode had
		// cached (bbfatx on X)
		cutter, how := claude.CutSession, "tool results another request answered first go on in a branch of their run's session, told from the results"
		if from.CutBefore {
			cutter, how = claude.CutSessionBefore, "a side request that sends the conversation whole, without the calls its run still waits on, goes on in a branch of that run's session, cut before them"
		}
		var sid string
		var err error
		if from.Cut == "" {
			sid, err = claude.CutSessionBeforeCalls(from.Sessions, from.Session, from.CutCalls)
		} else {
			sid, err = cutter(from.Sessions, from.Session, from.Cut)
		}
		if err != nil {
			log.Printf("claude: a branch of a run's session couldn't be cut (%v); a new Claude Code is told the whole conversation", err)
			from, req.branch = nil, nil
		} else {
			log.Printf("claude: %s (%d messages)", how, len(from.Since))
			from.Mu.Lock()
			from.Session, from.Cut, from.CutCalls, from.CutBefore, from.Gone = sid, "", nil, false, false
			from.Mu.Unlock()
		}
	}
	// The interactive mode's caller instructions go after Claude Code's own
	// system prompt (appendsPrompt), in the block Claude Code marks for the
	// cache itself, for every run of a conversation: a session resumed
	// (saved, branched or a replayed transcript) has them as its run did,
	// the file given again, since a session keeps no system prompt.
	if from != nil {
		req.appendPrompt = from.Appended && !req.leanPrompt && req.clientCache == nil
	} else {
		req.appendPrompt = appendsPrompt(req, binary)
	}
	req.replayed = false
	if from == nil {
		user, _ := claude.OwnerAccount(owner)
		req.cacheTTL = runTTLForAccount(req, os.Environ(), user)
	}
	if from == nil && !req.told && sessions != nil && claudePrintWhy(req, binary) == "" {
		// the interactive mode is given the conversation as Claude Code's
		// own transcript, and typed its last turn (replaySession)
		if from = replaySession(sessions, work, model, req); from != nil {
			req.replayed = true
			defer from.Discard() // unless the run took it
		}
	}
	var fromLen int64
	if from != nil {
		args = append(args, "--resume", from.Session)
		fromLen = from.Size()
	} else {
		// a session of the bridge's names itself so (bridgesid): the
		// local-session readers leave it out, as the gateway counts its
		// calls already (iwinux on X: each call listed twice, once as
		// Claude Code's local session)
		args = append(args, "--session-id", bridgesid.New())
	}
	if from == nil && hasReply(req.Messages) {
		// no run had the conversation: this one is told it whole, in one
		// message, its earlier turns marked as such (renderClaudePrompt)
		log.Printf("claude: a new Claude Code is told the whole conversation: %d messages, %d images, the last turn marked as the one to answer", len(req.Messages), claude.CountImages(req.Messages))
	}
	if req.appendPrompt {
		// pasted, the caller's instructions lose their cache mark (the
		// paste is one text), and every new run wrote them to the cache
		// anew: Claude Code's auto mode classifier, 80k tokens an ask with
		// 1,197 read (#2432), and a conversation's turn after a one-off
		// first one, or after a client changed a reply, 7,290 written and
		// 1,273 read of 8,565 (m4rs0n on Discord). After Claude Code's
		// own system prompt they are in the block it marks itself, which
		// every run under the same instructions sends the same; a file of
		// the run's own, as a lean run's
		appendPath := filepath.Join(tmp, "append.md")
		req.appendPrompt = true
		if err := os.WriteFile(appendPath, []byte(leanSystem(req)), 0o600); err != nil {
			cleanup()
			return nil, nil, err
		}
		args = append(args, "--append-system-prompt-file", binary.File(appendPath))
	}
	req.clientCache.Selected(from == nil)
	var prompt []map[string]any
	var prefix claude.CachePrefix
	if from != nil {
		// the session's first message has the marks it was started with:
		// its cache is kept as long as before, whatever the pick is now
		prefix = from.CachePrefix
		prompt = renderClaudeTurn(req.Messages[len(req.Messages)-len(from.Since):], req.Tools)
	} else {
		prompt, err = renderClaudePrompt(req)
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		if req.clientCache != nil {
			prefix = claude.PromptCachePrefix(prompt)
		}
		prefix.Ttl = req.cacheTTL
	}
	// Claude Code's interactive mode unless the user turned it off
	// (claudeTUI): the shim (claudetui) is handed the -p arguments, and
	// runs them interactively. A run it can't take is refused, never made
	// -p: a refused request never ran, and isn't the last run
	tui, code := claudeTUI(req, binary)
	if !tui && code != "off" && code != "no-shim" && code != claude.ThirdPartyCode && code != claude.UnpastedCode && code != claude.CacheMarksCode {
		cleanup()
		return nil, nil, &claude.TUIRefusal{Err: claude.TUIErr(claudeNotTUIWhy(req, binary))}
	}
	// the interactive mode's start takes its turn (tuiStarts); held till
	// this run has been started and answered, and given back however this
	// goes
	turn := func() {}
	if tui {
		release, err := claude.TUIStartTurn(ctx, "a Claude Code run on "+model)
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		turn = release
	}
	defer turn()
	// a schema is the request's, of any size: -p is given one that fits
	// a command line there (claude.StartValueMax), and a larger one with its
	// initialize (initSchema), as the Agent SDK hands it over; Linux
	// refuses to start a program with an argument over 128KiB, "argument
	// list too long" (#6848). The interactive mode is given none: its
	// answer tool has the schema, in the run's tools file
	var initSchema json.RawMessage
	if schema := claude.CLISchema(req.Format.AnswerSchema()); len(schema) > 0 && !tui {
		if len(schema) <= claude.StartValueMax {
			args = append(args, "--json-schema", string(schema))
		} else {
			// an initialize's schema Claude Code can't use is passed
			// over, structured output off with no word of it (a real
			// 2.1.316), where the flag's exits; it is checked here, a
			// 400 as the flag's is (#3036)
			if _, err := claude.CompileAnswerSchema(schema); err != nil {
				cleanup()
				return nil, nil, &claude.CLISchemaRefused{Msg: "Claude Code can't use the request's JSON schema: " + err.Error()}
			}
			initSchema = schema
		}
	}
	claude.NoteRun(code)
	claude.NoteEntry(ctx, tui, code)
	var cmd *exec.Cmd
	if tui {
		if cmd, err = binary.TUICommand(context.Background(), args...); err != nil {
			cleanup()
			return nil, nil, err
		}
	} else {
		cmd = binary.Command(context.Background(), args...)
	}
	cmd.Dir = work
	env, err := binary.Proxied(ctx, claude.RunEnv(os.Environ(), prefix.RunTTL()))
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	if req.clientCache != nil && !tui {
		// the client's marks take the place of Claude Code's own; the
		// interactive mode is pasted the words without them, and keeps
		// its own (claude.ClientCache.pasted)
		env = append(env, "DISABLE_PROMPT_CACHING=1")
	}
	if len(req.Safeguards) > 0 {
		env = append(env, "ANTHROPIC_BETAS="+req.SafeguardBeta)
	}
	// The interactive mode's Claude Code reads CLAUDE_CODE_EXTRA_BODY from
	// its own environment, which apply_flag_settings or a --settings file
	// rewritten don't reach once it runs: the run is given the safeguards
	// here, and a file (guard) its tap puts each later turn's in every
	// request from (claudetui.GuardEnv, setSafeguards), with the effort a
	// later turn asks (setTUIEffort): every run has the file, safeguards
	// or not. A client's cache tail isn't added to Claude Code's own
	// marks, which it keeps (claude.ClientCache.pasted).
	guard := ""
	if tui {
		if len(req.Safeguards) > 0 {
			env = append(env, "CLAUDE_CODE_EXTRA_BODY="+claude.ExtraBody(claude.StartSafeguards(req.Safeguards), ""))
		}
		guard = filepath.Join(tmp, "guard.json")
		if claude.WriteGuard(guard, claude.GuardBody(req.Safeguards, "")) == nil {
			env = append(env, claudetui.GuardEnv+"="+guard)
		} else {
			guard = ""
		}
	}
	if tui && (!client || configDir != "") {
		// a folder of magpie's, or an account folder of magpie's whose
		// Claude Code no one else runs: asked whether to trust it, the
		// shim says yes; in the user's own account a caller's folder is
		// theirs to answer for, and the run goes in magpie's
		// (startTrusted)
		env = append(env, claudetui.TrustEnv+"=1")
	}
	env = append(env, claude.BypassEnv(tui, configDir)...)
	if tui && !client {
		// a saved account's run in magpie's folder is never asked (#4830)
		claude.TrustWork(binary, configDir, work)
	} else if tui {
		// nor is one in the caller's folder (@ahz2ygnhjmIJ0E0 on X)
		claude.TrustCaller(binary, configDir, work)
	}
	cmd.Env = binary.Env(binary.AsRoot(env), configDir)
	if tui {
		cmd.Env = binary.TUIEnv(cmd.Env, configDir)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	// Claude Code's output comes through pipes of the run's own, not
	// cmd.StdoutPipe's, which Wait closes as Claude Code exits: what it
	// wrote last, or the reading under way as it was stopped, failed
	// "file already closed", and the client heard that for an error.
	stdout, stdoutW, err := os.Pipe()
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	stderr, stderrW, err := os.Pipe()
	if err != nil {
		_, _ = stdout.Close(), stdoutW.Close()
		cleanup()
		return nil, nil, err
	}
	cmd.Stdout, cmd.Stderr = stdoutW, stderrW

	run := &subscriptionRun{bridge: b, token: token, model: model, cmd: cmd, tmp: tmp, schema: len(req.Format.AnswerSchema()) > 0, pending: map[string]chan claude.MCPToolResult{}, stdin: stdin, effort: req.Effort, sessions: sessions, started: time.Now()}
	run.owner.Store(&owner)
	run.names = claude.BridgeNames(req.Tools)
	run.safeguardBeta = req.SafeguardBeta
	run.clientMarks = req.clientCache != nil
	run.lean = req.leanPrompt
	run.appended = req.appendPrompt
	run.tui = tui
	run.unpasted = !tui && code == claude.UnpastedCode
	run.cachePrefix = prefix
	if tui {
		run.safeguards = bytes.Clone(req.Safeguards)
		run.guard = guard
	}
	run.ownEffort = req.Effort
	run.allowed = allowedTools(req)
	if user, _ := claude.OwnerAccount(owner); user != "" {
		run.loginVersion = provider.ClaudeLoginVersion(user)
	}
	// A caller may abandon a turn after receiving tool_use. Do not leave the
	// parked Claude process and MCP request alive forever.
	run.timer = time.AfterFunc(claude.RunTimeout, func() { run.abortFor("it waited as long as it may") })
	run.ends = time.Now().Add(claude.RunTimeout)
	segment := run.attach()
	b.mu.Lock()
	b.runs[token] = run
	b.mu.Unlock()
	addCallback(token)

	run.outputs = []*os.File{stdout, stderr}
	run.reading.Add(2)
	run.room = room
	if req.runTold != nil {
		req.runTold(run)
	}
	err = run.launch()
	launched = err == nil
	_, _ = stdoutW.Close(), stderrW.Close() // Claude Code has its own
	if err != nil {
		_, _ = stdout.Close(), stderr.Close()
		b.removeRun(run)
		return nil, nil, err
	}
	go func() {
		defer run.reading.Done()
		_, _ = io.Copy(&lockedWriter{run: run}, io.LimitReader(stderr, 1<<20))
		_, _ = io.Copy(io.Discard, stderr)
	}()
	go func() {
		defer run.reading.Done()
		run.readOutput(stdout)
	}()

	if len(req.Safeguards) > 0 || from != nil || run.clientMarks || tui || initSchema != nil {
		// Initialize the SDK before applying settings. Send the potentially
		// large context over stdin rather than an environment entry. A
		// Claude Code resumed from a saved session answers it only once
		// it has loaded the session, and one that can't exits instead
		// (start tells a new one the whole conversation): told the turn
		// first, it ended with no reply.
		// The interactive mode's helper answers it once Claude Code shows
		// its prompt, and ends saying why when it doesn't in
		// claudetui.ReadyWait: the wait is longer. 10s ended the helper
		// as it waited, and every try of the turn was answered 502 with
		// no reason (#4504).
		wait := claude.ControlWait
		if tui {
			wait = claude.TuiInitWait
		}
		hello := map[string]any{"subtype": "initialize"}
		if initSchema != nil {
			hello["jsonSchema"] = initSchema
		}
		if err := run.cliControlWithin(ctx, hello, wait); err != nil {
			run.abort()
			if tui && client && configDir == "" && run.saidOnEnd(claudetui.Untrusted) {
				kept = true
				return nil, nil, &claude.TUIUntrusted{Key: configDir + "\x00" + work, Dir: work, Err: err}
			}
			var unanswered *claude.ControlUnanswered
			if tui && errors.As(err, &unanswered) {
				// the helper hung: the turn fails (start)
				return nil, nil, &claude.TUINoStart{Err: err}
			}
			if tui && run.saidOnEnd("claude-tui: ") && !run.saidOnEnd(claudetui.EndedEarly) {
				// the helper ended saying why Claude Code didn't come up,
				// and Claude Code hadn't ended itself, as one that can't
				// load the session does: a new one told the whole
				// conversation waited out the same 45s, and the turn was
				// answered 502 after twice that (sowhynot)
				return nil, nil, &claude.TUINoStart{Err: err, Asked: run.saidOnEnd(claudetui.Unanswered)}
			}
			return nil, nil, err
		}
	}
	if err := run.setSafeguards(req); err != nil {
		run.abort()
		return nil, nil, err
	}
	if from != nil {
		// the session is the run's now: its file goes when the run does,
		// unless the run is shelved in turn; a branch's is the copy cut
		// for it
		from.Taken()
		key, since := nextTurn(req, owner)
		// A tool branch may start partway through the turn. Its initial
		// file length is a checkpoint only for the suffix it actually serves.
		if req.replayed || len(since) != len(from.Since) {
			key = ""
		}
		lines, seq := from.SavedLines()
		run.mu.Lock()
		run.backKey = key
		run.sessionID, run.fromLen = from.Session, fromLen
		run.fromKey = from.Key
		run.inherit(lines, seq)
		run.mu.Unlock()
	}
	line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": prompt}})
	if err := run.tell(line); err != nil {
		run.abort()
		return nil, nil, err
	}
	return run, segment, nil
}

// launch starts the run's agent, to end with all it starts.
func (r *subscriptionRun) launch() error {
	t, err := proc.StartTree(r.cmd)
	if err != nil {
		return err
	}
	exited := make(chan struct{})
	r.mu.Lock()
	r.tree, r.exited = t, exited
	r.mu.Unlock()
	started := time.Now()
	mode := "claude -p"
	if r.tui {
		mode = "interactive mode"
	}
	log.Printf("claude: Claude Code pid %d started, a run on %s (%s)", r.pid(), r.model, mode)
	go func() {
		err := t.Wait()
		how := "exited"
		if err != nil {
			how = err.Error()
		}
		log.Printf("claude: Claude Code pid %d (%s, %s) ended after %s (%s), %d MiB resident at most", r.pid(), r.model, mode, time.Since(started).Round(time.Second), how, proc.PeakRSS(r.cmd)>>20)
		r.drain()
		// exited closes under mu, which abort reads it under: a run it
		// counts as leaving the room is one whose room is freed here
		r.mu.Lock()
		r.exit = err
		close(exited)
		room, left := r.room, r.roomLeft
		r.room = nil
		r.mu.Unlock()
		if room != nil {
			room(left)
		}
		if err := r.schemaEnded(); err != nil {
			r.emit(ir.Event{Kind: ir.KError, Text: err.Error(), Status: http.StatusBadRequest})
		} else if r.waitingOnReply() {
			// it ended with a request waiting on it and nothing of the
			// reply begun (a reply begun is readOutput's): closed as it
			// was, the segment went as an answer of nothing. Its exit
			// and stderr say why, the interactive helper's its deadline
			r.emit(ir.Event{Kind: ir.KError, Text: "Claude Code " + r.endedBefore("answered").Error(), Status: http.StatusBadGateway})
		}
		r.finish()
	}()
	return nil
}

// tell writes line to Claude Code's input. Wait closes that input as
// Claude Code exits, and a write after it failed "write |1: file already
// closed", which said nothing of why: one Claude Code no longer reads says
// how it ended, or that magpie ended it, and the last it wrote to stderr —
// the cause comes last, after any warnings before it.
func (r *subscriptionRun) tell(line []byte) error {
	// one magpie ended is not written to: until Wait has reaped it, its
	// input still takes a write, which no one will read
	r.mu.Lock()
	killed := r.killed
	r.mu.Unlock()
	if killed {
		return r.whyEnded()
	}
	_, err := r.stdin.Write(append(line, '\n'))
	if err == nil {
		return nil
	}
	r.mu.Lock()
	exited := r.exited
	r.mu.Unlock()
	if exited == nil {
		return err
	}
	select {
	case <-exited:
	case <-time.After(claude.OutputDrain + time.Second):
		return err
	}
	return r.whyEnded()
}
