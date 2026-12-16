package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/bridge/claudetui"
	"github.com/yetone/magpie/internal/platform/proc"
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
