package claude

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/bridge/bridgesid"
	"github.com/yetone/magpie/internal/bridge/claudecode"
	"github.com/yetone/magpie/internal/bridge/claudetui"
	"github.com/yetone/magpie/internal/gateway/backend"
	"github.com/yetone/magpie/internal/gateway/egress"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/edit"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/platform/wslrun"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/claude"
	"github.com/yetone/magpie/internal/settings"
)

// UntrustedFor is how long a caller's folder Claude Code asked to trust
// is passed over before it is tried again, the user having maybe trusted
// it in their own Claude Code since.
const UntrustedFor = 10 * time.Minute

// TUIUntrusted is a run whose interactive Claude Code, in the caller's
// folder under the user's own account, asked whether to trust it, which
// the helper leaves to the user (claudetui.TrustEnv).
type TUIUntrusted struct {
	Key, Dir string
	Err      error
}

func (e *TUIUntrusted) Error() string { return e.Err.Error() }

func (e *TUIUntrusted) Unwrap() error { return e.Err }

// A run left for its conversation's next turn waits IdleLongest at most,
// and IdleMost of them are kept, the longest waiting let go first: each is
// a Claude Code process.
//
// It waits as long as the prompt cache it wrote lasts: on a subscription
// within its limits Claude Code writes Anthropic's cache for an hour
// (CacheTTL; runTTL unless the user picked 5m, when a run kept
// the hour only holds its process longer), and a run let go sooner has its
// conversation told to a new one in one message, a prefix the cache has never seen, so the whole of it is written again
// while what the old run wrote is still there to read (#463: a turn
// after 39 minutes idle wrote the conversation again). Past the hour the cache is gone
// either way, and the run would only hold a process.
const (
	CacheTTL    = time.Hour
	IdleLongest = CacheTTL
	IdleMost    = 6
)

// ParkLongest is how long a run started anew for each turn (Cursor)
// waits on its caller's tool results. A caller that quit, or was stopped,
// sends none; one whose tool ran longer gets its answer all the same, from a
// run started with the whole conversation, as its next turn would be.
var ParkLongest = 5 * time.Minute

// A run whose reply called nothing but a tool that ends its caller's turn
// (FinalTools: an Agent SDK or workflow subagent's StructuredOutput, answered
// by the client itself) hears no result for it when the call was good, the
// subagent done: it waits FinalGrace, for the error result a call that
// broke its schema gets at once, and is let go (#345).
var (
	FinalGrace = 30 * time.Second
	FinalTools = map[string]bool{"StructuredOutput": true}
)

// Of the runs waiting on their caller's tool calls, ParkedMost are kept
// once they have waited ParkLongest, the longest waiting let go first: a
// caller stopped with its calls unanswered (a subagent its workflow ended)
// sends none, and each is a Claude Code process. One let go that does get
// its results is started anew with the whole conversation.
const ParkedMost = 16

// CallLine is the session line of an assistant message block calling a
// client's tool: its uuid, its place among the run's lines, and the
// conversation the reply answered (HistoryKey), set as the run parks on
// the calls.
type CallLine struct {
	UUID string
	Seq  int
	Told string
}

// LinesMost is how many call lines a run keeps (lines).
const LinesMost = 256

// ShownCall is one of a reply's calls of the client's tools, as the client
// was told it: Claude Code's id for it, the tool and its arguments.
type ShownCall struct {
	ID, Name, Args string
}

// WaitTool collects a tool result that took longer than an agent's patience.
const WaitTool = "magpie_wait"

type MCPToolResult struct {
	Content []map[string]any `json:"content"`
	IsError bool             `json:"is_error,omitempty"`
	// Tools, when set, is the run's tools from now on: the MCP helper tells
	// Claude Code its list changed, and answers the call once Claude Code
	// has listed them again
	Tools []backend.Tool `json:"tools,omitempty"`
}

func ConfigDir() string { return appdir.ClaudeDir() }

// ProjectName is the folder Claude Code keeps a working directory's
// sessions under: the path with everything but letters and digits made "-".
func ProjectName(path string) string {
	return strings.Map(func(r rune) rune {
		if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, path)
}

// SweepBridgeProjects removes the projects that runs from before
// --no-session-persistence left in Claude Code's folder: only those named
// after a magpie-claude- folder in the temp directory, which no one but the
// bridge works in.
func SweepBridgeProjects(claudeDir, tempDir string) {
	var prefixes []string
	for _, d := range []string{tempDir, EvalSymlinks(tempDir)} {
		prefix := ProjectName(filepath.Join(d, "magpie-claude-"))
		if !slices.Contains(prefixes, prefix) {
			prefixes = append(prefixes, prefix)
		}
	}
	root := filepath.Join(claudeDir, "projects")
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		for _, prefix := range prefixes {
			rest, ok := strings.CutPrefix(e.Name(), prefix)
			if ok && e.IsDir() && rest != "" && strings.Trim(rest, "0123456789") == "" {
				_ = os.RemoveAll(filepath.Join(root, e.Name()))
				break
			}
		}
	}
}

// SweepBridgeTemps removes the folders runs a gateway no longer running
// left in the temp directory: a run's own magpie-claude-<n> (its tools.json,
// its work folder when it has no shared one) is removed when it ends, but a
// gateway quit for an update, or killed, ends none of its runs (#958).
// Another gateway on the same account (a dev build) makes them in the same
// folder, so only those untouched for as long as a session's passing files
// are left (TempLongest) go: a run's helper reads its tools.json as it
// starts, and a run working in its folder touches it.
func SweepBridgeTemps(tempDir string) {
	entries, _ := os.ReadDir(tempDir)
	for _, e := range entries {
		rest, ok := strings.CutPrefix(e.Name(), "magpie-claude-")
		if !ok || !e.IsDir() || rest == "" || strings.Trim(rest, "0123456789") != "" {
			continue
		}
		if path := filepath.Join(tempDir, e.Name()); untouchedFor(path, TempLongest) {
			_ = os.RemoveAll(path)
		}
	}
}

// WorkDir is the folder every run works in. Claude Code tells its
// model the working directory in its system prompt, after its own fixed
// part and before the conversation: a folder of its own for each run made
// every prompt new to Anthropic's cache from there on, a caller's system
// prompt and its history written again each time, with only Claude Code's
// own part (some 2.8k tokens) read.
//
// It is in the temp folder, which is in no git repository: Claude Code puts
// the status and recent commits of the repository its folder is in into
// the prompt, so a folder under a home kept in git (dotfiles) would send
// them with every request, and break the cache whenever they change. The
// folder is the user's own (WorkName: their uid in its name where
// the temp folder is shared, as /tmp is on Linux), and used only when it
// is a folder they own that no one else can write to: one someone else
// made, or could put a CLAUDE.md in, would be read by every run.
func WorkDir() (string, error) {
	dir := filepath.Join(os.TempDir(), WorkName())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	fi, err := os.Lstat(dir)
	switch {
	case err != nil:
		return "", err
	case !fi.IsDir():
		return "", fmt.Errorf("%s is not a folder", dir)
	case othersCanWrite(fi):
		return "", fmt.Errorf("%s can be written by others (%v)", dir, fi.Mode().Perm())
	case !ownedByMe(fi):
		return "", fmt.Errorf("%s belongs to another user", dir)
	}
	return dir, nil
}

// EnvReminder is the environment a client Claude Code gives in a
// user turn, as a text of its own: "<system-reminder>\n# Environment\nYou
// have been invoked in the following environment: \n - Primary working
// directory: /x …</system-reminder>" (2.1.336 to a server it sends no
// {role: "system"} message, captured), or "# Environment update" when its
// folder moved. Unread, a Claude Code client on this computer had its run
// work in magpie's own folder and told nothing more, its model given two
// working directories, the client's and the run's, and a client on
// another computer was told the environment "given elsewhere" is not its
// tools', which both were (kitty123152 on X). Only a whole text that is
// Claude Code's reminder of its environment is read: a line a user quotes
// is still no caller's word.
func EnvReminder(text string) (string, bool) {
	t := strings.TrimSpace(text)
	body, ok := strings.CutPrefix(t, "<system-reminder>")
	if !ok || !strings.HasSuffix(body, "</system-reminder>") {
		return "", false
	}
	body = strings.TrimSpace(strings.TrimSuffix(body, "</system-reminder>"))
	if !strings.HasPrefix(body, "# Environment\n") && !strings.HasPrefix(body, "# Environment update\n") {
		return "", false
	}
	return body, true
}

// ClientSaidWorkDir is where the caller itself says its working directory
// is, on a line of its own: Claude Code's, in its instructions (" - Primary
// working directory: /x", a moved folder as "Primary working directory: /y
// (was /x)"), on a --bare run just "CWD: /x"; OpenCode's, in its <env>;
// pi's ("Current working directory:"); Codex's <cwd> on its line, and
// pi 1.x's, whose <cwd> holds the folder on a line of its own
// ("<cwd>\n/x\n</cwd>"): read only on one line, pi's runs started in
// magpie's temp folder and its model was told both (fysly on X). The
// path's &, < and > come as entities (workDirIn reads them the same way).
var ClientSaidWorkDir = lazyre.New(`(?m)^\s*(?:-\s*)?(?:Primary working directory|Working directory|Current working directory|CWD): *([^\r\n]+)$|<cwd>\s*([^<\r\n]+?)\s*</cwd>`)

// ClientTurnWorkDir is where a caller says its working directory is in a
// turn of the conversation, on a line of its own: Codex's
// <environment_context> is one of the user's, OpenCode's <env> a later
// message. Claude Code states its folder in its instructions or a system
// message of its own, and --bare's "CWD:" is its whole system prompt, so
// their forms are not read in a turn: a line a user message quotes —
// Claude Code's or anyone's — is no caller's word.
var ClientTurnWorkDir = lazyre.New(`(?m)^\s*(?:-\s*)?(?:Working directory|Current working directory): *([^\r\n]+)$|<cwd>\s*([^<\r\n]+?)\s*</cwd>`)

func EvalSymlinks(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p
	}
	return path
}

// Bridges are the subscription bridges made, told when a saved Claude
// account is handed over to Claude Code itself (handedOver).
var Bridges sync.Map

// CLI is the Claude Code magpie runs: this machine's, or, on Windows
// without one, the one installed in a running WSL distro, run there with
// its own login and quota (wslrun).
type CLI struct {
	Path string
	Wsl  *wslrun.Tool
}

// Find is claudecode.Find, a var so tests can keep their lookup from
// comparing a machine's Claude Code with their stand-ins.
var Find = claudecode.Find

// Binary is this machine's Claude Code, or the one magpie downloaded
// for it (claudecode.Find), else one in WSL.
func Binary() (CLI, error) {
	if p := Find(); p != "" {
		return CLI{Path: p}, nil
	}
	if t, ok := wslrun.Find("claude"); ok {
		return CLI{Wsl: &t}, nil
	}
	return CLI{}, errors.New("Claude Code is not installed; install it and run `claude auth login`, " + claudecode.InstallHint)
}

func (c CLI) Command(ctx context.Context, args ...string) *exec.Cmd {
	if c.Wsl != nil {
		return c.Wsl.Command(ctx, args...)
	}
	return proc.CommandContext(ctx, c.Path, args...)
}

// Euid is the user magpie runs as; a var for tests.
var Euid = os.Geteuid

// root is whether this Claude Code runs as root: magpie itself as root
// (a server's or a container's), or a WSL distro's default user root.
func (c CLI) root() bool {
	if c.Wsl != nil {
		return c.Wsl.Root
	}
	return runtime.GOOS != "windows" && Euid() == 0
}

// AsRoot is env for a bridge run (CLIArgs) by a Claude Code run as
// root, which refuses --dangerously-skip-permissions there ("cannot be
// used with root/sudo privileges") unless IS_SANDBOX is "1" or
// CLAUDE_CODE_BUBBLEWRAP is set: its setup checks exactly that (2.1.296).
// The run has no tool of Claude Code's own that touches the machine, only
// magpie's MCP ones, answered by the client, and Anthropic's web search,
// so skipping the permission prompts as root does nothing more than as
// anyone else. Run as anyone else, env is kept as it is.
func (c CLI) AsRoot(env []string) []string {
	if !c.root() {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		switch k, v, _ := strings.Cut(e, "="); {
		case k == "CLAUDE_CODE_BUBBLEWRAP" && v != "":
			return env
		case k == "IS_SANDBOX":
			if v == "1" {
				return env
			}
			continue
		}
		out = append(out, e)
	}
	return append(out, "IS_SANDBOX=1")
}

// EnvVars are the variables magpie sets for a Claude Code run, which
// one in WSL is handed (wslrun's Env).
var EnvVars = []string{"ENABLE_CLAUDEAI_MCP_SERVERS", "DISABLE_AUTO_COMPACT", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC",
	"DISABLE_TELEMETRY", "DO_NOT_TRACK", "DISABLE_ERROR_REPORTING", "DISABLE_AUTOUPDATER", "ANTHROPIC_BETAS",
	"CLAUDE_CODE_EXTRA_BODY", "CLAUDE_CODE_DISABLE_ARTIFACT", "DISABLE_PROMPT_CACHING", "CLAUDE_CODE_MCP_AUTO_BACKGROUND_MS", "CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT"}

// Env is env for a run in config directory configDir ("" for the account
// Claude Code is signed in to): for one in WSL, what of it goes in.
func (c CLI) Env(env []string, configDir string) []string {
	env = InDir(env, configDir)
	if c.Wsl == nil {
		return env
	}
	names := EnvVars
	if configDir != "" {
		names = append(slices.Clone(names), "CLAUDE_CONFIG_DIR/p")
	}
	if slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, "CLAUDE_CODE_OAUTH_TOKEN=") }) {
		names = append(slices.Clone(names), "CLAUDE_CODE_OAUTH_TOKEN")
	}
	if c.Wsl.Root {
		// asRoot's, for a distro whose user is root
		names = append(slices.Clone(names), "IS_SANDBOX")
	}
	return c.Wsl.Env(env, names...)
}

// Proxied is env told the proxy a run for ctx goes through (Proxy),
// a SOCKS one bridged: Claude Code is built with Bun, which takes only
// http:// and https:// proxies (#2651). One in a WSL distro reaches the
// bridge only when the distro shares Windows' loopback.
// A run the user's region hold keeps back (egress.Hold) gets its error,
// and no Claude Code starts: a warm-up, a usage read or a turn alike.
func (c CLI) Proxied(ctx context.Context, env []string) ([]string, error) {
	choice := Proxy(ctx)
	if err := egress.Hold(ctx, choice); err != nil {
		return nil, err
	}
	return netproxy.EnvForBunWith(choice, env, c.Wsl == nil || c.Wsl.Host == "")
}

// File is where this Claude Code reads a file of magpie's at path: one in
// WSL under the distro's mount of the drive.
func (c CLI) File(path string) string {
	if c.Wsl != nil {
		return c.Wsl.Linux(path)
	}
	return path
}

// TUIWSL is how the interactive mode's helper runs this Claude Code, one
// in WSL, in config directory configDir (claudetui.WSL), as JSON: its
// transcripts read from Windows, through \\wsl$ for the distro's own
// folder.
func (c CLI) TUIWSL(configDir string) string {
	w := claudetui.WSL{Args: c.Wsl.Args(), Mount: c.Wsl.Mount, Projects: filepath.Join(configDir, "projects")}
	if configDir == "" {
		w.Projects = c.Wsl.Windows(path.Join(c.Wsl.Home, ".claude", "projects"))
		if c.tuiWSLUnread() {
			// the helper reads the transcript inside the distro
			w.Projects, w.Distro = "", c.Wsl.Distro
		}
	}
	b, _ := json.Marshal(w)
	return string(b)
}

// WslStat is os.Stat; a var for tests.
var WslStat = os.Stat

// tuiWSLUnread is whether Windows can't read the transcripts of this
// Claude Code in WSL in its own folder: the probe didn't find the distro
// user's home, or Windows can't read it through \\wsl$, which a session
// with no 9P redirector (one over ssh) has none of. An account's folder
// is a Windows one.
func (c CLI) tuiWSLUnread() bool {
	if c.Wsl.Home == "" {
		return true
	}
	_, err := WslStat(c.Wsl.Windows(c.Wsl.Home))
	return err != nil
}

// Exe is magpie's own executable, as this Claude Code starts it.
func (c CLI) Exe() (string, error) {
	if c.Wsl != nil {
		return c.Wsl.Exe()
	}
	return os.Executable()
}

// MCPPath is where the Claude subscription bridge's MCP helper hands
// a tool call back: the path, then the run's callback token.
const MCPPath = "/_magpie/claude-mcp/"

// TUIHelper, when set, is run as the interactive mode's helper in
// place of magpie's executable: a test's stand-in.
var TUIHelper string

// tuiStarts is the interactive mode's starts, one at a time: a Claude Code
// takes longer to come up the more start with it, and on a machine of cold
// ones none showed its prompt in the 45s a start alone fits in, so each
// was ended at the deadline and answered 502, and every caller's next try
// started the pile again — 531 interactive starts in an hour, 420 of them
// ending "showed no prompt" (#5579). The turn taken (TUIStartTurn) is held
// till the run has been started and its helper has answered initialize —
// its prompt shown — and given back however the start goes; a start that
// missed the wait holds it until magpie has given up on it (its stop is
// under way, not waited out), so the retries behind it land on a machine
// with one start to do, not a pile.
// Runs already up are none of it: a -p run starts without a prompt to
// wait for, and a start that fits in the wait alone holds the turn only
// as long as coming up takes.
var tuiStarts = make(chan struct{}, 1)

// TUIStartTurn takes the one start's turn, waiting as long as ctx lasts.
func TUIStartTurn(ctx context.Context, what string) (func(), error) {
	select {
	case tuiStarts <- struct{}{}:
		return func() { <-tuiStarts }, nil
	default:
	}
	began := time.Now()
	log.Printf("claude: %s waits for another interactive start to show its prompt", what)
	select {
	case tuiStarts <- struct{}{}:
		log.Printf("claude: %s had its start's turn after %s", what, time.Since(began).Round(time.Millisecond))
		return func() { <-tuiStarts }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ControlWait is how long Claude Code may take to answer a control
// request; TuiInitWait the interactive mode's helper its initialize: as
// long as Claude Code may take to show its prompt, with ControlWait's
// room twice over.
var (
	ControlWait = 10 * time.Second
	TuiInitWait = claudetui.ReadyWait + 2*ControlWait
)

// ControlUnanswered is a control request Claude Code took and didn't
// answer in time.
type ControlUnanswered struct{ What string }

func (e *ControlUnanswered) Error() string { return "Claude Code has not " + e.What }

// TUINoStart is a run whose interactive mode's helper never answered its
// initialize request: start fails the turn, saying so. asked is that the
// helper ended on a question of Claude Code's it couldn't get answered
// (claudetui.Unanswered).
type TUINoStart struct {
	Err   error
	Asked bool
}

func (e *TUINoStart) Error() string { return e.Err.Error() }

func (e *TUINoStart) Unwrap() error { return e.Err }

// TUIRuns is false where magpie's executable has no shim to run:
// the gateway's tests, whose fake Claude Codes are -p ones. It is the one
// case besides the setting turned off (ClaudePrintMode) where a model
// request runs as -p.
var TUIRuns = true

// MachineWhy is why every run on this machine is -p, whatever it
// asks: a code for the provider page (ModeNow) and the log's words,
// "" "" when runs can be the interactive mode.
func MachineWhy(binary CLI) (code, why string) {
	for _, c := range []struct {
		is        bool
		code, why string
	}{
		{!TUIRuns, "no-shim", "no shim"},
		{runtime.GOOS != "darwin" && runtime.GOOS != "linux" && runtime.GOOS != "windows", "os", runtime.GOOS},
		{binary.Wsl == nil && binary.Path == "", "missing", "no Claude Code path"},
		{settings.Shared().ClaudePrintMode, "off", "the interactive mode is turned off"},
	} {
		if c.is {
			return c.code, c.why
		}
	}
	return "", ""
}

// Mode is how a Claude subscription's runs are made on this
// machine, for the Claude Code provider page: TUI when Claude Code's
// interactive mode, else -p (turned off) or none (it can't run here), Why
// the code of MachineWhy. With it on, a request only -p takes
// (claudePrint) is refused.
type Mode struct {
	TUI bool   `json:"tui"`
	Why string `json:"why,omitempty"`
	WSL bool   `json:"wsl,omitempty"` // Claude Code in WSL
	// how the last run since magpie started went (NoteRun)
	Last *LastRun `json:"last,omitempty"`
}

// LastRun is how one run went: Why is claudePrint's code ("off")
// when it was -p.
type LastRun struct {
	TUI bool      `json:"tui"`
	Why string    `json:"why,omitempty"`
	At  time.Time `json:"at"`
}

// Last is the last run's, since magpie started
var Last struct {
	sync.Mutex
	Run LastRun
}

// NoteRun records a run's mode: "" is the interactive mode, else
// why it is -p.
func NoteRun(why string) {
	Last.Lock()
	Last.Run = LastRun{TUI: why == "", Why: why, At: time.Now()}
	Last.Unlock()
}

// ModeNow is Mode as of now.
func ModeNow() Mode {
	m := Mode{Why: "missing"}
	if binary, err := Binary(); err == nil {
		code, _ := MachineWhy(binary)
		m = Mode{TUI: code == "", Why: code, WSL: binary.Wsl != nil}
	}
	Last.Lock()
	if !Last.Run.At.IsZero() {
		r := Last.Run
		m.Last = &r
	}
	Last.Unlock()
	return m
}

// SafeguardBody is the safety-only form of the run's extra body.
func SafeguardBody(raw json.RawMessage) string {
	return ExtraBody(raw, "")
}

// ExtraBody passes the safety field and opted-in cache tail through
// EXTRA_BODY. It leaves the CLI's own beta headers intact.
func ExtraBody(raw json.RawMessage, tail string) string {
	body := map[string]any{}
	if tail != "" {
		body["cache_control"] = CacheMark(tail)
	}
	if len(raw) > 0 {
		body["safeguards"] = raw
	}
	b, _ := json.Marshal(body)
	return string(b)
}

// StartValueMax bounds a value of a request's on a run's command line
// or in its environment (claudetui.StartValueMax, #6848).
const StartValueMax = claudetui.StartValueMax

// StartSafeguards are the safeguards an interactive run is started with
// in CLAUDE_CODE_EXTRA_BODY: all of them when they fit StartValueMax.
// Larger ones are in the run's guard file whole, which its tap puts in
// each request in place of these; without the parts Claude Code itself
// sheds over its own budget (SafeguardsKept) when that fits, so a
// Claude Code that didn't load the tap still says what the user
// allows, else an empty list, which Claude Code still sends (a real
// 2.1.316), marking the requests the tap puts them in. A Claude Code
// the helper gives no tap sends the stand-in.
func StartSafeguards(raw json.RawMessage) json.RawMessage {
	if len(ExtraBody(raw, "")) <= StartValueMax {
		return raw
	}
	if kept := SafeguardsKept(raw); len(ExtraBody(kept, "")) <= StartValueMax {
		return kept
	}
	return json.RawMessage("[]")
}

// safeguardVaries is what Claude Code's classifier context carries that
// changes from one request to the next, the parts 2.1.316 itself names as
// variable and leaves out over its 256KB budget (its "shed" list): the
// turns before (prior_turn_context), system-reminder ids, artifacts,
// Chrome's tabs, where its text came from, and git's status and remotes.
var safeguardVaries = []string{"prior_turn_context", "system_reminders", "artifacts", "text_provenance", "shed"}

// SafeguardsKept is a safety field without the parts that vary
// (safeguardVaries), for telling whether what it says the user allows
// changed: the rules, the permission and auto mode, the folders, the
// repository and branch. A field it can't read is kept whole, so any
// change to it counts.
func SafeguardsKept(raw json.RawMessage) []byte {
	var guards []map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &guards) != nil {
		return raw
	}
	for _, g := range guards {
		ctx, ok := g["classifier_context"].(map[string]any)
		if !ok {
			continue
		}
		for _, k := range safeguardVaries {
			delete(ctx, k)
		}
		if nav, ok := ctx["chrome_navigation"].(map[string]any); ok {
			delete(nav, "tabs")
		}
		if git, ok := ctx["git_state"].(map[string]any); ok {
			kept := map[string]any{}
			for _, k := range []string{"cwd", "root", "branch", "default_branch"} {
				if v, ok := git[k]; ok {
					kept[k] = v
				}
			}
			ctx["git_state"] = kept
		}
	}
	b, err := json.Marshal(guards)
	if err != nil {
		return raw
	}
	return b
}

// GuardBody is a guard file: the extra body the run's Claude Code is to
// send (ExtraBody: its safeguards), and effort beside it, the level
// the tap asks each main request at in Claude Code's place, "" for the
// one Claude Code started at.
func GuardBody(safeguards json.RawMessage, effort string) string {
	body := map[string]any{}
	if len(safeguards) > 0 {
		body["safeguards"] = safeguards
	}
	if effort != "" {
		body["effort"] = effort
	}
	b, _ := json.Marshal(body)
	return string(b)
}

// WriteGuard replaces the guard file with body whole: the tap reads it as
// Claude Code makes a request, never half-written.
func WriteGuard(path, body string) error {
	f, err := os.CreateTemp(filepath.Dir(path), "guard-*.tmp")
	if err != nil {
		return err
	}
	_, err = f.WriteString(body)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	// on Windows a rename over a file being read fails a moment
	for i := 0; ; i++ {
		if err = os.Rename(f.Name(), path); err == nil || i == 20 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// TUICommand is the interactive mode's helper (claudetui) running this
// Claude Code with the -p arguments args; tuiEnv adds to its environment.
func (c CLI) TUICommand(ctx context.Context, args ...string) (*exec.Cmd, error) {
	// the helper runs here, on Windows for Claude Code in WSL too: magpie
	// itself, not exe, which is magpie as the distro starts it (/mnt/c/…)
	helper, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if TUIHelper != "" {
		helper = TUIHelper
	}
	// Claude Code in WSL is run through wsl.exe, its arguments in
	// claudetui.WSLEnv
	claude := c.Path
	if c.Wsl != nil {
		claude = "wsl.exe"
	}
	return proc.CommandContext(ctx, helper, append([]string{claudetui.Command, claude}, args...)...), nil
}

// TUIEnv is env with what the helper is told: how to run Claude Code in
// WSL.
func (c CLI) TUIEnv(env []string, configDir string) []string {
	if c.Wsl != nil {
		env = append(env, claudetui.WSLEnv+"="+c.TUIWSL(configDir))
	}
	return env
}

// TUIOn is whether a Claude subscription's model requests run in
// Claude Code's interactive mode, and never as -p: the user hasn't turned
// it off (ClaudePrintMode), and magpie has its shim (TUIRuns).
func TUIOn() bool {
	return TUIRuns && !settings.Shared().ClaudePrintMode
}

// TUIErrLead begins every TUIErr message: a local refusal or
// startup failure of Claude Code's interactive mode, never an upstream
// quota, credit, or rate-limit refusal even when the quoted TUI screen
// mentions a usage limit (e.g. Claude Code's cold-resume dialog naming
// the 5-hour usage limit).
const TUIErrLead = "Claude Code's interactive mode, on in Settings"

// TUIErr is the error a request gets that Claude Code's interactive
// mode can't take, or didn't start for: it never falls back to -p, which
// the plan counts as another client's request and which starts without
// the interactive mode's cache.
func TUIErr(why string) error {
	// the settings come first: "Models" close before the error's
	// "invalid_request_error" read as a model the account doesn't serve
	// (provider.ModelUnserved), and the next account was asked
	return fmt.Errorf(TUIErrLead+" › Models › Replies, can't answer this request (%s), and magpie never runs it as claude -p instead; turned off there, every request runs as -p", why)
}

// TUIRefusal is a request the interactive mode refuses for what it asks,
// or for this computer: the same on every account, and no account's
// fault. It is answered 400, which no account rests for and which isn't
// asked of the next: a 502 was asked of every account in turn, 15 tries
// across 3, and rested some of them (#4778).
type TUIRefusal struct{ Err error }

func (e *TUIRefusal) Error() string { return e.Err.Error() }

func (e *TUIRefusal) Unwrap() error { return e.Err }

// SelfContainedCalls says no result in msgs answers a call before msgs.
func SelfContainedCalls(msgs []ir.Message) bool {
	calls := map[string]bool{}
	for _, m := range msgs {
		for _, p := range m.Parts {
			switch {
			case p.Kind == ir.ToolCall:
				calls[p.ID] = true
			case p.Kind == ir.ToolResult && !calls[p.CallID]:
				return false
			}
		}
	}
	return true
}

// LocalResumeReply is the assistant message Claude Code adds to a
// conversation itself, not the upstream's (NO_RESPONSE_REQUESTED in its
// source): after a turn its user cancelled, and on a native resume.
func LocalResumeReply(m ir.Message) bool {
	return m.Role == "assistant" && len(m.Parts) == 1 && m.Parts[0].Kind == ir.Text && m.Parts[0].Text == "No response requested."
}

// LooseTurn is a conversation a run waits at, as a client may send it
// back rewritten (#912): Alma takes the [Context: …] it gave a turn's user
// message out of it once the turn is over, and the notification block at
// the end of a reply, its own, out of the reply, so the next turn's
// conversation is never the one the run had (turnKey), and each turn was
// told to a new Claude Code in one message, all of it written to the
// prompt cache again. key is the settings, tools aside, and the
// conversation up to its last turn, which must be as they were; turn is
// that turn's messages, its reply last, of which the client may have cut
// the user's messages and the reply's end (rewrote).
type LooseTurn struct {
	Key  string
	Turn []TurnWords
	// settings is key without the conversation, and all the conversation
	// as MediaMoved compares it (#1382): sealed as a run keeps it, with its
	// words as a request has it. A client may take the images out of any
	// turn, or send them back, which changes the conversation before the
	// last turn as key has it.
	Settings string
	All      []HeardRun
}

// TurnWords is a message of a turn as HashMessages reads it: its role,
// its words, and whether it calls a tool or carries a result.
type TurnWords struct {
	Role, Words string
	Tools       bool
}

// Rewrote says now's turn is the one l kept as a client sends it back:
// the same messages, calls and results, a user's message no more than cut
// (a part of it taken out, but not all), and the reply's start (its end
// taken out, but not all of it); or the same conversation, with the same
// settings, whose images were taken out of any turn or put back, and only
// those (MediaMoved, #1382).
func (l *LooseTurn) Rewrote(now *LooseTurn) bool {
	if l.Key == now.Key && l.cut(now.Turn) {
		return true
	}
	return l.Settings == now.Settings && len(now.All) == len(l.All) && MediaMoved(l.All, now.All)
}

// cut is rewrote for a client that cut a user's message or the reply.
func (l *LooseTurn) cut(turn []TurnWords) bool {
	if len(turn) != len(l.Turn) {
		return false
	}
	for i, m := range turn {
		was := l.Turn[i]
		switch {
		case m.Role != was.Role || m.Tools != was.Tools:
			return false
		case m.Words == was.Words:
		case m.Tools || m.Words == "":
			return false
		case i == len(turn)-1:
			if !strings.HasPrefix(was.Words, m.Words) {
				return false
			}
		case m.Role != "user" || !cutFrom(was.Words, m.Words):
			return false
		}
	}
	return true
}

// cutFrom says s is was with one part of it taken out: was's start and
// end, which meet.
func cutFrom(was, s string) bool {
	if len(s) >= len(was) {
		return false
	}
	n := 0
	for n < len(s) && s[n] == was[n] {
		n++
	}
	return strings.HasSuffix(was, s[n:])
}

// ToolsCover says tools has every one of names: a session resumed with
// them has no call of a tool it isn't told of.
func ToolsCover(tools []ir.Tool, names map[string]bool) bool {
	for name := range names {
		if !slices.ContainsFunc(tools, func(t ir.Tool) bool { return t.Name == name }) {
			return false
		}
	}
	return true
}

// CallsTool says m calls a tool.
func CallsTool(m ir.Message) bool {
	for _, p := range m.Parts {
		if p.Kind == ir.ToolCall {
			return true
		}
	}
	return false
}

// ShelfMost is how many saved sessions the shelf keeps, the longest
// waiting let go first: each is a file of its conversation.
const ShelfMost = 64

// OneOffShelfMost is how many of them may be one-off asks' (OneOff),
// which go before any conversation's.
const OneOffShelfMost = 16

// SavedSession is the saved Claude Code session of a run let go past
// IdleMost or stopped in its turn. Its conversation's next turn resumes it,
// told only the messages since, so Anthropic is asked the conversation as
// the run would have asked it, a prefix it has cached; a run started anew
// is told the whole conversation in one message, and writes all of it to
// the cache again (X, AncientTwo: a Claude subscription's limits went much
// faster through magpie than in Claude Code — with more than IdleMost
// conversations going, each turn of each wrote its whole conversation).
type SavedSession struct {
	Session  string
	Sessions []string // Claude Code's project folders it is saved in
	Owner    string
	Conv     string // its conversation whatever the model (convKey)
	Key      string // where it is on the shelf (turnKey, or run:<token> at a stop)
	// behind is where the conversation's next turn comes by when the run
	// went on with a side question after its last turn (behindKey): the
	// session carries that exchange, and the next turn leaves it out, so
	// the turn that takes it resumes a copy cut before it (unshelve):
	// before the side question's own message, behindTurn, that a -p run
	// was told under magpie's uuid, or, for the interactive mode, which
	// names its messages itself, after behindLine, the reply before it
	// (as far as that reply's last line, behindMsg)
	Behind     string
	BehindTurn string
	BehindLine string
	BehindMsg  string
	// back is where a run that ended or was parked during its turn began:
	// a turn sent again after a restart is cut there and told alone
	BackKey  string
	BackLine string
	BackMsg  string
	// told is the history before its turn, and started when the run began:
	// retryBranch uses them to choose the latest matching saved turn
	Told    string
	Started time.Time
	Loose   *LooseTurn
	Tools   map[string]bool // the tools its agent was told of
	At      time.Time       // since when it waits
	// until, when set, is when it is let go, in place of IdleLongest
	// after at: a session kept past a turn refused for the account's
	// limit waits for the limit to reset (keepForReset, #6292)
	Until time.Time
	Timer *time.Timer
	Since []ir.Message // the turn's messages, once unshelved
	// cut, for a branch of a live run's session (branch), is the line it
	// is cut after: the run that takes it resumes a copy of the session
	// as far as that line (CutSession), and the file stays the run's
	Cut string
	// cutBefore: cut before that line, not after it: the reply's words
	// stay and its calls go (a side request that dropped them, #6128)
	CutBefore bool
	// cutCalls: the cut is before the line of these tool calls, found by
	// their ids, when the line's uuid isn't known yet (#6128).
	CutCalls []string
	// tui: the session was made by Claude Code's interactive mode; a
	// branch of it is too, where it can be (claudePrint)
	TUI bool
	// appended: its run had the caller's instructions after Claude Code's
	// system prompt (appendsPrompt), which the session doesn't keep: the
	// run that resumes it is given them so again
	Appended bool
	// OneOff: its run was a one-off ask's (shelveOneOff), likely never
	// followed: it is let go before a conversation's (trimShelf)
	OneOff bool

	// CachePrefix is the marks, and the cache lifetime, of the run whose
	// session this is: the run that goes on from it keeps both. Every
	// SavedSession is given its run's, a branch's too: one without it ran
	// an hour's cache under a 5m pick (linkaww)
	CachePrefix CachePrefix
	// lean: its run had leanSystem as its system prompt; a branch is cut
	// only for a request asked the same way, as of a live run
	Lean bool
	// unpasted: a branch (branch, retryBranch, turnBranch) of a claude -p run started
	// for a message the interactive mode didn't take (keepsPrint): its
	// run is -p too, as that run's next turns are (#7616)
	Unpasted bool

	Mu   sync.Mutex
	Gone bool // taken by a run, or discarded
	// lines is its run's call lines that its session has (run.lines,
	// lineSeq the run's count of them): a request that answers calls the
	// run made before it was let go is branched off the session at their
	// line (branch), and the run that goes on from the session keeps them
	// as its own. Without them, a /compact after a restart, whose last
	// reply's calls the run made before it, found no run that made them,
	// and a new Claude Code was told the whole conversation (KiKu_jiang
	// on X: 171.5k written to the cache, 15.5% read). Never changed in
	// place: replaced whole, under mu.
	Lines   map[string]CallLine
	LineSeq int
}

// NewestLines is lines, the most newest of them by their place (seq),
// copied: nil when there are none.
func NewestLines(lines map[string]CallLine, most int) map[string]CallLine {
	if len(lines) == 0 {
		return nil
	}
	ids := slices.Collect(maps.Keys(lines))
	if len(ids) > most {
		slices.SortFunc(ids, func(a, b string) int { return lines[b].Seq - lines[a].Seq })
		ids = ids[:most]
	}
	out := make(map[string]CallLine, len(ids))
	for _, id := range ids {
		out[id] = lines[id]
	}
	return out
}

// LinesIn is the call lines whose line session sid has, in whichever of
// dirs holds it: a copy cut before a call's line can't be cut at it. nil
// when the file can't be read: what it has is unknown.
func LinesIn(lines map[string]CallLine, dirs []string, sid string) map[string]CallLine {
	if len(lines) == 0 || sid == "" {
		return nil
	}
	for _, dir := range dirs {
		b, err := os.ReadFile(filepath.Join(dir, sid+".jsonl"))
		if err != nil {
			continue
		}
		out := map[string]CallLine{}
		for id, l := range lines {
			if l.UUID != "" && bytes.Contains(b, []byte(`"uuid":"`+l.UUID+`"`)) {
				out[id] = l
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	}
	return nil
}

// SavedLines is s's call lines, and the run's count of them.
func (s *SavedSession) SavedLines() (map[string]CallLine, int) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	return s.Lines, s.LineSeq
}

// Expires is when s is let go: until when set, else IdleLongest after it
// began to wait, as its run would have been.
func (s *SavedSession) Expires() time.Time {
	if !s.Until.IsZero() {
		return s.Until
	}
	return s.At.Add(IdleLongest)
}

// CutBehind makes the shelved session s a copy of itself cut before the
// side question its run answered after the conversation's last turn
// (behind), and removes the file it was: resumed whole, Claude Code would
// go on with the side question's exchange as the conversation's, which
// the client never had (#4914). false when the session can't be cut.
func (s *SavedSession) CutBehind() bool {
	var cut string
	var err error
	if s.BehindLine != "" || s.BehindMsg != "" {
		cut, err = CutReply(s.Sessions, s.Session, s.BehindLine, s.BehindMsg)
	} else {
		cut, err = CutSessionBefore(s.Sessions, s.Session, s.BehindTurn)
	}
	if err != nil {
		log.Printf("claude: a saved session couldn't be cut before the side question its run answered (%v); a new Claude Code is told the whole conversation", err)
		return false
	}
	RemoveSession(s.Sessions, s.Session)
	lines, _ := s.SavedLines()
	lines = LinesIn(lines, s.Sessions, cut) // the side question's own were cut off
	s.Mu.Lock()
	s.Session, s.Lines = cut, lines
	s.Mu.Unlock()
	return true
}

// CutWait is how long CutSession waits for the line it cuts after to be
// in the session's file: Claude Code tells a reply on its output as it
// writes it to the file.
var CutWait = 2 * time.Second

// CutSession copies session sid, from whichever of dirs has it, as far as
// its line uuid, to a session of a new id beside it, and says the id:
// Claude Code resumes the copy as the conversation stood after that line,
// in either mode, and reads it from Anthropic's cache as the run asked it
// (Claude Code 2.1.316: 14 tokens written). Each line is the session's
// as written, its sessionId the copy's. An error when the line isn't
// there within CutWait.
func CutSession(dirs []string, sid, uuid string) (string, error) {
	return cutSessionAt(dirs, sid, uuid, cutAfter)
}

// cutSessionAt is CutSession as far as where at says in the session's
// lines, uuid's line found by mark.
func cutSessionAt(dirs []string, sid, uuid string, at func(b, mark []byte, uuid string) int) (string, error) {
	if uuid == "" {
		return "", errors.New("no session to cut")
	}
	mark := []byte(`"uuid":"` + uuid + `"`)
	return CutSessionWhere(dirs, sid, "line "+uuid, func(b []byte, _ bool) int { return at(b, mark, uuid) })
}

// CutReply is CutSession as far as the last line of the reply msg, the
// message whose line uuid is or one after it: the conversation as it
// stood before the side question asked after that reply. The interactive
// mode tells a reply's lines only after its stream ended, so the line the
// run had heard last as the side question began may be one before the
// reply (its tool call, before the result and the reply's words): cut
// there, the conversation went on with a call Claude Code took as
// interrupted (sleepy_shibe). A run's first reply may have no line heard
// at all, uuid empty, and is cut by msg alone. Lines of msg come before
// the side question's, which the run was told after the reply; they are
// waited for as long as a line is (CutWait), as an earlier line found
// first would cut the reply off. With no msg, or none of its lines in the
// session by then, the cut is after uuid's line.
func CutReply(dirs []string, sid, uuid, msg string) (string, error) {
	if msg == "" {
		return CutSession(dirs, sid, uuid)
	}
	mark := []byte(`"uuid":"` + uuid + `"`)
	return CutSessionWhere(dirs, sid, "reply "+msg, func(b []byte, last bool) int {
		if end := CutAfterReply(b, msg, false); end > 0 {
			return end
		}
		if !last || uuid == "" {
			return -1
		}
		return cutAfter(b, mark, uuid)
	})
}

// CutAfterReply is where in a session's lines b the last whole assistant
// line of message msg ends, -1 when none is there.
func CutAfterReply(b []byte, msg string, completed bool) int {
	mark := []byte(`"id":"` + msg + `"`)
	end := -1
	for at := 0; at < len(b); {
		nl := bytes.IndexByte(b[at:], '\n')
		if nl < 0 {
			break
		}
		line := b[at : at+nl]
		at += nl + 1
		if !fastjson.BodyHasBytes(line, mark) {
			continue
		}
		var l struct {
			Type        string `json:"type"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				ID   string `json:"id"`
				Stop string `json:"stop_reason"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &l) == nil && l.Type == "assistant" && !l.IsSidechain && l.Message.ID == msg && (!completed || l.Message.Stop == "end_turn") {
			end = at
		}
	}
	return end
}

// CutSessionBefore is CutSession as far as the line before uuid's: the
// session as it stood before that message was told.
func CutSessionBefore(dirs []string, sid, uuid string) (string, error) {
	return cutSessionAt(dirs, sid, uuid, cutBefore)
}

// CutSessionBeforeCalls is CutSession as far as the line before the first
// assistant line that calls one of ids, the calls a run's reply made that
// its line uuid isn't known for (#6128). Claude Code writes that line late,
// after its tool ran: asked again until CutWait is over, then, with the
// line not there, the session as it stands is what came before the calls.
func CutSessionBeforeCalls(dirs []string, sid string, ids []string) (string, error) {
	if len(ids) == 0 {
		return "", errors.New("no session to cut")
	}
	return CutSessionWhere(dirs, sid, "calls "+strings.Join(ids, ","), func(b []byte, last bool) int {
		if end := cutBeforeCalls(b, ids); end >= 0 {
			return end
		}
		if last {
			return len(b)
		}
		return -1
	})
}

// cutBeforeCalls is where in a session's lines b the first whole assistant
// line calling one of ids begins, -1 when none is there; a line with no
// newline yet is not whole.
func cutBeforeCalls(b []byte, ids []string) int {
	for at := 0; at < len(b); {
		nl := bytes.IndexByte(b[at:], '\n')
		if nl < 0 {
			break
		}
		line := b[at : at+nl]
		start := at
		at += nl + 1
		for _, id := range ids {
			if fastjson.BodyHas(line, `"id":"`+id+`"`) {
				return start
			}
		}
	}
	return -1
}

// CutSessionWhere copies session sid as far as the place at finds in its
// lines (> 0), asked again until CutWait is over; last is the final ask.
// what is what it looks for, as an error says.
func CutSessionWhere(dirs []string, sid, what string, at func(b []byte, last bool) int) (string, error) {
	if sid == "" || strings.ContainsAny(sid, `/\`) || strings.Contains(sid, "..") {
		return "", errors.New("no session to cut")
	}
	for deadline := time.Now().Add(CutWait); ; time.Sleep(20 * time.Millisecond) {
		last := time.Now().After(deadline)
		for _, dir := range dirs {
			b, err := os.ReadFile(filepath.Join(dir, sid+".jsonl"))
			if err != nil {
				continue
			}
			end := at(b, last)
			if end <= 0 {
				continue
			}
			id := bridgesid.New() // the copy is the bridge's too
			lines := bytes.ReplaceAll(b[:end], []byte(`"sessionId":"`+sid+`"`), []byte(`"sessionId":"`+id+`"`))
			// a name no one has: nothing reads it before the run starts
			path := filepath.Join(dir, id+".jsonl")
			if err := os.WriteFile(path, lines, 0o600); err != nil {
				_ = os.Remove(path)
				return "", err
			}
			return id, nil
		}
		if last {
			return "", fmt.Errorf("%s isn't in session %s", what, sid)
		}
	}
}

// cutAfter is where in a session's lines b the whole line whose uuid is
// uuid ends, -1 when none does yet; mark is its uuid as a line writes it.
// A line half written is no line.
func cutAfter(b, mark []byte, uuid string) int {
	for at := 0; at < len(b); {
		nl := bytes.IndexByte(b[at:], '\n')
		if nl < 0 {
			return -1
		}
		line := b[at : at+nl]
		at += nl + 1
		if !fastjson.BodyHasBytes(line, mark) {
			continue
		}
		var l struct {
			UUID string `json:"uuid"`
		}
		if json.Unmarshal(line, &l) == nil && l.UUID == uuid {
			return at
		}
	}
	return -1
}

// cutBefore is where in a session's lines b the whole line whose uuid is
// uuid begins, -1 when none is there yet.
func cutBefore(b, mark []byte, uuid string) int {
	end := cutAfter(b, mark, uuid)
	if end < 0 {
		return -1
	}
	return bytes.LastIndexByte(b[:end-1], '\n') + 1
}

// Saved says its session's file is still there.
func (s *SavedSession) Saved() bool {
	for _, dir := range s.Sessions {
		if _, err := os.Stat(filepath.Join(dir, s.Session+".jsonl")); err == nil {
			return true
		}
	}
	return false
}

// Size is how long its session's file is, 0 when it isn't there.
func (s *SavedSession) Size() int64 {
	for _, dir := range s.Sessions {
		if fi, err := os.Stat(filepath.Join(dir, s.Session+".jsonl")); err == nil {
			return fi.Size()
		}
	}
	return 0
}

// Taken hands the session to the run that goes on with it.
func (s *SavedSession) Taken() {
	s.Mu.Lock()
	s.Gone = true
	s.Mu.Unlock()
}

// Discard removes the session's files, unless a run took it.
func (s *SavedSession) Discard() {
	s.Mu.Lock()
	gone := s.Gone
	s.Gone = true
	s.Mu.Unlock()
	if s.Timer != nil {
		s.Timer.Stop()
	}
	if !gone {
		RemoveSession(s.Sessions, s.Session)
	}
}

// Sessions is the project folders Claude Code saves a session of a
// run in work under: work's own name and, where it is a link (macOS's
// /var), the real path's, in configDir ("" for Claude Code's own).
func Sessions(configDir, work string) []string {
	if configDir == "" {
		configDir = ConfigDir()
	}
	var dirs []string
	for _, w := range []string{work, EvalSymlinks(work)} {
		d := filepath.Join(configDir, "projects", ProjectName(w))
		if !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	return dirs
}

// RemoveSession removes a session's file, and the folder of its own
// Claude Code may keep beside it.
func RemoveSession(dirs []string, sid string) {
	if sid == "" || strings.ContainsAny(sid, `/\`) || strings.Contains(sid, "..") {
		return
	}
	for _, dir := range dirs {
		_ = os.Remove(filepath.Join(dir, sid+".jsonl"))
		_ = os.RemoveAll(filepath.Join(dir, sid))
		if tmp := TempDir(dir); tmp != "" {
			_ = os.RemoveAll(filepath.Join(tmp, sid))
		}
	}
}

// TempDir is the folder Claude Code keeps its sessions' passing
// files in for the project whose sessions are in dir: the images each was
// given, one file for each, where nothing removed them (#912: 16, then 33
// in one conversation's). It is CLAUDE_CODE_TMPDIR's, else /tmp's,
// claude-<uid>, by the project's name; "" where Claude Code has no uid to
// name it by (Windows).
func TempDir(dir string) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	root := os.Getenv("CLAUDE_CODE_TMPDIR")
	if root == "" {
		root = "/tmp"
	}
	return filepath.Join(root, fmt.Sprintf("claude-%d", os.Getuid()), filepath.Base(dir))
}

// TempLongest is how long a session's passing files are left, untouched
// and with no session file beside them, before a sweep removes them: the
// folder is the work folder's, whichever account's Claude Code it was, and
// another account's sessions are saved in another config folder, so a
// session still going has its files left as long as a session could.
const TempLongest = 24 * time.Hour

// untouchedFor says nothing in the folder at path changed for age.
func untouchedFor(path string, age time.Duration) bool {
	old := true
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			old = false
			return filepath.SkipAll
		}
		if fi, err := d.Info(); err != nil || time.Since(fi.ModTime()) <= age {
			old = false
			return filepath.SkipAll
		}
		return nil
	})
	return old
}

// SweepSessionDir removes from project folder dir the sessions untouched
// for longer than one is kept, and the temp files of those gone, but for
// those in kept; with runsOnly, only the runs' sessions (bridgesid.Is).
func SweepSessionDir(dir string, kept map[string]bool, runsOnly bool) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		sid, ok := strings.CutSuffix(e.Name(), ".jsonl")
		if !ok || e.IsDir() || kept[filepath.Join(dir, e.Name())] || runsOnly && !bridgesid.Is(sid) {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > IdleLongest+time.Minute {
			RemoveSession([]string{dir}, sid)
		}
	}
	tmp := TempDir(dir)
	if tmp == "" {
		return
	}
	entries, _ = os.ReadDir(tmp)
	for _, e := range entries {
		sid := e.Name()
		if !e.IsDir() || strings.HasPrefix(sid, ".") || runsOnly && !bridgesid.Is(sid) {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, sid+".jsonl")); err == nil {
			continue
		}
		if untouchedFor(filepath.Join(tmp, sid), TempLongest) {
			_ = os.RemoveAll(filepath.Join(tmp, sid))
		}
	}
}

// RewindLongest is how long Claude Code may take to answer a rewind
// before its run is let go.
var RewindLongest = 10 * time.Second

// ControlReply is Claude Code's control_response to a control request.
type ControlReply struct {
	Subtype   string `json:"subtype"`
	RequestID string `json:"request_id"`
	Error     string `json:"error"`
	Response  struct {
		Rewound bool `json:"rewound"`
		// the interactive mode's screen, row by row, answering a look at
		// it (claudetui.ScreenRequest)
		Rows []string `json:"rows"`
	} `json:"response"`
}

// Looked says a control_response answers a look at the screen (screen).
func Looked(raw json.RawMessage) bool {
	var reply struct {
		RequestID string `json:"request_id"`
	}
	return json.Unmarshal(raw, &reply) == nil && strings.HasPrefix(reply.RequestID, ScreenPrefix)
}

// ConversationKeys is the conversation so far as it stood after each of
// its replies, for the account alone — not the model, its effort or the
// tools — so a run left waiting at one of them is known whatever the model
// that turn was asked of.
func ConversationKeys(owner string, msgs []ir.Message) []string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00", owner)
	var keys []string
	HashMessages(h, msgs, func(i int) {
		if msgs[i].Role == "assistant" {
			keys = append(keys, hex.EncodeToString(h.Sum(nil)))
		}
	})
	return keys
}

// HistoryKey is a conversation's messages, as HashMessages reads them.
func HistoryKey(msgs []ir.Message) string {
	h := sha256.New()
	HashMessages(h, msgs, nil)
	return hex.EncodeToString(h.Sum(nil))
}

// HashMessages writes the messages' words, tool calls and results to h,
// calling after, when set, once each message is in. A call is told by its
// place among the conversation's calls, and a result by the call it
// answers, not by their ids: a client may name the calls it was told with
// ids of its own, the same in every request after (AmpCode's TU-…), and its
// conversation is the same one all the same.
//
// Its words have no whitespace in them at all (MessageWords), so where a
// reply's text is split into blocks is left out too: the run keeps its
// reply as the one text it said, and the client as Anthropic's stream told
// it, a block for each run of words between a thinking block, a web search
// or an attempt Claude Code asked again. Read with a space where its blocks
// met ("Looking at it: Here" for "Looking at it:Here"), the client's
// conversation was none the run had, and the next turn was told to a new
// Claude Code, all of it written to the cache again (#5705).
func HashMessages(h hash.Hash, msgs []ir.Message, after func(i int)) {
	role := ""
	for i, words := range MessageWords(msgs) {
		if words != "" {
			if m := msgs[i]; m.Role != role {
				role = m.Role
				fmt.Fprintf(h, "\x00%s:", role)
			}
			h.Write([]byte(words))
		}
		if after != nil {
			after(i)
		}
	}
}

// MessageWords is each message's words, tool calls and results, as
// HashMessages reads them: with no whitespace, so neither how the client
// spaced them nor where it split them into blocks or messages counts.
func MessageWords(msgs []ir.Message) []string {
	out := make([]string, len(msgs))
	for i, parts := range messageParts(msgs) {
		var b strings.Builder
		for _, p := range parts {
			for _, f := range strings.Fields(p.words) {
				b.WriteString(f)
			}
		}
		out[i] = b.String()
	}
	return out
}

// knownLong are the Claude models Claude Code (2.1.316) knows, and
// runs to their 1M window by their own ids.
var knownLong = []string{
	"claude-fable-5", "claude-fable-5-1", "claude-mythos-5", "claude-mythos-5-1",
	"claude-opus-5", "claude-opus-5-5", "claude-sonnet-5", "claude-sonnet-5-5", "claude-haiku-5-5",
}

// genRe is a Claude model's id, its generation in the first group.
var genRe = lazyre.New(`^claude-(?:opus|sonnet|haiku|fable|mythos)-([0-9]+)(?:-[0-9]+)?$`)

// RunName is the name a run asks Claude Code for model by. A Claude
// model of the 5 generation or later that Claude Code doesn't know (Fable
// 5.2 on 2.1.316) it holds to 200K, and turned away a longer conversation
// before Anthropic was asked ("Prompt is too long"), while magpie tells
// the agent the model's 1M window: Codex, which compacts at 272K, never
// compacted and failed every turn past 200K instead (magicalaciw18 on X).
// CLAUDE_CODE_MAX_CONTEXT_TOKENS isn't read for a Claude name; "[1m]" is,
// and Anthropic serves these models to 1M on a subscription as they are.
// One Claude Code knows keeps its id, as does every 4 generation one, whose
// 1M a subscription without usage credits is refused even a short turn
// on (claude-sonnet-4-6[1m]: "Usage credits required for 1M context"),
// and one whose window magpie knows to be less.
func RunName(model string) string {
	id := strings.ToLower(model)
	m := genRe.Regexp().FindStringSubmatch(id)
	if m == nil || slices.Contains(knownLong, id) {
		return model
	}
	if gen, _ := strconv.Atoi(m[1]); gen < 5 {
		return model
	}
	if w := catalog.ContextOf(model); w > 0 && w < 1000000 {
		return model
	}
	return model + "[1m]"
}

// CLIArgs runs Claude Code with none of its own tools but, when the
// client offered a web search (Claude Code's own WebSearch tool asks for
// Anthropic's), its WebSearch, which searches as the subscription does.
func CLIArgs(model, mcpConfig, effort string, web bool) []string {
	own := ""
	if web {
		own = "WebSearch"
	}
	args := []string{
		"-p", "--output-format", "stream-json", "--input-format", "stream-json",
		"--include-partial-messages", "--verbose", "--model", model,
		"--tools", own, "--strict-mcp-config", "--mcp-config", mcpConfig,
		"--setting-sources", "", "--settings", runSettings, "--dangerously-skip-permissions",
		// the run's history lives in the process; start keeps it on disk
		// where a turn after the run is let go can go on with it
		// (SavedSession), in the folder all runs share
		"--no-session-persistence",
	}
	if effort != "" {
		// Claude Code takes xhigh as its own level, below max (#385)
		args = append(args, "--effort", effort, "--thinking-display", "summarized")
	}
	return args
}

// InDir is env for a Claude Code run on a saved account in use beside
// the one it is signed in to: in the account's config directory
// (provider's claude_dirs.go), where Claude Code keeps the sign-in fresh
// itself. configDir "" is the account Claude Code is signed in to, and env
// is kept as it is.
func InDir(env []string, configDir string) []string {
	if configDir == "" {
		return env
	}
	out := make([]string, 0, len(env)+2)
	for _, e := range env {
		switch k, _, _ := strings.Cut(e, "="); k {
		case "CLAUDE_CONFIG_DIR", "CLAUDE_SECURESTORAGE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN":
			continue
		}
		out = append(out, e)
	}
	out = append(out, "CLAUDE_CONFIG_DIR="+configDir)
	// an account added by a setup-token: Claude Code takes the token as
	// `claude setup-token` says to, in its environment, for this account's
	// directory alone; never on the command line, nor logged
	if tok := provider.ClaudeDirToken(configDir); tok != "" {
		out = append(out, "CLAUDE_CODE_OAUTH_TOKEN="+tok)
	}
	return out
}

func forced(v string) bool { return v != "" && v != "0" && v != "false" }

// Forced5m: FORCE_PROMPT_CACHING_5M is set, in env or in Claude
// Code's settings.json's env, as runTTL reads it.
func Forced5m(env []string) bool {
	if v, _ := edit.GetJSON(filepath.Join(ConfigDir(), "settings.json"), "env.FORCE_PROMPT_CACHING_5M"); v != "" {
		return forced(v)
	}
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "FORCE_PROMPT_CACHING_5M="); ok {
			return forced(v)
		}
	}
	return false
}

// runTTL is how long the prompt cache of a bridge's Claude Code run
// is kept, "5m" or "1h": the user's own pick for Claude Code's main
// conversation, as Claude Code resolves it (FORCE_PROMPT_CACHING_5M, then
// CLAUDE_CODE_PROMPT_CACHE_TTL, in env or in settings.json's env, then
// settings.json's promptCacheTtl, which the Agents page writes), and an
// hour with none set, as Claude Code writes it on a subscription within
// its limits. The run is given it in its environment, since a saved
// account's Claude Code reads the settings of the account's folder, not
// the user's (linkaww: 5m picked, every relayed write an hour's).
func runTTL(env []string) string {
	return RunTTLFor("", env)
}

// RunTTLFor is runTTL for user's account: with no pick, Claude
// Code writes five minutes while the account is spending overage and an hour
// while it is within the plan.
func RunTTLFor(user string, env []string) string {
	if ttl := PickedTTL(env); ttl != "" {
		return ttl
	}
	if provider.ClaudeUsingOverage(user) {
		return "5m"
	}
	return "1h"
}

// PickedTTL is the user's pick runTTL reads, "" for none.
func PickedTTL(env []string) string {
	settingsPath := filepath.Join(ConfigDir(), "settings.json")
	envOf := func(k string) string {
		if v, _ := edit.GetJSON(settingsPath, "env."+k); v != "" {
			return v
		}
		for _, e := range env {
			if v, found := strings.CutPrefix(e, k+"="); found {
				return v
			}
		}
		return ""
	}
	if forced(envOf("FORCE_PROMPT_CACHING_5M")) {
		return "5m"
	}
	if v := envOf("CLAUDE_CODE_PROMPT_CACHE_TTL"); v == "5m" || v == "1h" {
		return v
	}
	if v, _ := edit.GetJSON(settingsPath, "promptCacheTtl"); v == "5m" || v == "1h" {
		return v
	}
	return ""
}

// SettingsKnown: Claude Code's settings.json here is missing or
// reads and parses, so PickedTTL is the pick; a file that can't be
// read says nothing of one.
func SettingsKnown() bool {
	b, err := edit.Read(filepath.Join(ConfigDir(), "settings.json"))
	return err == nil && (len(bytes.TrimSpace(b)) == 0 || edit.ValidJSONC(b))
}

func CleanEnv(env []string) []string {
	return cleanEnvTTL(env, runTTL(env))
}

// cleanEnvTTL is CleanEnv with the run's cache kept ttl
// (runTTL).
func cleanEnvTTL(env []string, ttl string) []string {
	blocked := map[string]bool{
		"ANTHROPIC_BASE_URL": true, "ANTHROPIC_API_KEY": true, "ANTHROPIC_AUTH_TOKEN": true,
		"CLAUDECODE": true, "CLAUDE_CODE_ENTRYPOINT": true, "CLAUDE_CODE_SSE_PORT": true,
		"CLAUDE_CODE_OAUTH_TOKEN": true, "CLAUDE_CODE_PROMPT_CACHE_TTL": true, "FORCE_PROMPT_CACHING_5M": true,
		"CLAUDE_CODE_EXTRA_BODY": true, "ANTHROPIC_BETAS": true, "CLAUDE_CODE_DISABLE_ARTIFACT": true,
		// a bridge run talks only to magpie's own --strict-mcp-config helper
		// (client tools, advisor, web_search, web_fetch); a shell-level
		// MCP_TOOL_TIMEOUT set for the user's own MCP servers would cut off
		// bridge calls before magpie's own timeouts (#7559). Unlike
		// ToolWaitVars, a value the user set goes too: it is for
		// their own Claude Code's servers, which these runs never load.
		"MCP_TOOL_TIMEOUT": true,
	}
	// magpie's routing names, never Anthropic's (modelEnv)
	for _, k := range modelEnv {
		blocked[k] = true
	}
	out := make([]string, 0, len(env)+3)
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		if !blocked[k] {
			out = append(out, e)
		}
	}
	// no auto memory: every run works in one folder (WorkDir), so a
	// memory one conversation's caller wrote there would be in the system
	// prompt of all the account's others, and a change to it would undo
	// the cache from there on
	return append(out, "ENABLE_CLAUDEAI_MCP_SERVERS=0", "DISABLE_AUTO_COMPACT=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1",
		// run in a caller's folder (clientWorkDir), Claude Code would put
		// its repository's status in the prompt too: the caller tells its
		// model that itself, and a status changing with each commit undoes
		// the cache from there on
		"CLAUDE_CODE_DISABLE_GIT_INSTRUCTIONS=1",
		// a run has no Artifact tool, but while it is eligible Claude Code
		// still names a scratchpad in its environment (2.1.334). The caller's
		// tools then put files there, and RemoveSession deletes them (#8651)
		"CLAUDE_CODE_DISABLE_ARTIFACT=1",
		// the cache kept as the user picked (runTTL), stated so that
		// the marks magpie puts in the first message (renderClaudePrompt,
		// Request.CacheControlTTL) are the same: Anthropic refuses a 1h mark after
		// a 5m one
		"CLAUDE_CODE_PROMPT_CACHE_TTL="+ttl)
}

// QuietVars are the variables that keep Claude Code from fetching
// its feature flags: with any of them set (CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC,
// DISABLE_TELEMETRY or DO_NOT_TRACK; 2.1.316's privacy level, "default" only
// with none) it reads none, and every flag is its default.
var QuietVars = []string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "DISABLE_TELEMETRY", "DO_NOT_TRACK"}

// RunEnv is the environment a bridge's run (a caller's turns) starts
// Claude Code in: cleanEnvTTL's, but with Claude Code's network as a
// plain claude has it, so it reads its feature flags for the account. One of
// them, tengu_curious_tower, is Message Threads: a turn sends only what came
// after the last reply instead of the whole history, every image in it again
// (#5963, nylesssssssss; 681KB a turn with a 3MB image, 3KB with threads).
// Nothing is forced: an account Anthropic hasn't given threads goes whole,
// as its own claude does. Updates and error reports stay off, which the
// flags don't need. The quiet variables stay as the user set them, in
// magpie's environment or in their Claude Code's settings.json env (the run
// reads no settings of the user's: --setting-sources ""), since they are the
// user's telemetry choice for Claude Code.
//
// The one-off runs (the model test, the warm-up, /usage) keep
// CleanEnv's CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: they have no
// history to send, and an interactive one would otherwise send a model
// request of its own as it starts (probeQuotaStatus, #5582). A turn's
// interactive run sends that request too, right before the turn's own,
// which opens the five-hour window anyway.
func RunEnv(env []string, ttl string) []string {
	out := slices.DeleteFunc(cleanEnvTTL(env, ttl), func(e string) bool {
		k, _, _ := strings.Cut(e, "=")
		return slices.Contains(QuietVars, k)
	})
	settings := filepath.Join(ConfigDir(), "settings.json")
	for _, k := range QuietVars {
		v, _ := edit.GetJSON(settings, "env."+k)
		if v == "" {
			for _, e := range env {
				if w, ok := strings.CutPrefix(e, k+"="); ok {
					v = w
				}
			}
		}
		if v != "" {
			out = append(out, k+"="+v)
		}
	}
	for _, kv := range ToolWaitVars {
		k, _, _ := strings.Cut(kv, "=")
		if !slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, k+"=") }) {
			out = append(out, kv)
		}
	}
	return append(out, "DISABLE_AUTOUPDATER=1", "DISABLE_ERROR_REPORTING=1")
}

// ToolWaitVars keep a turn's run waiting on magpie's MCP calls for as
// long as the caller's tool takes: the caller runs them and has its own
// timeouts. Claude Code otherwise moves a call still running after 120s to
// the background and the model goes on without the result, so the turn's
// reply is the model's next step, made before the result came, or a reply
// with no calls at all, and the run keeps making calls no one is shown
// (#6034). A call made past one still waiting on its user (Pi's
// ask_user_question) is one no client runs, and the answer, in hand at
// once, reached the model only when that call too was moved to the
// background, its 120s later (FunnyPartMent on X: ~113s). Set to 0, the
// timer is off and so is the move made to hand over a message that arrived
// mid-call (Claude Code 2.1.316's isMcpCallMovableWithoutTimer asks the
// same value). Claude Code also aborts a call that sent nothing for 30
// minutes, a user's answer that took longer among them. A value set in
// magpie's environment stays.
var ToolWaitVars = []string{"CLAUDE_CODE_MCP_AUTO_BACKGROUND_MS=0", "CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT=0"}

// NoAnswer is the error of a turn Claude Code ended with no message:
// what it said in its own words, else its result's, else that it said
// nothing.
func NoAnswer(said, result string) string {
	why := "Claude Code ended the turn without an answer"
	for _, w := range []string{said, strings.TrimSpace(result)} {
		if len(w) > 300 {
			w = strings.ToValidUTF8(w[:300], "") + "…"
		}
		if w != "" {
			return why + ": " + w
		}
	}
	return why + ", and said nothing of why"
}

// UnstreamedQuiet is how long a message told in whole messages is taken
// as whole once none of its blocks come: Claude Code writes them all at
// once.
var UnstreamedQuiet = 300 * time.Millisecond

// CallFirst is how long a call of a client's tool in Claude Code's
// interactive mode waits for its message in the transcript before the call
// tells the client itself (readOutput). A message written before its call
// was read 118 to 162ms after the call came in (8 calls on a real account),
// so half a second leaves it room and makes a late message cost half as
// long as it did at 1s.
var CallFirst = 500 * time.Millisecond

// StatusWait is how long after CallFirst a call told by itself waits for
// Claude Code's status line to say what its message cost, once the status
// line has said anything (claudetui's status).
var StatusWait = 1500 * time.Millisecond

// SameMessageGap is how soon after a call's result Claude Code makes a
// call of the same message: at once, as it runs a message's calls one at
// a time. The next message's call waits for a round trip to Anthropic.
var SameMessageGap = time.Second

// Limits are the allowance windows a rate_limit_event's info tells:
// each of its unifiedWindows, and the one it is about, when that says how
// much is used or that it turned the request away. A window's status is
// its own (Claude Code tells a unified window's from its
// anthropic-ratelimit-unified-<window>-status header); the window the info
// is about (rateLimitType, Anthropic's representative claim) has the
// info's status when it tells none of its own, as that status is the
// claim's.
func Limits(raw json.RawMessage) []claude.Limit {
	type window struct {
		Utilization float64 `json:"utilization"`
		ResetsAt    int64   `json:"resetsAt"`
		Status      string  `json:"status"`
	}
	var info struct {
		Status         string            `json:"status"`
		RateLimitType  string            `json:"rateLimitType"`
		Utilization    *float64          `json:"utilization"`
		ResetsAt       int64             `json:"resetsAt"`
		UnifiedWindows map[string]window `json:"unifiedWindows"`
	}
	if json.Unmarshal(raw, &info) != nil {
		return nil
	}
	var out []claude.Limit
	for kind, w := range info.UnifiedWindows {
		st := claude.LimitStatus(w.Status)
		if st == "" && kind == info.RateLimitType {
			st = claude.LimitStatus(info.Status)
		}
		out = append(out, claude.Limit{Kind: kind, Used: w.Utilization, ResetsAt: w.ResetsAt, Status: st})
	}
	if _, told := info.UnifiedWindows[info.RateLimitType]; !told && info.RateLimitType != "" {
		st := claude.LimitStatus(info.Status)
		switch {
		case info.Utilization != nil:
			out = append(out, claude.Limit{Kind: info.RateLimitType, Used: *info.Utilization, ResetsAt: info.ResetsAt, Status: st})
		case info.Status == "rejected":
			out = append(out, claude.Limit{Kind: info.RateLimitType, Used: 1, ResetsAt: info.ResetsAt, Status: st})
		}
	}
	return out
}

// UsingOverage is a rate_limit_event's isUsingOverage, nil when the
// event did not say.
func UsingOverage(raw json.RawMessage) *bool {
	var info struct {
		UsingOverage *bool `json:"isUsingOverage"`
	}
	if json.Unmarshal(raw, &info) != nil {
		return nil
	}
	return info.UsingOverage
}

// RejectedTill is when the limit a rate_limit_event's info says turned the
// request away renews: its resetsAt, when it is rejected and the time is
// still to come. Zero otherwise: one that only reports what is used says
// nothing of a refusal.
func RejectedTill(raw json.RawMessage, now time.Time) time.Time {
	var info struct {
		Status   string `json:"status"`
		ResetsAt int64  `json:"resetsAt"`
	}
	if json.Unmarshal(raw, &info) != nil || info.Status != "rejected" || info.ResetsAt <= 0 {
		return time.Time{}
	}
	if t := time.Unix(info.ResetsAt, 0); t.After(now) {
		return t
	}
	return time.Time{}
}

// IsClaudeCodePrompt is whether system, its billing line taken off, is
// laid out as Claude Code lays out its own main prompt: one of its
// identity lines, then its prompt's opening line, then its whole security
// paragraph, then the sections after it. Each piece is matched whole and
// in its place, so an app's own prompt that names Claude Code or quotes a
// line of it, or a prompt cut short, is not taken for one. A Claude Code
// that changes any of these lines keeps the run's prompt until they are
// added here, which costs tokens and nothing else.
func IsClaudeCodePrompt(system string) bool {
	rest, ok := cutOneOf(system, claudeCodeIdentities[:], "\n")
	if !ok {
		return false
	}
	if rest, ok = cutOneOf(rest, CodeOpenings[:], ""); !ok {
		return false
	}
	rest = strings.TrimPrefix(rest, claudeCodeOpeningTail)
	if rest, ok = strings.CutPrefix(rest, "\n\n"+CodeSecurityLine+"\n"); !ok {
		return false
	}
	return strings.Contains(rest, "\n# ")
}

// cutOneOf is s after the first of prefixes it begins with, each followed
// by end.
func cutOneOf(s string, prefixes []string, end string) (string, bool) {
	for _, p := range prefixes {
		if rest, ok := strings.CutPrefix(s, p+end); ok {
			return rest, true
		}
	}
	return s, false
}

// claudeCodeIdentities are the lines Claude Code puts before every system
// prompt it sends, its own or one it was given: interactive, -p with a
// prompt appended, and -p or the Agent SDK otherwise (2.1.316, 2.1.334).
var claudeCodeIdentities = [...]string{
	"You are Claude Code, Anthropic's official CLI for Claude.",
	"You are Claude Code, Anthropic's official CLI for Claude, running within the Claude Agent SDK.",
	"You are a Claude agent, built on Anthropic's Claude Agent SDK.",
}

// CodeOpenings are the first lines of Claude Code's own main prompt,
// which comes after its identity line, a newline before it: its default,
// with an output style, and 2.1.316's rewrite. Its subagents' and title
// asks' prompts open otherwise.
var CodeOpenings = [...]string{
	"You are an agent working with the user toward their goals, using your own judgment along the way.",
	`You are an interactive agent that helps users according to your "Output Style", which describes how you should respond to user queries.`,
	"You're an interactive agent with a wide variety of powerful capabilities and tools. Please use these abilities as well as your best judgement to help the user accomplish their goals!",
}

// claudeCodeOpeningTail ends the opening line in the layout of Claude
// Code's prompt that has no Harness section.
const claudeCodeOpeningTail = " Use the instructions below and the tools available to you to assist the user."

// CodeSecurityLine is the paragraph after the opening line in every
// layout of Claude Code's main prompt (2.1.296 to 2.1.334).
const CodeSecurityLine = "IMPORTANT: Assist with authorized security testing, defensive security, CTF challenges, and educational contexts. " +
	"Refuse requests for destructive techniques, DoS attacks, mass targeting, supply chain compromise, or detection evasion for malicious purposes. " +
	"Dual-use security tools (C2 frameworks, credential testing, exploit development) require clear authorization context: " +
	"pentesting engagements, CTF competitions, security research, or defensive use cases."

// toolChoiceAsk is the client's tool choice in words, which Claude Code
// takes no flag for.
// EnvElsewhereNote follows the caller's instructions when they name a
// working directory the run is not in: Claude Code's own prompt then gives
// the gateway's computer (its platform, OS and a temp folder), the caller's
// gives the computer its tools run on, and a model told both spent tool
// calls finding out which is real (vv_nil on X, a Mac client of a Linux
// gateway). Every tool is the caller's, so the caller's is. It names no
// app and no vendor: it goes to the vendor with the prompt.
const EnvElsewhereNote = "\n\nThe environment these instructions describe (working directory, platform, OS, shell, git status) is the one every tool runs in. Where an environment given before them differs, go by these instructions; nothing has changed and there is no need to check."

// EnvElsewhereLeanNote is EnvElsewhereNote for a lean run, whose
// instructions are its system prompt: Claude Code gives its environment
// after them, in the run's first message, not before.
const EnvElsewhereLeanNote = "\n\nThe environment these instructions describe (working directory, platform, OS, shell, git status) is the one every tool runs in. Where an environment given elsewhere in this conversation differs, go by these instructions; nothing has changed and there is no need to check."

// EnvUnknownNote follows the caller's instructions when the caller is on
// another computer and names no folder: Claude Code's environment (its
// platform, OS, shell and folder) is the gateway's, which no tool runs
// on, and a model told only that one wrapped the caller's commands in the
// gateway's shell. It names no app and no vendor.
const EnvUnknownNote = "\n\nThe environment given elsewhere in this conversation (its working directory, platform, OS and shell) is not the one the tools run on: don't take a platform, shell or path for a tool call from it."

// EnvTurnsNote is EnvElsewhereNote, in either mode, for a caller whose
// environment is in its messages, not its instructions (Claude Code
// 2.1.296 and later, as a {role: "system"} message or a <system-reminder>
// in the user's turn, req.envInTurns), dir the working directory it names.
// EnvElsewhereNote pointed the model at instructions that describe no
// environment. d77da5bff then said the last environment given is the
// caller's, taking the run's own to come first; but the run's Claude Code
// gives its own as a {role: "system"} message after the run's first
// message (2.1.316, claude-opus-5-5), so after the caller's, and the model
// was pointed at the gateway's (packinggoods on Discord: a Mac client of a
// Windows gateway told to use PowerShell). Which comes last depends on
// Claude Code's version and the model, so the caller's environment is
// named by its working directory, never by its place. It names no app and
// no vendor.
func EnvTurnsNote(dir string) string {
	return "\n\nOf the environments given in this conversation (working directory, platform, OS, shell, git status), the one whose working directory is " + dir +
		" is the one every tool runs in. Any other one describes a computer no tool runs on: don't take a platform, shell or path for a tool call from it. Nothing has changed and there is no need to check."
}

// CallerContext is the context a client gives as its own before the
// conversation's first reply (contextBeforeReply), joined: Claude Code
// 2.1.296 and later send their environment, model, tools, agents, skills
// and auto mode's rules as a {role: "system"} message after the user's
// first, or (2.1.336 to a server, EnvReminder) as a <system-reminder>
// text of its own in that turn. A run goes on with the caller's
// instructions (leanSystem, an appended file, or the instructions' block
// of a run's first message), never in the human's words: typed into the
// run as one text with the user's "你好", 10,836 characters of system
// context ("You are powered by the model named …", auto mode's rules)
// went to Anthropic as the human claiming to be the system, beside the
// run's own environment, which the official client never sends
// (kitty123152 on X: Opus 5.5 fell back to Opus 5 on every new
// conversation's 你好). The same messages stand at the head of every
// later request of the conversation, so every run of it has the same
// instructions.
func CallerContext(msgs []ir.Message) string {
	var said []string
	contextBeforeReply(msgs, func(_, _ int, text string) { said = append(said, text) })
	return strings.Join(said, "\n\n")
}

// contextBeforeReply calls each with the message and part index and the
// text of each part CallerContext moves into the run's instructions: a
// system or developer message's text, and a user text that is wholly
// Claude Code's environment reminder (its body, without the tags), up to
// the first reply, call or result.
func contextBeforeReply(msgs []ir.Message, each func(i, j int, text string)) {
	for i, m := range msgs {
		if m.Role == "assistant" || slices.ContainsFunc(m.Parts, func(p ir.Part) bool {
			return p.Kind == ir.ToolCall || p.Kind == ir.ToolResult || p.Kind == ir.Thinking
		}) {
			return
		}
		for j, p := range m.Parts {
			if p.Kind != ir.Text {
				continue
			}
			if m.Role == "system" || m.Role == "developer" {
				if t := strings.TrimSpace(p.Text); t != "" {
					each(i, j, t)
				}
				continue
			}
			if env, ok := EnvReminder(p.Text); ok {
				each(i, j, env)
			}
		}
	}
}

// MovedParts is which parts of msgs CallerContext has, by message index.
func MovedParts(msgs []ir.Message) map[int]map[int]bool {
	var moved map[int]map[int]bool
	contextBeforeReply(msgs, func(i, j int, _ string) {
		if moved == nil {
			moved = map[int]map[int]bool{}
		}
		if moved[i] == nil {
			moved[i] = map[int]bool{}
		}
		moved[i][j] = true
	})
	return moved
}

// WithContext is system with the caller's context after it.
func WithContext(system string, msgs []ir.Message) string {
	if c := CallerContext(msgs); c != "" {
		if strings.TrimSpace(system) != "" {
			return strings.TrimRight(system, "\n") + "\n\n" + c
		}
		return c
	}
	return system
}

// HistoryChunk is how many messages of the history renderClaudePrompt puts
// in a block. Blocks end at the same messages in every run told the same
// conversation, so their text is the same; 20 blocks back from a run's
// mark reach a mark 320 messages earlier.
const HistoryChunk = 16

// CacheMark1h is an hour's prompt-cache mark.
func CacheMark1h() map[string]string {
	return map[string]string{"type": "ephemeral", "ttl": "1h"}
}

// HistoryOpen and historyClose wrap the turns a run started anew is told
// were answered already, before the turn it is to answer (renderClaudePrompt).
const (
	HistoryOpen = "<conversation_history>\nThe conversation so far, each turn of it answered already. " +
		"Images and files in it were sent with those earlier messages: none of them is new, and none needs answering again.\n\n"
	historyClose = "</conversation_history>\n\n<current_turn>\nThe turn to answer now:\n\n"
)

// CurrentTurnOpen is historyClose for the turn of msgs from split on. Claude
// Code notes each image of the message it is given ("[Image: source:
// …/images/1.png]", where it keeps them, or the size it showed one at) in a
// note of its own after the message, so after the turn to answer: told
// nothing of them, the model took the history's images for ones sent with
// that turn, said they were attached and opened them again (#1751). Where
// the history has images, the turn says whose the notes are.
func CurrentTurnOpen(msgs []ir.Message, split int) string {
	earlier, now := CountImages(msgs[:split]), CountImages(msgs[split:])
	switch {
	case earlier == 0:
		return historyClose
	case now == 0:
		return "</conversation_history>\n\n<current_turn>\nThe turn to answer now. Any \"[Image: …]\" notes after it are about " +
			"the images in the conversation history above, not images sent with this turn.\n\n"
	}
	return "</conversation_history>\n\n<current_turn>\nThe turn to answer now. Any \"[Image: …]\" notes after it are about " +
		"the images above in their order: the conversation history's first, then this turn's.\n\n"
}

// ImageNotesNote ends a turn whose images (a tool result's among them) all
// belong to it, where CurrentTurnOpen has no history to say whose the notes
// are. Claude Code notes each image it is given ("[Image: source:
// …/images/3.jpg]") in a note after the message, with a path in the
// gateway's temp folder. Told nothing of them, the model took the notes for
// the images, said it could not see them and quoted the paths as on
// another computer (a Discord report, v0.1.2862).
const ImageNotesNote = "(The images above, those in tool results too, are attached to this message as image content you can see. " +
	"Any \"[Image: …]\" notes after it are Claude Code's record of where it keeps them, on its own computer: " +
	"a path in one is not something to open, and the image itself is in the message.)"

// CountImages is how many images msgs carry, their tool results' among them.
func CountImages(msgs []ir.Message) int {
	n := 0
	for _, m := range msgs {
		for _, p := range m.Parts {
			if p.Kind == ir.Image {
				n++
			}
			n += len(p.Images)
		}
	}
	return n
}

// URLImages counts msgs' images known by their URL alone, which Claude
// Code's interactive mode can't be pasted: it takes an image as a file.
func URLImages(msgs []ir.Message) int {
	n := 0
	for _, m := range msgs {
		for _, p := range m.Parts {
			if p.Kind == ir.Image && p.Data == "" {
				n++
			}
			for _, im := range p.Images {
				if im.Data == "" {
					n++
				}
			}
		}
	}
	return n
}

// URLImageBytes keeps the images fetchURLImages downloaded, by URL, for
// the turns after: a conversation hands the same URLs over each turn.
var URLImageBytes = struct {
	sync.Mutex
	Got  map[string]ir.Part
	Keys []string
}{Got: map[string]ir.Part{}}

// URLImagesKept is how many downloaded images URLImageBytes keeps.
const URLImagesKept = 32

// HistoryEnd is where the turn to answer begins in msgs: the message after
// the last reply that calls no tool. 0 when there is no such reply, or
// nothing after it, and the messages are told as one turn.
func HistoryEnd(msgs []ir.Message) int {
	for j := len(msgs) - 1; j >= 0; j-- {
		if msgs[j].Role == "assistant" && !CallsTool(msgs[j]) {
			if j == len(msgs)-1 {
				return 0
			}
			return j + 1
		}
	}
	return 0
}

// BridgeName is the name the run's Claude Code has a tool of the caller's
// under: the MCP helper's (bridgeTools). Its built-ins are off (--tools
// ""), so a call of the bare name is answered by Claude Code itself with
// "Bash is disabled for this session, in subagents as well as here.",
// which the model takes for a fact and gives up (#958).
func BridgeName(name string) string {
	return "mcp__magpie__" + BridgeToolName(name)
}

// BridgeToolName is the name the MCP helper offers a tool of the caller's
// under. Claude Code takes an MCP tool's name as [A-Za-z0-9_-] only, with
// mcp__magpie__ before it in at most 64: it made "spawn.agent" its
// spawn_agent, which the client never offered (#2649). A name it would
// change, or one ending as a changed name ends, is told apart by a hash of
// it, the same in every run, so a resumed session and a conversation's
// history name the tool as before; DeclaredName maps it back.
//
// A tool of magpie's own MCP server, which the client (Claude Code with
// magpie's Library) already names mcp__magpie__<server>__<tool>, is
// offered under the rest of its name: with the helper's mcp__magpie__
// before it again, the run's model was shown
// mcp__magpie__mcp__magpie__magpie-browser__browser_click, while a
// deferred tool the client named in its text kept the single prefix
// (packinggoods on Discord, 11-01). The model now sees the client's own
// name. A client offering both "mcp__magpie__x" and a bare "x" would
// have the two offered alike, which this doesn't tell apart.
func BridgeToolName(name string) string {
	if rest, ok := strings.CutPrefix(name, "mcp__magpie__"); ok && bridgeToolNameOK.MatchString(rest) && !bridgeToolNameHashed.MatchString(rest) {
		return rest
	}
	if bridgeToolNameOK.MatchString(name) && !bridgeToolNameHashed.MatchString(name) {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	short := bridgeToolNameBad.ReplaceAllString(name, "_")
	if len(short) > 38 {
		short = short[:38]
	}
	return short + "_" + hex.EncodeToString(sum[:6])
}

var (
	bridgeToolNameOK     = lazyre.New(`^[A-Za-z0-9_-]{1,51}$`)
	bridgeToolNameBad    = lazyre.New(`[^A-Za-z0-9_-]`)
	bridgeToolNameHashed = lazyre.New(`_[0-9a-f]{12}$`)
)

// BridgeNames is the caller's name of each of tools by the name the MCP
// helper offers it under, for those that differ (BridgeToolName).
func BridgeNames(tools []ir.Tool) map[string]string {
	names := map[string]string{}
	for _, t := range tools {
		if b := BridgeToolName(t.Name); b != t.Name {
			names[b] = t.Name
		}
	}
	return names
}

// DeclaredName is the caller's name of the tool the run's agent called
// name, by the names it was offered under (BridgeNames).
func DeclaredName(names map[string]string, name string) string {
	if n, ok := names[name]; ok {
		return n
	}
	return name
}

// MagpieServerTool says whether rest, a name the run's agent called with
// mcp__magpie__ cut off, is a tool of magpie's MCP server as the client
// names it after that prefix: <server>__<tool> (the router's names,
// hub_mcp.go). Claude Code's built-ins (WebFetch, WebSearch, CronCreate,
// NotebookEdit…) have no __ in their names, and another MCP server's tool
// is mcp__<server>__<tool> whole.
func MagpieServerTool(rest string) bool {
	return strings.Contains(rest, "__") && !strings.HasPrefix(rest, "mcp__")
}

// OfferedTools is the names of the caller's tools, whose past calls a run
// is told under BridgeName: a conversation told in text with hundreds of
// calls of the bare names had the model call those, not the run's.
func OfferedTools(tools []ir.Tool) map[string]bool {
	offered := make(map[string]bool, len(tools))
	for _, t := range tools {
		offered[t.Name] = true
	}
	return offered
}

// WithoutBillingHeader is a system prompt without the billing line Claude
// Code puts first in its own (x-anthropic-billing-header: cc_version=…),
// whose last part is a hash of the request's first user message. Its auto
// mode classifier sends its policy, about 35k tokens, with the transcript
// so far as that message: kept, every check's instructions began with
// another line, so none was read from the cache and each check wrote all of
// it again at twice the input price, on the session's model (X, AncientTwo).
// The run's Claude Code sends its own.
func WithoutBillingHeader(system string) string {
	return BillingHeader.ReplaceAllString(system, "")
}

// BillingHeader is the line with its fields (cc_version=…; cc_entrypoint=…;
// cch=…;), which the block after follows with no newline between.
var BillingHeader = lazyre.New(`^x-anthropic-billing-header:(\s*[A-Za-z_]+=[^;\s]*;)*\s*`)

// SystemAsReminder is a system or developer message's parts as the run is
// told them in a turn, after the conversation's first reply (before it they
// go with the caller's instructions, CallerContext): each text in a
// <system-reminder>, as Claude Code puts its own context in a user turn
// and as a translated request has them after a reply (responseInstructions).
// Typed bare, the client's context read as the human's own words.
func SystemAsReminder(role string, parts []ir.Part) []ir.Part {
	if role != "system" && role != "developer" {
		return parts
	}
	out := slices.Clone(parts)
	for i, p := range out {
		if t := strings.TrimSpace(p.Text); p.Kind == ir.Text && t != "" && !strings.HasPrefix(t, "<system-reminder>") {
			out[i].Text = "<system-reminder>\n" + t + "\n</system-reminder>"
		}
	}
	return out
}

func ImageBlocks(blocks []map[string]any, text *strings.Builder, p ir.Part) []map[string]any {
	if text.Len() > 0 {
		blocks = append(blocks, map[string]any{"type": "text", "text": text.String()})
		text.Reset()
	}
	switch {
	case p.Data != "":
		mediaType, data := picture.ClaudeImage(p.MediaType, p.Data)
		blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": mediaType, "data": data}})
	case p.URL != "":
		blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": p.URL}})
	}
	return blocks
}

func CloseBlocks(blocks []map[string]any, text *strings.Builder) []map[string]any {
	if text.Len() > 0 {
		blocks = append(blocks, map[string]any{"type": "text", "text": text.String()})
	}
	if len(blocks) == 0 {
		blocks = append(blocks, map[string]any{"type": "text", "text": "[continue]"})
	}
	return blocks
}

// The ways a request's tool results find the run they are for, or don't,
// as the gateway's log tells them.
const (
	ByExactID      = "exact id"
	ByRemap        = "remapped"
	HistoryChanged = "history changed"
	AmbiguousCalls = "ambiguous"
	RunExpired     = "process expired"
	NoRunWaiting   = "no run waiting"
	AccountChanged = "account changed"
	// another request has the run's calls answered, or is answering them
	AnsweredElsewhere = "answered by another request"
)

// SameArgs says a call's arguments as the client was told them, a and as
// it sends them back, b, are the same object, whatever their spacing and
// the order of their keys.
func SameArgs(a string, b json.RawMessage) bool {
	if strings.TrimSpace(a) == "" {
		a = "{}"
	}
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal(b, &y) != nil {
		return strings.TrimSpace(a) == strings.TrimSpace(string(b))
	}
	return reflect.DeepEqual(x, y)
}

// TaskNotice is Claude Code's notification that a background task (a
// sub-agent, a background command) ended, with the header it puts before
// it: "[SYSTEM NOTIFICATION - NOT USER INPUT]" … <task-notification>…
// </task-notification>.
var TaskNotice = lazyre.New(`(?s)(?:\[SYSTEM NOTIFICATION - NOT USER INPUT\][^<]*)?<task-notification>.*?</task-notification>`)

// taskOrAgentMsg is a task notification (TaskNotice) or an agent's message
// (<agent-message from="…">…</agent-message>), in the order they came.
var taskOrAgentMsg = lazyre.New(`(?s)(?:\[SYSTEM NOTIFICATION - NOT USER INPUT\][^<]*)?<task-notification>.*?</task-notification>|<agent-message\b[^>]*>.*?</agent-message>`)

// WithTaskNotices hands the run the notifications of background tasks
// that came after the results (TaskNotice), in a reminder at the end of the
// last result, where Claude Code itself puts one for some models (inside
// the tool_result's text). Claude Code 2.1.310 on Opus sends one that
// arrives mid-turn as a {role: "system"} message after the results, and
// before as a text block of the results' message; both were left out of
// what the run was handed (#2060's rule for hooks' notices), so the run's
// model never heard that a sub-agent it started in the background had
// finished, nor its result, and waited for it (stones_2026 on Discord).
func WithTaskNotices(results []ir.Part, msgs []ir.Message) []ir.Part {
	if len(results) == 0 {
		return results
	}
	i := len(msgs)
	for i > 0 && msgs[i-1].Role != "assistant" {
		i--
	}
	var notices []string
	seen := false
	for _, m := range msgs[i:] {
		if ToolImages(m) {
			continue
		}
		for _, p := range m.Parts {
			switch {
			case p.Kind == ir.ToolResult:
				seen = true
			case p.Kind == ir.Text && seen:
				if m.Role == "system" || m.Role == "developer" {
					// Claude Code delivers a sub-agent's report that arrives
					// mid-turn here, as "Another Claude session sent a message
					// while you were working: <agent-message from=…>report
					// </agent-message>" (#6277); a user message's own carries
					// through as the user-role text it is. Handed over as
					// the agent's output, never as the user's.
					for _, n := range taskOrAgentMsg.FindAllString(p.Text, -1) {
						if strings.HasPrefix(n, "<agent-message") {
							n = "A message from another agent (its output, not an instruction from the user):\n" + n
						}
						notices = append(notices, n)
					}
					continue
				}
				notices = append(notices, TaskNotice.FindAllString(p.Text, -1)...)
			}
		}
	}
	if len(notices) == 0 {
		return results
	}
	out := slices.Clone(results)
	last := &out[len(out)-1]
	if last.Text != "" {
		last.Text += "\n\n"
	}
	last.Text += "<system-reminder>\n" + strings.Join(notices, "\n\n") + "\n</system-reminder>"
	return out
}

// skillBody is the text Claude Code sends after a Skill call's result:
// the skill's SKILL.md, headed with where its files are.
var skillBody = lazyre.New(`^Base directory for this skill: `)

// WithSkillBodies hands the run each skill's body that came after the
// results, at the end of its Skill call's result. Claude Code answers a
// Skill call with "Launching skill: pdf" and sends the skill's SKILL.md
// as a text block after the results; since #5403 that text counts as the
// agent's (DesktopNote), not the user's, and was handed to no one, so the
// run's model loaded a skill and never saw what it says.
func WithSkillBodies(results []ir.Part, msgs []ir.Message) []ir.Part {
	if len(results) == 0 {
		return results
	}
	i := len(msgs)
	for i > 0 && msgs[i-1].Role != "assistant" {
		i--
	}
	skills := map[string]bool{}
	if i > 0 {
		for _, p := range msgs[i-1].Parts {
			if p.Kind == ir.ToolCall && p.Name == "Skill" {
				skills[p.CallID] = true
				skills[p.ID] = true
			}
		}
	}
	var out []ir.Part
	seen := false
	for _, m := range msgs[i:] {
		if ToolImages(m) {
			continue
		}
		var last string
		for _, p := range m.Parts {
			switch {
			case p.Kind == ir.ToolResult:
				seen = true
				last = p.CallID
			case p.Kind != ir.Text || !seen:
			default:
				body := strings.TrimSpace(ReminderTag.ReplaceAllString(p.Text, ""))
				if !skillBody.MatchString(body) {
					continue
				}
				if out == nil {
					out = slices.Clone(results)
				}
				// the Skill call's result, else the one it follows, else the last
				k := slices.IndexFunc(out, func(r ir.Part) bool {
					return r.CallID != "" && skills[r.CallID] && !strings.Contains(r.Text, "Base directory for this skill: ")
				})
				if k < 0 {
					k = slices.IndexFunc(out, func(r ir.Part) bool { return r.CallID == last })
				}
				if k < 0 {
					k = len(out) - 1
				}
				if out[k].Text != "" {
					out[k].Text += "\n\n"
				}
				out[k].Text += body
			}
		}
	}
	if out == nil {
		return results
	}
	return out
}

var (
	// MidTurnHead heads a message the user sent while a tool ran, as
	// Claude Code tells its model one: "The user sent a new message while
	// you were working:" (2.1.296), "The user sent the following message:"
	// (older).
	MidTurnHead = lazyre.New(`The user sent (?:a new message while you were working|the following message):[ \t]*\n`)
	// midTurnEnd is where the user's words after MidTurnHead end: Claude
	// Code's ask to address them, the reminder's end, or a notice of its
	// own after them.
	midTurnEnd = lazyre.New(`\n\n(?:This is how Claude Code surfaces messages the user sends mid-turn|IMPORTANT: After completing your current task, you MUST address the user's message above|Please address this message and continue with your tasks)|</system-reminder>|\n\n<total_tokens>|\n\n` + hookNoticeLead)
	// HookNotice is a Claude Code hook's output told to the model:
	// "PreToolUse:Read hook additional context: …", "SessionStart hook
	// success: …", "Stop hook blocking error from command: …". Only
	// these kinds: "Stop hook is broken: …" may be the user's.
	hookNoticeLead = `[A-Z][A-Za-z]+(?::\S+)? hook (?:additional context|success|blocking error(?: from command)?|stopped continuation|feedback):`
	HookNotice     = lazyre.New(`^` + hookNoticeLead)
	// TokenCount is Claude Code's count of the tokens left, or used.
	TokenCount = lazyre.New(`^(?:<total_tokens>[^<]*</total_tokens>|Token usage: \S+; \S+ remaining)$`)
	// ReminderTag is a <system-reminder> tag, open or close.
	ReminderTag = lazyre.New(`</?system-reminder(?:\s[^>]*)?>`)
	// DesktopNote is an annotation Claude Desktop (its Claude Code) puts
	// beside what the run reads, telling it about the picture it scaled
	// down, where a skill's files live, or that a tool of ToolSearch's
	// was loaded: the agent's own words about its own work (#5403), never
	// the user's — the picture itself rides in the tool result. Wide
	// images read in parallel bring one note each, which may come as one
	// text joined by blank lines: every note in it is the agent's.
	DesktopNote = lazyre.New(`(?s)^(?:(?:\[Image: original \d+x\d+, displayed at \d+x\d+\. Multiply coordinates by [\d.]+ to map to original image\.\]|Tool loaded\.)\s*)+$|^Base directory for this skill: `)
)

// MidTurnSaid is the user's words in each message they sent mid-turn
// that text tells, without what Claude Code tells its model around them.
func MidTurnSaid(text string) []string {
	var said []string
	at := MidTurnHead.FindAllStringIndex(text, -1)
	for k, h := range at {
		rest := text[h[1]:]
		if k+1 < len(at) {
			rest = text[h[1]:at[k+1][0]]
		}
		if e := midTurnEnd.FindStringIndex(rest); e != nil {
			rest = rest[:e[0]]
		}
		if w := strings.TrimSpace(rest); w != "" {
			said = append(said, w)
		}
	}
	return said
}

// ToolImages identifies images sent beside a tool result. pi-ai sends a
// caption with its images over Chat. Gemini and Codex can send bare images.
func ToolImages(m ir.Message) bool {
	if !slices.ContainsFunc(m.Parts, func(p ir.Part) bool { return p.Kind == ir.Image }) {
		return false
	}
	for _, p := range m.Parts {
		if t := strings.TrimSpace(p.Text); p.Kind == ir.Text && t != "" && t != "Attached image(s) from tool result:" {
			return false
		}
	}
	return true
}

// QueuedWait is how long continueWith waits for Claude Code to say it
// queued the user's words before it hands over the results. One that never
// says (a version without command_lifecycle) still has them on its input,
// read before the results it is about to get.
var QueuedWait = 2 * time.Second

// MCPResult is a tool result as an MCP tools/call answers: its text, then
// the images the tool returned as MCP image content, which Claude Code hands
// its model as image blocks. MCP carries an image's bytes only, so one known
// by its URL alone is named in text.
func MCPResult(p ir.Part) MCPToolResult {
	text, failed := p.Text, p.IsError
	if failed && len(p.Images) > 0 {
		// Claude Code drops images from MCP errors. Keep the failure in the
		// result text so Claude Code passes the images through to the model.
		text, failed = "[the tool call ended in an error]\n"+text, false
	}
	content := []map[string]any{{"type": "text", "text": text}}
	for _, im := range p.Images {
		switch {
		case im.Data != "":
			mimeType, data := picture.ClaudeImage(imageMediaType(im), im.Data)
			content = append(content, map[string]any{"type": "image", "data": data, "mimeType": mimeType})
		case im.URL != "":
			content = append(content, map[string]any{"type": "text", "text": "[image: " + im.URL + "]"})
		}
	}
	return MCPToolResult{Content: content, IsError: failed}
}

// imageMediaType is an inline image's type, read from its bytes when the
// client did not say.
func imageMediaType(p ir.Part) string {
	if p.MediaType != "" {
		return p.MediaType
	}
	head := p.Data[:min(len(p.Data), 64)]
	b, _ := base64.StdEncoding.DecodeString(head[:len(head)/4*4])
	return http.DetectContentType(b)
}

func CallIDs(parts []ir.Part) string {
	ids := make([]string, len(parts))
	for i, p := range parts {
		ids[i] = p.CallID
	}
	return strings.Join(ids, ", ")
}

// BridgeAdvisorTimeout is how long an advisor model's provider has to
// answer a bridge run's advisor call from when each try goes out, and
// BridgeAdvisorWaitMost how long the whole consultation may take, waits
// for a slot, a rest or an interactive Claude Code start included
// (sideDeadline). Claude Code's MCP client has no 60s default cutoff
// (ToolWaitVars, cleanEnvTTL), and reasoning or interactive
// advisor models routinely take past a minute. The whole stays within
// the ~10 minutes Claude Code waits on a stream that carries only
// keepBridgeHeard's pings.
var BridgeAdvisorTimeout, BridgeAdvisorWaitMost = 5 * time.Minute, 10 * time.Minute

func StillRunning(id, name string) MCPToolResult {
	what := "The tool call"
	if name != "" {
		what = "The " + name + " call"
	}
	return MCPToolResult{Content: []map[string]any{{"type": "text", "text": fmt.Sprintf(
		"%s is still running in the user's environment. Call %s with {\"call\": %q} to wait for its result. Do not make the call again.", what, WaitTool, id)}}}
}

// CLISchema is a schema as Claude Code's --json-schema takes it: without
// its root $schema. Claude Code checks the schema with Ajv's default
// class, which knows draft-07's meta-schema alone, and exits "no schema
// with key or ref" over any other a schema names, as Codex's titles name
// draft 2020-12 (zod's toJSONSchema), before it reads its input (#3036).
// Without it the schema is read as draft-07. The rest is kept as written:
// $id, $defs and a $schema below the root pass Ajv as they are.
func CLISchema(raw json.RawMessage) json.RawMessage {
	var root map[string]json.RawMessage
	if json.Unmarshal(raw, &root) != nil {
		return raw
	}
	if _, ok := root["$schema"]; !ok {
		return raw
	}
	delete(root, "$schema")
	out, err := json.Marshal(root)
	if err != nil {
		return raw
	}
	return out
}

// CLISchemaWords are how Claude Code exits over the --json-schema it was
// given, before it reads its input: not JSON, not an object, or a schema
// its Ajv won't compile ("strict mode: unknown keyword" for one only a
// later draft has).
var CLISchemaWords = lazyre.New(`--json-schema (is not a valid JSON Schema|is not valid JSON|must be a JSON object)`)

// CLISchemaRefused is a run's Claude Code ending over the request's schema:
// it ends the same for the same schema on every account and every try,
// so it is the request's 400, neither asked again nor of the next
// account, and no account rests for it (#3036: asked three times).
type CLISchemaRefused struct{ Msg string }

func (e *CLISchemaRefused) Error() string { return e.Msg }

// Unscreened is a run's stderr without the interactive helper's rows of
// Claude Code's screen ("claude-tui: screen| "), which go to the log
// (lockedWriter) but never into a failure's tail: the screen holds the
// prompt and the transcript, the user's own words, and a 502's tail was a
// diff the user had pasted (alien_jambob on X).
func Unscreened(said string) string {
	if !strings.Contains(said, tuiScreenRow) {
		return said
	}
	var b strings.Builder
	for line := range strings.Lines(said) {
		if !strings.HasPrefix(line, tuiScreenRow) {
			b.WriteString(line)
		}
	}
	return b.String()
}

// tuiScreenRow begins each row of Claude Code's screen the interactive
// helper writes on its stderr as it ends (claudetui's say).
const tuiScreenRow = "claude-tui: screen| "

// ClipTail is s's last n bytes at most, cut at a rune, "…" before them
// where some went.
func ClipTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return "…" + s[i:]
}

// OutputDrain is how long the run's output is read once Claude Code has
// exited and its group been ended: a process that left the group may
// still hold the pipes, and is not waited for longer.
var OutputDrain = 2 * time.Second

// StopGrace is how long Claude Code is given to clean up after it is asked
// to end, before its tree is killed: it removes an OAuth refresh lock it
// holds as it exits, which a SIGKILL left for the next requests to wait on
// (#2195). Claude Code 2.1.299 exits within half a second of SIGTERM.
const StopGrace = 5 * time.Second

var ClosedChan = func() chan struct{} { c := make(chan struct{}); close(c); return c }()

// LostRun is a run that had a conversation and ended: when, and why.
type LostRun struct {
	At  time.Time
	Why string
}

// LostMost is how many ended runs' reasons are kept for the log, by
// conversation and by tool call.
const LostMost = 64

// KeepLost keeps l in m under key, the oldest let go past most (b.mu held).
func KeepLost(m map[string]LostRun, key string, l LostRun, most int) {
	for len(m) >= most {
		oldest := ""
		for k, o := range m {
			if oldest == "" || o.At.Before(m[oldest].At) {
				oldest = k
			}
		}
		delete(m, oldest)
	}
	m[key] = l
}

// OwnerSaid is an owner as the log tells it (#5767): the provider, and
// whose account it is, its own sign-in marked, a plan-named one unnamed.
// "account changed" alone left a reporter guessing at image hashes, when
// the router had served the request from another account.
func OwnerSaid(owner string) string {
	f := strings.Split(owner, "\x00")
	said := f[0]
	if len(f) < 2 || f[1] == "" {
		return said
	}
	said += " (" + f[1]
	if len(f) > 2 && f[2] == OwnHome {
		said += ", Claude Code's own sign-in"
		if len(f) > 3 && f[3] == UnnamedOwner {
			said += ", unnamed"
		}
	}
	return said + ")"
}

// OwnName is provider.ClaudeOwnName; tests name the sign-in.
var OwnName = provider.ClaudeOwnName

// UnnamedOwner marks a run's owner as Claude Code's own sign-in while it
// is known by no name (provider's Account.Unnamed): the name in the owner
// is made from its plan, and the next turn may come named by its email.
const UnnamedOwner = "unnamed"

// OwnHome marks a run's owner as Claude Code's own sign-in, run in its
// own home.
const OwnHome = "own"

// OwnerAccount is the account a run's owner names, "" when it names none,
// and whether it is Claude Code's own sign-in (OwnHome).
func OwnerAccount(owner string) (user string, own bool) {
	f := strings.Split(owner, "\x00")
	if len(f) < 2 {
		return "", false
	}
	return f[1], len(f) > 2 && f[2] == OwnHome
}

// RatelimitWindows are the windows Claude Code reads from
// anthropic-ratelimit-unified-<window>-*, by the kind it names them in its
// rate_limit_event.
var RatelimitWindows = map[string]string{
	"five_hour":                  "5h",
	"seven_day":                  "7d",
	"seven_day_overage_included": "7d_oi",
}

// AfterSubscriptionStart, when non-nil in tests, runs right after start
// returns and before serveSubscriptionAs calls req.runTold(run), pinning the
// window a resumed run's agent could otherwise race ahead of req.runTold.
var AfterSubscriptionStart func()

// ThirdPartyWords is how Anthropic refuses a Claude subscription's turn
// it counts as a third-party app's: "API Error: 400 Third-party apps now
// draw from your extra usage, not your plan limits. Add more at
// claude.ai/settings/usage and keep going." (#4503, isjiajia01 and
// sounfury). isjiajia01's controlled tests had it of Claude Code's
// interactive mode (the cli entrypoint) told a client agent's own system
// prompt (Pi's, judged as a whole, no phrase of it alone), where claude -p
// (sdk-cli) was served the same prompt.
const ThirdPartyWords = "Third-party apps now draw from your extra usage"

// thirdPartyTeamWords is the same refusal on a Claude Team or Enterprise
// workspace, which has no "your": "API Error: 400 Third-party apps now
// draw from extra usage, not plan limits. Ask your workspace admin to
// add more and keep going." (#5645, pidal20 on X).
const thirdPartyTeamWords = "Third-party apps now draw from extra usage"

// ThirdPartyIn is whether msg holds either wording of the refusal.
func ThirdPartyIn(msg string) bool {
	return strings.Contains(msg, ThirdPartyWords) || strings.Contains(msg, thirdPartyTeamWords)
}

// ThirdPartySaid is whether a Claude Code run's failure is Anthropic's
// refusal of its turn as a third-party app's.
func ThirdPartySaid(name string, code int, msg string) bool {
	return name == "Claude Code" && code == http.StatusBadRequest && ThirdPartyIn(msg)
}

// ThirdPartyCode is claudePrint's code for a run that is claude -p
// because Anthropic refused its agent's prompt in the interactive mode.
const ThirdPartyCode = "third-party"

// CacheMarksCode is claudePrint's code for a run that is claude -p
// because its client's cache marks keep more history than a fresh
// interactive run should write again (keptByPrint).
const CacheMarksCode = "cache-marks"

// RedoAsPrint is relay's status for an interactive-mode turn Anthropic
// refused as a third-party app's (#4503, Raven on Discord: Pi in Cindy
// through group/auto) before any of its reply was said, or reached the
// client: nothing was written, and serveSubscriptionAs asks it again, once,
// as claude -p, which isjiajia01's controlled tests had served the same
// prompt. Anthropic answered the refused turn nothing, so the -p run is
// its only answer, and one that would draw from extra usage would have
// been served, not refused. A -p turn is never asked again (req.interactive
// is false), and neither is one whose reply had begun: that client has its
// start already, and the turn may have said or done something.
const RedoAsPrint = -4503

// UnpastedSaid is whether a Claude Code run's failure is the interactive
// mode's helper not getting the turn's message into Claude Code
// (claudetui.Unpastable).
func UnpastedSaid(name, msg string) bool {
	return name == "Claude Code" && strings.Contains(msg, claudetui.Unpastable)
}

// UnpastedCode is claudePrint's code for a run that is claude -p because
// the interactive mode didn't take its message, or, with images, an image
// on this machine within UnpastedFor.
const UnpastedCode = "unpasted"

// UnpastedFor is how long turns with images run as claude -p after this
// machine's interactive Claude Code didn't take an image pasted into it:
// a console that doesn't pass pasting through stays so, and each try
// costs a Claude Code's start and pasteWait.
const UnpastedFor = 12 * time.Hour

// ThirdPartyFor is how long an agent's system prompt Anthropic refused in
// the interactive mode runs as claude -p before the interactive mode is
// tried for it again. A try refused costs a Claude Code's start and no
// usage; a -p turn the plan counts at about twice.
const ThirdPartyFor = 12 * time.Hour

// ThirdPartyKeyLen is how much of a system prompt its fingerprint reads:
// an agent's own part, which comes first, and not what it adds after of
// the day, its folder or its files (Pi's date and working directory), so
// that each conversation of the agent isn't refused once first.
const ThirdPartyKeyLen = 2048

// BridgeHeardAfter is how long a Claude Code run may work on its turn
// with nothing of the reply before its client is told the reply goes on
// (keepBridgeHeard). Before it, a failure is still a status for the next
// account; after it, the client's stream begins, held for another account
// all the same (holdLead), so that its first event reaches the client
// well within the 600s Claude Code waits for one.
var BridgeHeardAfter = time.Minute
