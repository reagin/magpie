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
	rs := &runStart{b: b, ctx: ctx, req: req, model: model, configDir: configDir, owner: owner, from: from}
	if rs.findCLI() {
		return rs.r0, rs.r1, rs.r2
	}
	defer func() {
		if !rs.launched {
			rs.room(false)
		}
	}()
	if rs.writeTools() {
		return rs.r0, rs.r1, rs.r2
	}
	if rs.commandLine() {
		return rs.r0, rs.r1, rs.r2
	}
	if rs.workFolder() {
		return rs.r0, rs.r1, rs.r2
	}
	if rs.from != nil {
		defer func(from *claude.SavedSession) {
			if !rs.kept {
				from.Discard() // unless the run took it
			}
		}(rs.from)
		if rs.sessions == nil || !slices.Equal(rs.from.Sessions, rs.sessions) || !rs.from.Saved() {
			rs.from = nil
		}
	}
	rs.branch()
	rs.systemPrompt()
	if rs.from == nil && !req.told && rs.sessions != nil && claudePrintWhy(req, rs.binary) == "" {
		// the interactive mode is given the conversation as Claude Code's
		// own transcript, and typed its last turn (replaySession)
		if rs.from = replaySession(rs.sessions, rs.work, model, req); rs.from != nil {
			req.replayed = true
			defer rs.from.Discard() // unless the run took it
		}
	}
	if rs.resume() {
		return rs.r0, rs.r1, rs.r2
	}
	if rs.renderPrompt() {
		return rs.r0, rs.r1, rs.r2
	}
	if rs.interactive() {
		return rs.r0, rs.r1, rs.r2
	}
	defer rs.turn()
	if rs.schemaArg() {
		return rs.r0, rs.r1, rs.r2
	}
	if rs.command() {
		return rs.r0, rs.r1, rs.r2
	}
	if rs.pipes() {
		return rs.r0, rs.r1, rs.r2
	}
	rs.newRun()
	if rs.launch() {
		return rs.r0, rs.r1, rs.r2
	}
	if rs.initialize() {
		return rs.r0, rs.r1, rs.r2
	}
	if rs.beginTurn() {
		return rs.r0, rs.r1, rs.r2
	}
	return rs.run, rs.segment, nil
}

// runStart is one Claude Code run being started: what start asked for,
// and what each step readies for the run.
type runStart struct {
	// what startRun was given
	b         *subscriptionBridge
	ctx       context.Context
	req       *Request
	model     string
	configDir string
	owner     string
	from      *claude.SavedSession

	// kept is the session from was, for startTrusted to go on with in
	// magpie's folder when Claude Code asks about the caller's
	kept bool

	// what it returns, once a step ends it (answer)
	r0 *subscriptionRun
	r1 <-chan ir.Event
	r2 error

	// set by findCLI
	binary claude.CLI
	err    error
	exe    string
	room   func(left bool)

	// set by writeTools
	tmp       string
	cleanup   func()
	toolsPath string

	// set by commandLine
	token string
	args  []string

	// set by workFolder
	client   bool
	sessions []string

	// in the caller's own folder when it says which it is and it is one
	// here (clientWorkDir): Claude Code tells the model the folder it runs
	// in as its working directory, and a model told magpie's folder wrote
	// the caller's files there, through tools that run in the caller's
	work string

	// set by resume
	fromLen int64

	// set by renderPrompt
	prefix claude.CachePrefix
	prompt []map[string]any

	// set by interactive
	tui  bool
	code string
	turn func()

	// a schema is the request's, of any size: -p is given one that fits
	// a command line there (claude.StartValueMax), and a larger one with its
	// initialize (initSchema), as the Agent SDK hands it over; Linux
	// refuses to start a program with an argument over 128KiB, "argument
	// list too long" (#6848). The interactive mode is given none: its
	// answer tool has the schema, in the run's tools file
	initSchema json.RawMessage

	// set by command
	cmd *exec.Cmd

	// The interactive mode's Claude Code reads CLAUDE_CODE_EXTRA_BODY from
	// its own environment, which apply_flag_settings or a --settings file
	// rewritten don't reach once it runs: the run is given the safeguards
	// here, and a file (guard) its tap puts each later turn's in every
	// request from (claudetui.GuardEnv, setSafeguards), with the effort a
	// later turn asks (setTUIEffort): every run has the file, safeguards
	// or not. A client's cache tail isn't added to Claude Code's own
	// marks, which it keeps (claude.ClientCache.pasted).
	guard string

	// set by pipes
	stdin   io.WriteCloser
	stdout  *os.File
	stdoutW *os.File
	stderr  *os.File
	stderrW *os.File

	// set by newRun
	run *subscriptionRun

	// set by launch
	segment  chan ir.Event
	launched bool
}

// answer keeps what startRun returns, for a step that ends it.
func (rs *runStart) answer(r0 *subscriptionRun, r1 <-chan ir.Event, r2 error) bool {
	rs.r0, rs.r1, rs.r2 = r0, r1, r2
	return true
}

// findCLI finds Claude Code and takes a place among the Claude Code
// processes this machine holds; a branch of a claude -p run is marked
// first to go on as -p.
func (rs *runStart) findCLI() bool {
	ctx, req, model := rs.ctx, rs.req, rs.model
	if rs.from != nil && rs.from.Unpasted {
		// a branch of a claude -p run started for a message the
		// interactive mode didn't take goes on as -p, as the run's next
		// turns do (resume): a new interactive run was told the whole
		// conversation and pasted that message again (#7616). Marked
		// before the folder is chosen: -p asks nothing about the
		// caller's folder (untrustedHere), so the branch runs where the
		// -p run did and keeps its session.
		asUnpasted(req)
	}
	rs.binary, rs.err = claude.Binary()
	if rs.err != nil {
		return rs.answer(nil, nil, rs.err)
	}
	rs.exe, rs.err = rs.binary.Exe()
	if rs.err != nil {
		return rs.answer(nil, nil, rs.err)
	}
	// a place among the Claude Code processes this machine holds (#2956),
	// freed as the process exits, or here if it never starts
	rs.room, rs.err = claudeRoom.take(ctx, "a Claude Code run on "+model)
	if rs.err != nil {
		return rs.answer(nil, nil, rs.err)
	}
	return false
}

// writeTools sweeps what earlier runs left, once, makes the run's own
// folder and writes there the tools its MCP helper lists.
func (rs *runStart) writeTools() bool {
	b, req := rs.b, rs.req
	b.sweep.Do(func() {
		go func() {
			claude.SweepBridgeProjects(claude.ConfigDir(), os.TempDir())
			claude.SweepBridgeTemps(os.TempDir())
			b.sweepRunSessions(claude.ConfigDir())
		}()
	})
	rs.tmp, rs.err = os.MkdirTemp("", "magpie-claude-")
	if rs.err != nil {
		return rs.answer(nil, nil, rs.err)
	}
	rs.cleanup = func() { _ = os.RemoveAll(rs.tmp) }

	tools := bridgeTools(req)
	rs.toolsPath = filepath.Join(rs.tmp, "tools.json")
	toolBytes, _ := json.Marshal(tools)
	if err := os.WriteFile(rs.toolsPath, toolBytes, 0o600); err != nil {
		rs.cleanup()
		return rs.answer(nil, nil, err)
	}
	return false
}

// commandLine hands the MCP helper its callback in a file only this user
// reads, and puts together Claude Code's arguments.
func (rs *runStart) commandLine() bool {
	req, model := rs.req, rs.model
	exe, tmp, cleanup, toolsPath := rs.exe, rs.tmp, rs.cleanup, rs.toolsPath
	// the token lets the helper's calls in without a gateway key
	// (ownCallback), so it is handed over in a file of the run's own, which
	// only this user reads, never on Claude Code's command line, which every
	// user of the computer can list
	rs.token = backend.RandomToken()
	callbackPath := filepath.Join(tmp, "callback")
	if err := os.WriteFile(callbackPath, []byte(callbackBaseURL()+claude.MCPPath+rs.token), 0o600); err != nil {
		cleanup()
		return rs.answer(nil, nil, err)
	}
	// the interactive mode's first message waits for the file the tool
	// server writes once Claude Code has listed its tools (MinhuWang on X)
	mcpConfig, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{
		"magpie": map[string]any{"command": exe, "args": []string{claudetui.MCPCommand, callbackPath, toolsPath, filepath.Join(tmp, "listed")}},
	}})
	rs.args = claude.CLIArgs(claude.RunName(model), string(mcpConfig), req.Effort, req.WebSearch)
	if req.ThinkOff {
		// the client turned thinking off, as Claude Code's auto mode
		// classifier and its small asks do: a run at Claude Code's own
		// default thought before its 64-token verdict, thousands of output
		// tokens a check on the subscription (0xAncientTwo)
		rs.args = append(rs.args, "--thinking", "disabled")
	}
	return false
}

// workFolder picks the folder the run works in, the caller's when Claude
// Code trusts it, else one of magpie's, and the sessions kept there; a
// lean run's instructions go in a file.
func (rs *runStart) workFolder() bool {
	b, req, configDir := rs.b, rs.req, rs.configDir
	binary, tmp, cleanup := rs.binary, rs.tmp, rs.cleanup
	if binary.Wsl == nil {
		rs.work = clientWorkDir(req)
		if rs.work != "" && b.untrustedHere(req, binary, configDir, rs.work) {
			rs.work = ""
		}
	}
	rs.client = rs.work != ""
	if !rs.client {
		rs.work, rs.err = claude.WorkDir()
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
			return rs.answer(nil, nil, err)
		}
		rs.args = append(rs.args, "--system-prompt-file", binary.File(systemPath))
	}
	// set below for a run that appends them: a request asked again
	// starts anew
	req.appendPrompt = false
	switch {
	case rs.err != nil:
		// a run of its own folder answers all the same, its prompt only
		// read from the cache as far as Claude Code's own part
		log.Printf("claude: working in a folder of the run's own: %v", rs.err)
		rs.work = tmp
	case binary.Wsl == nil:
		// its session is kept on disk, for a turn after it is let go to
		// go on with it (claude.Sessions)
		rs.sessions = claude.Sessions(configDir, rs.work)
		rs.args = slices.DeleteFunc(rs.args, func(a string) bool { return a == "--no-session-persistence" })
		// a caller's folder keeps its own sessions beside the runs': only
		// the runs' are swept there, known by their ids (bridgesid)
		b.sweepSessions(rs.sessions, rs.client)
	}
	return false
}

// branch fits a branch of a run's session to this run: a claude -p run's
// is dropped for the interactive mode, and one made for tool results is
// cut to a session of its own.
func (rs *runStart) branch() {
	req := rs.req
	if rs.from != nil && rs.from == req.branch && !rs.from.TUI && wantTUI(req) {
		// a branch of a -p run's session, made before the interactive
		// mode was turned on: -p's prompt isn't the interactive mode's,
		// so the cache has nothing of it; a new interactive Claude Code
		// is told the whole conversation, never a -p run
		log.Printf("claude: a branch of a claude -p run's session goes to a new interactive Claude Code, told the whole conversation")
		rs.from, req.branch = nil, nil
	}
	if rs.from != nil && (rs.from.Cut != "" || len(rs.from.CutCalls) > 0) {
		// a branch is a copy of the run's session as far as the reply
		// that made the calls, a session of its own: Claude Code's
		// interactive mode doesn't take --resume-session-at, and resumes
		// the whole session (Claude Code 2.1.316), so the branch was -p,
		// and its prompt not the one the run's interactive mode had
		// cached (bbfatx on X)
		cutter, how := claude.CutSession, "tool results another request answered first go on in a branch of their run's session, told from the results"
		if rs.from.CutBefore {
			cutter, how = claude.CutSessionBefore, "a side request that sends the conversation whole, without the calls its run still waits on, goes on in a branch of that run's session, cut before them"
		}
		var sid string
		var err error
		if rs.from.Cut == "" {
			sid, err = claude.CutSessionBeforeCalls(rs.from.Sessions, rs.from.Session, rs.from.CutCalls)
		} else {
			sid, err = cutter(rs.from.Sessions, rs.from.Session, rs.from.Cut)
		}
		if err != nil {
			log.Printf("claude: a branch of a run's session couldn't be cut (%v); a new Claude Code is told the whole conversation", err)
			rs.from, req.branch = nil, nil
		} else {
			log.Printf("claude: %s (%d messages)", how, len(rs.from.Since))
			rs.from.Mu.Lock()
			rs.from.Session, rs.from.Cut, rs.from.CutCalls, rs.from.CutBefore, rs.from.Gone = sid, "", nil, false, false
			rs.from.Mu.Unlock()
		}
	}
}

// systemPrompt decides whether the caller's instructions follow Claude
// Code's own system prompt, and how long a new run's prompt stays cached.
func (rs *runStart) systemPrompt() {
	req, owner := rs.req, rs.owner
	binary := rs.binary
	// The interactive mode's caller instructions go after Claude Code's own
	// system prompt (appendsPrompt), in the block Claude Code marks for the
	// cache itself, for every run of a conversation: a session resumed
	// (saved, branched or a replayed transcript) has them as its run did,
	// the file given again, since a session keeps no system prompt.
	if rs.from != nil {
		req.appendPrompt = rs.from.Appended && !req.leanPrompt && req.clientCache == nil
	} else {
		req.appendPrompt = appendsPrompt(req, binary)
	}
	req.replayed = false
	if rs.from == nil {
		user, _ := claude.OwnerAccount(owner)
		req.cacheTTL = runTTLForAccount(req, os.Environ(), user)
	}
}

// resume has Claude Code resume the session the run goes on from, or
// names a new one, and writes the instructions it appends to its system
// prompt to a file.
func (rs *runStart) resume() bool {
	req := rs.req
	binary, tmp, cleanup := rs.binary, rs.tmp, rs.cleanup
	if rs.from != nil {
		rs.args = append(rs.args, "--resume", rs.from.Session)
		rs.fromLen = rs.from.Size()
	} else {
		// a session of the bridge's names itself so (bridgesid): the
		// local-session readers leave it out, as the gateway counts its
		// calls already (iwinux on X: each call listed twice, once as
		// Claude Code's local session)
		rs.args = append(rs.args, "--session-id", bridgesid.New())
	}
	if rs.from == nil && hasReply(req.Messages) {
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
			return rs.answer(nil, nil, err)
		}
		rs.args = append(rs.args, "--append-system-prompt-file", binary.File(appendPath))
	}
	return false
}

// renderPrompt renders what Claude Code is told, the turn since its
// session or the whole conversation, and the cache marks of its first
// message.
func (rs *runStart) renderPrompt() bool {
	req := rs.req
	cleanup := rs.cleanup
	req.clientCache.Selected(rs.from == nil)
	if rs.from != nil {
		// the session's first message has the marks it was started with:
		// its cache is kept as long as before, whatever the pick is now
		rs.prefix = rs.from.CachePrefix
		rs.prompt = renderClaudeTurn(req.Messages[len(req.Messages)-len(rs.from.Since):], req.Tools)
	} else {
		rs.prompt, rs.err = renderClaudePrompt(req)
		if rs.err != nil {
			cleanup()
			return rs.answer(nil, nil, rs.err)
		}
		if req.clientCache != nil {
			rs.prefix = claude.PromptCachePrefix(rs.prompt)
		}
		rs.prefix.Ttl = req.cacheTTL
	}
	return false
}

// interactive picks Claude Code's interactive mode unless the user turned
// it off, refuses a request it can't take, and takes the interactive
// start's turn.
func (rs *runStart) interactive() bool {
	ctx, req, model := rs.ctx, rs.req, rs.model
	binary, cleanup := rs.binary, rs.cleanup
	// Claude Code's interactive mode unless the user turned it off
	// (claudeTUI): the shim (claudetui) is handed the -p arguments, and
	// runs them interactively. A run it can't take is refused, never made
	// -p: a refused request never ran, and isn't the last run
	rs.tui, rs.code = claudeTUI(req, binary)
	if !rs.tui && rs.code != "off" && rs.code != "no-shim" && rs.code != claude.ThirdPartyCode && rs.code != claude.UnpastedCode && rs.code != claude.CacheMarksCode {
		cleanup()
		return rs.answer(nil, nil, &claude.TUIRefusal{Err: claude.TUIErr(claudeNotTUIWhy(req, binary))})
	}
	// the interactive mode's start takes its turn (tuiStarts); held till
	// this run has been started and answered, and given back however this
	// goes
	rs.turn = func() {}
	if rs.tui {
		release, err := claude.TUIStartTurn(ctx, "a Claude Code run on "+model)
		if err != nil {
			cleanup()
			return rs.answer(nil, nil, err)
		}
		rs.turn = release
	}
	return false
}

// schemaArg gives claude -p the request's schema: on its command line, or
// with its initialize when too long for one.
func (rs *runStart) schemaArg() bool {
	req := rs.req
	cleanup, tui := rs.cleanup, rs.tui
	if schema := claude.CLISchema(req.Format.AnswerSchema()); len(schema) > 0 && !tui {
		if len(schema) <= claude.StartValueMax {
			rs.args = append(rs.args, "--json-schema", string(schema))
		} else {
			// an initialize's schema Claude Code can't use is passed
			// over, structured output off with no word of it (a real
			// 2.1.316), where the flag's exits; it is checked here, a
			// 400 as the flag's is (#3036)
			if _, err := claude.CompileAnswerSchema(schema); err != nil {
				cleanup()
				return rs.answer(nil, nil, &claude.CLISchemaRefused{Msg: "Claude Code can't use the request's JSON schema: " + err.Error()})
			}
			rs.initSchema = schema
		}
	}
	return false
}

// command makes Claude Code's command: its folder, and its environment
// with the proxy, safeguards and trust its mode needs.
func (rs *runStart) command() bool {
	ctx, req, configDir := rs.ctx, rs.req, rs.configDir
	binary, tmp, cleanup, client := rs.binary, rs.tmp, rs.cleanup, rs.client
	tui, code := rs.tui, rs.code
	claude.NoteRun(code)
	claude.NoteEntry(ctx, tui, code)
	if tui {
		if rs.cmd, rs.err = binary.TUICommand(context.Background(), rs.args...); rs.err != nil {
			cleanup()
			return rs.answer(nil, nil, rs.err)
		}
	} else {
		rs.cmd = binary.Command(context.Background(), rs.args...)
	}
	rs.cmd.Dir = rs.work
	var env []string
	env, rs.err = binary.Proxied(ctx, claude.RunEnv(os.Environ(), rs.prefix.RunTTL()))
	if rs.err != nil {
		cleanup()
		return rs.answer(nil, nil, rs.err)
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
	if tui {
		if len(req.Safeguards) > 0 {
			env = append(env, "CLAUDE_CODE_EXTRA_BODY="+claude.ExtraBody(claude.StartSafeguards(req.Safeguards), ""))
		}
		rs.guard = filepath.Join(tmp, "guard.json")
		if claude.WriteGuard(rs.guard, claude.GuardBody(req.Safeguards, "")) == nil {
			env = append(env, claudetui.GuardEnv+"="+rs.guard)
		} else {
			rs.guard = ""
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
		claude.TrustWork(binary, configDir, rs.work)
	} else if tui {
		// nor is one in the caller's folder (@ahz2ygnhjmIJ0E0 on X)
		claude.TrustCaller(binary, configDir, rs.work)
	}
	rs.cmd.Env = binary.Env(binary.AsRoot(env), configDir)
	if tui {
		rs.cmd.Env = binary.TUIEnv(rs.cmd.Env, configDir)
	}
	return false
}

// pipes gives Claude Code its input, and pipes of the run's own its
// output comes through.
func (rs *runStart) pipes() bool {
	cleanup := rs.cleanup
	rs.stdin, rs.err = rs.cmd.StdinPipe()
	if rs.err != nil {
		cleanup()
		return rs.answer(nil, nil, rs.err)
	}
	// Claude Code's output comes through pipes of the run's own, not
	// cmd.StdoutPipe's, which Wait closes as Claude Code exits: what it
	// wrote last, or the reading under way as it was stopped, failed
	// "file already closed", and the client heard that for an error.
	rs.stdout, rs.stdoutW, rs.err = os.Pipe()
	if rs.err != nil {
		cleanup()
		return rs.answer(nil, nil, rs.err)
	}
	rs.stderr, rs.stderrW, rs.err = os.Pipe()
	if rs.err != nil {
		_, _ = rs.stdout.Close(), rs.stdoutW.Close()
		cleanup()
		return rs.answer(nil, nil, rs.err)
	}
	rs.cmd.Stdout, rs.cmd.Stderr = rs.stdoutW, rs.stderrW
	return false
}

// newRun makes the run, with what the request asked of it.
func (rs *runStart) newRun() {
	b, req, model, owner := rs.b, rs.req, rs.model, rs.owner
	tmp, token, tui, code := rs.tmp, rs.token, rs.tui, rs.code
	stdin := rs.stdin
	run := &subscriptionRun{bridge: b, token: token, model: model, cmd: rs.cmd, tmp: tmp, schema: len(req.Format.AnswerSchema()) > 0, pending: map[string]chan claude.MCPToolResult{}, stdin: stdin, effort: req.Effort, sessions: rs.sessions, started: time.Now()}
	run.owner.Store(&owner)
	run.names = claude.BridgeNames(req.Tools)
	run.safeguardBeta = req.SafeguardBeta
	run.clientMarks = req.clientCache != nil
	run.lean = req.leanPrompt
	run.appended = req.appendPrompt
	run.tui = tui
	run.unpasted = !tui && code == claude.UnpastedCode
	run.cachePrefix = rs.prefix
	if tui {
		run.safeguards = bytes.Clone(req.Safeguards)
		run.guard = rs.guard
	}
	run.ownEffort = req.Effort
	run.allowed = allowedTools(req)
	if user, _ := claude.OwnerAccount(owner); user != "" {
		run.loginVersion = provider.ClaudeLoginVersion(user)
	}
	rs.run = run
}

// launch registers the run with the bridge, starts Claude Code and reads
// what it writes.
func (rs *runStart) launch() bool {
	b, req := rs.b, rs.req
	room, token, stdout, stdoutW := rs.room, rs.token, rs.stdout, rs.stdoutW
	stderr, stderrW, run := rs.stderr, rs.stderrW, rs.run
	// A caller may abandon a turn after receiving tool_use. Do not leave the
	// parked Claude process and MCP request alive forever.
	run.timer = time.AfterFunc(claude.RunTimeout, func() { run.abortFor("it waited as long as it may") })
	run.ends = time.Now().Add(claude.RunTimeout)
	rs.segment = run.attach()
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
	rs.err = run.launch()
	rs.launched = rs.err == nil
	_, _ = stdoutW.Close(), stderrW.Close() // Claude Code has its own
	if rs.err != nil {
		_, _ = stdout.Close(), stderr.Close()
		b.removeRun(run)
		return rs.answer(nil, nil, rs.err)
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
	return false
}

// initialize sends Claude Code its initialize and the safeguards, and
// aborts a run that doesn't come up, saying why.
func (rs *runStart) initialize() bool {
	ctx, req, configDir := rs.ctx, rs.req, rs.configDir
	client, tui, run := rs.client, rs.tui, rs.run
	if len(req.Safeguards) > 0 || rs.from != nil || run.clientMarks || tui || rs.initSchema != nil {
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
		if rs.initSchema != nil {
			hello["jsonSchema"] = rs.initSchema
		}
		if err := run.cliControlWithin(ctx, hello, wait); err != nil {
			run.abort()
			if tui && client && configDir == "" && run.saidOnEnd(claudetui.Untrusted) {
				rs.kept = true
				return rs.answer(nil, nil, &claude.TUIUntrusted{Key: configDir + "\x00" + rs.work, Dir: rs.work, Err: err})
			}
			var unanswered *claude.ControlUnanswered
			if tui && errors.As(err, &unanswered) {
				// the helper hung: the turn fails (start)
				return rs.answer(nil, nil, &claude.TUINoStart{Err: err})
			}
			if tui && run.saidOnEnd("claude-tui: ") && !run.saidOnEnd(claudetui.EndedEarly) {
				// the helper ended saying why Claude Code didn't come up,
				// and Claude Code hadn't ended itself, as one that can't
				// load the session does: a new one told the whole
				// conversation waited out the same 45s, and the turn was
				// answered 502 after twice that (sowhynot)
				return rs.answer(nil, nil, &claude.TUINoStart{Err: err, Asked: run.saidOnEnd(claudetui.Unanswered)})
			}
			return rs.answer(nil, nil, err)
		}
	}
	if err := run.setSafeguards(req); err != nil {
		run.abort()
		return rs.answer(nil, nil, err)
	}
	return false
}

// beginTurn hands the run the session it goes on from, with what is known
// of its lines, and tells Claude Code the turn.
func (rs *runStart) beginTurn() bool {
	req, owner := rs.req, rs.owner
	run := rs.run
	if rs.from != nil {
		// the session is the run's now: its file goes when the run does,
		// unless the run is shelved in turn; a branch's is the copy cut
		// for it
		rs.from.Taken()
		key, since := nextTurn(req, owner)
		// A tool branch may start partway through the turn. Its initial
		// file length is a checkpoint only for the suffix it actually serves.
		if req.replayed || len(since) != len(rs.from.Since) {
			key = ""
		}
		lines, seq := rs.from.SavedLines()
		run.mu.Lock()
		run.backKey = key
		run.sessionID, run.fromLen = rs.from.Session, rs.fromLen
		run.fromKey = rs.from.Key
		run.inherit(lines, seq)
		run.mu.Unlock()
	}
	line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": rs.prompt}})
	if err := run.tell(line); err != nil {
		run.abort()
		return rs.answer(nil, nil, err)
	}
	return false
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
