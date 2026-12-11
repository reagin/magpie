package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/bridge/claudetui"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/privacy/redact"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/claude"
	"golang.org/x/text/unicode/norm"
)

// Proxy is the proxy a Claude Code run on an account's behalf goes
// through: the one ctx names (the account's own, or its subscription's),
// else the subscription's.
func Proxy(ctx context.Context) string {
	if c := netproxy.Choice(ctx); c != "" {
		return c
	}
	return provider.ProxyOf("claude")
}

// ResultLines reads the helper's stream-json for its first result, and
// calls done once it has it.
type ResultLines struct {
	buf  []byte
	Res  *claudeRun
	Done func()
	// sid is the session the helper said it runs (its init's session_id)
	Sid string
}

func (w *ResultLines) Write(p []byte) (int, error) {
	if w.Res != nil {
		return len(p), nil
	}
	w.buf = append(w.buf, p...)
	for w.Res == nil {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		var r claudeRun
		if json.Unmarshal(w.buf[:i], &r) == nil {
			if r.SessionID != "" {
				w.Sid = r.SessionID
			}
			if r.Type == "result" {
				w.Res = &r
				w.Done()
			}
		}
		w.buf = w.buf[i+1:]
	}
	return len(p), nil
}

// ExtraUsage is what the gateway adds under -p /usage's text from
// the usage_report Claude Code's verbose json carries (Claude Code's own
// read of Anthropic's usage endpoint, so magpie asks Anthropic nothing):
//
//   - the month's extra usage (usage credits), which the text has no
//     figure for (provider.ClaudeExtraLine);
//   - the server's usage rows (limits[]), as /usage's own lines, when the
//     text drew none: the text draws the session and week from the
//     endpoint's five_hour and seven_day, and an account whose meters come
//     only as rows (a Claude Enterprise seat, @andy_chen1997 on X) read as
//     "temporarily unavailable" while the report held its 5 hours;
//   - provider.ClaudeNoLimitsLine when the server reported no meters at
//     all (limits: [], Claude Code's "the server reported no meters"): a
//     plan without 5-hour or weekly limits, never a passing failure. A
//     null limits or rate_limits says nothing: a server that predates the
//     rows, or a fetch that failed.
func ExtraUsage(out []byte, text string) string {
	var all []struct {
		Report *struct {
			Limits *struct {
				// as written: a row of another shape costs its rows,
				// never the extra usage beside them
				Rows  json.RawMessage `json:"limits"`
				Extra *struct {
					On       bool     `json:"is_enabled"`
					Limit    *float64 `json:"monthly_limit"`
					Used     *float64 `json:"used_credits"`
					Currency string   `json:"currency"`
				} `json:"extra_usage"`
			} `json:"rate_limits"`
		} `json:"usage_report"`
	}
	if json.Unmarshal(out, &all) != nil {
		return ""
	}
	for _, m := range all {
		if m.Report == nil || m.Report.Limits == nil {
			continue
		}
		var add strings.Builder
		var rows []claudeLimitRow
		if json.Unmarshal(m.Report.Limits.Rows, &rows) == nil && rows != nil && !claudeTextHasWindow(text) {
			for _, row := range rows {
				if line := row.line(); line != "" {
					add.WriteString("\n" + line)
				}
			}
			if len(rows) == 0 {
				add.WriteString("\n" + claude.ClaudeNoLimitsLine)
			}
		}
		if x := m.Report.Limits.Extra; x != nil && x.On && x.Limit != nil && *x.Limit > 0 {
			used := 0.0
			if x.Used != nil {
				used = *x.Used
			}
			add.WriteString("\n" + claude.ClaudeExtraLine(used, *x.Limit, x.Currency))
		}
		return add.String()
	}
	return ""
}

// claudeLimitRow is one of the usage endpoint's limits[] rows as Claude
// Code's usage_report carries them (2.1.328's schema): kind is the
// server's meter ("session", "weekly_all", "weekly_scoped"), percent is
// 0-100 and resets_at ISO 8601.
type claudeLimitRow struct {
	Kind     string   `json:"kind"`
	Percent  *float64 `json:"percent"`
	ResetsAt *string  `json:"resets_at"`
	Scope    *struct {
		Model *struct {
			Name string `json:"display_name"`
		} `json:"model"`
	} `json:"scope"`
}

// line is the row as /usage's text would say it, "" for a row it draws
// none for: a meter of no known kind, one with no reading, or one scoped
// to a surface rather than a model (Claude Code's text leaves those out
// too).
func (r claudeLimitRow) line() string {
	if r.Percent == nil {
		return ""
	}
	var head string
	switch r.Kind {
	case "session":
		head = "Current session"
	case "weekly_all":
		head = "Current week (all models)"
	case "weekly_scoped":
		if r.Scope == nil || r.Scope.Model == nil || strings.TrimSpace(r.Scope.Model.Name) == "" || strings.ContainsAny(r.Scope.Model.Name, "()") {
			return ""
		}
		head = "Current week (" + strings.TrimSpace(r.Scope.Model.Name) + ")"
	default:
		return ""
	}
	line := head + ": " + strconv.FormatFloat(*r.Percent, 'f', -1, 64) + "% used"
	if r.ResetsAt != nil && *r.ResetsAt != "" {
		line += " · resets " + *r.ResetsAt
	}
	return line
}

// claudeTextHasWindow says /usage's text drew a window of its own.
func claudeTextHasWindow(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if l := strings.TrimSpace(line); strings.HasPrefix(l, "Current session:") || strings.HasPrefix(l, "Current week") {
			return true
		}
	}
	return false
}

// UsageEnv is the environment a /usage read runs Claude Code in:
// CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC makes /usage skip its request
// and show only a reading another run left in the last hour, so it stays
// only when the user set it.
func UsageEnv() []string {
	env := CleanClaudeEnv(os.Environ())
	if os.Getenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC") == "" {
		env = slices.DeleteFunc(env, func(e string) bool {
			return strings.HasPrefix(e, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=")
		})
	}
	return append(env, "DISABLE_TELEMETRY=1", "DISABLE_ERROR_REPORTING=1", "DISABLE_AUTOUPDATER=1")
}

// OneOffDir is the folder a one-off interactive run (a test, a warm-up)
// works in: magpie's own, the one the bridge's runs work in
// (WorkDir). Claude Code asks whether to trust a folder once for
// each of its state files, and keeps the answer there: a folder of each
// run's own was asked again every time, and left one more trusted
// project in the state file each time (#4830, mydosu: 67 of them). done
// removes a folder of the run's own, made only when magpie's can't be
// used.
func OneOffDir() (dir string, done func(), err error) {
	if dir, err := WorkDir(); err == nil {
		return dir, func() {}, nil
	}
	tmp, err := os.MkdirTemp("", "magpie-claude-")
	if err != nil {
		return "", nil, err
	}
	return tmp, func() { _ = os.RemoveAll(tmp) }, nil
}

// TrustWork records, in a saved account's config directory (configDir,
// "" for the account Claude Code is signed in to, whose ~/.claude.json
// magpie never writes), that Claude Code may work in magpie's own folder
// work, before a run there: asked whether to trust it, a run of that
// account waited out its caller's time on the question (#4830, mydosu).
// A folder of the run's own (OneOffDir's fallback) is not recorded, so
// entries don't pile up.
func TrustWork(binary CLI, configDir, work string) {
	if configDir == "" {
		return
	}
	if filepath.Clean(work) != filepath.Join(os.TempDir(), WorkName()) {
		return
	}
	if err := provider.ClaudeTrustFolder(configDir, TrustKeys(binary, work)...); err != nil {
		log.Printf("claude: magpie's work folder not recorded as trusted for %s: %v", configDir, err)
	}
}

// TrustCaller records, in a saved account's config directory (configDir,
// "" for the account Claude Code is signed in to, whose ~/.claude.json
// magpie never writes), that Claude Code may work in the caller's folder
// work, before a run there. The shim answers the trust question yes in a
// saved account all the same (claudetui.TrustEnv), and Claude Code then
// records just this, so the entry is the one the answer leaves: recorded
// first, the run isn't asked at all. @ahz2ygnhjmIJ0E0 (X, Claude Code
// 2.1.329) had folders their own ~/.claude.json trusts, while the saved
// accounts' files had them only here and there; each run of an account
// that didn't was asked, and a question the shim didn't read (2.1.329's
// "Quick safety check") waited out 45s on every account in turn.
func TrustCaller(binary CLI, configDir, work string) {
	if configDir == "" || work == "" {
		return
	}
	if err := provider.ClaudeTrustFolder(configDir, TrustKeys(binary, work)...); err != nil {
		log.Printf("claude: the caller's folder not recorded as trusted for %s: %v", configDir, err)
	}
}

// TrustGOOS is the system TrustKeys keys for; a var for tests.
var TrustGOOS = runtime.GOOS

// TrustKeys are the projects keys Claude Code looks a trusted folder
// up by when it runs in work (2.1.316, its trust check): the folder's path
// in NFC, on Windows with forward slashes ("C:/Users/<me>/AppData/Local/
// Temp/magpie-claude-work"), and the path its links lead to, which is the
// one a Mac's getcwd says (/private/var/… for /var/…). One in WSL runs in
// the distro's mount of it.
func TrustKeys(binary CLI, work string) []string {
	if binary.Wsl != nil {
		return []string{binary.File(work)}
	}
	var keys []string
	for _, w := range []string{work, EvalSymlinks(work)} {
		if k := TrustKey(w); !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	return keys
}

// TrustKey is the projects key Claude Code (2.1.316) gives folder
// dir: its path in NFC, on Windows with forward slashes.
func TrustKey(dir string) string {
	k := norm.NFC.String(filepath.Clean(dir))
	if TrustGOOS == "windows" {
		k = strings.ReplaceAll(k, `\`, "/")
	}
	return k
}

// DropOneOff removes the session a one-off interactive run left in
// magpie's folder, by its id (sid, "" when it told none): a test's "hi"
// keeps its transcript there. A folder of the run's own goes whole.
func DropOneOff(binary CLI, configDir, work, sid string) {
	if binary.Wsl != nil || sid == "" {
		return
	}
	RemoveSession(Sessions(configDir, work), sid)
}

// oneOffMargin is how long before its caller's deadline a one-off
// interactive run's helper ends on its own (claudetui.DeadlineEnv), for
// what it says to be read before the run is killed.
const oneOffMargin = 3 * time.Second

// HelperDeadline tells the helper when ctx ends, oneOffMargin early (a
// quarter of what is left, when that is less), nothing when it doesn't.
func HelperDeadline(ctx context.Context) []string {
	dl, ok := ctx.Deadline()
	if !ok {
		return nil
	}
	margin := min(oneOffMargin, time.Until(dl)/4)
	return []string{claudetui.DeadlineEnv + "=" + strconv.FormatInt(dl.Add(-margin).UnixMilli(), 10)}
}

// OneOffErr is why a one-off interactive run ended with no result: what
// its helper said, else that its caller stopped waiting, never only the
// exit status its kill left (on Windows "exit status 1", #4830).
func OneOffErr(ctx context.Context, stderr string, runErr error) error {
	if msg := strings.TrimSpace(stderr); msg != "" {
		return errors.New("Claude Code: " + Clip(msg))
	}
	if ctx.Err() != nil {
		return fmt.Errorf("Claude Code's interactive mode said nothing before magpie stopped waiting for it (%v)", ctx.Err())
	}
	if runErr != nil {
		return runErr
	}
	return errors.New("Claude Code ended with no answer")
}

// LogOneOff writes to app.log why a one-off interactive run (what) of
// the account in configDir failed (err): the reason the helper gave on
// stderr and the end of Claude Code's last screen, which err, the card's
// text, clips to its first 300 bytes. mydosu (#4830) found nothing in
// app.log to say why every read of a saved account failed. Secrets and
// the user's folders are taken out (LogSafe).
func LogOneOff(what, configDir, stderr string, err error) {
	if err == nil {
		return
	}
	why := strings.TrimSpace(stderr)
	if why == "" {
		why = err.Error()
	}
	who := "the account Claude Code is signed in to"
	if configDir != "" {
		who = "saved account " + filepath.Base(configDir)
	}
	log.Printf("claude: %s of %s failed: %s", what, who, LogSafe(why))
}

// homePath is a user's home folder in a path, on Windows, a Mac or
// Linux, with either slash: what follows it is kept, the user's name not.
var homePath = lazyre.New(`(?i)(?:\b[a-z]:)?[\\/]+(?:users|home)[\\/]+[^\\/\s"'│:]+`)

// LogSafe is s for app.log: secrets out (redact.Scrub), this user's home
// folder and any other home folder in it written ~, its spaces
// collapsed, and only its start and end kept when it is long.
func LogSafe(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = homeSafe(s)
	s = redact.Scrub(s)
	const head, tail = 300, 500
	if len(s) > head+tail {
		i := head
		for i > 0 && !utf8.RuneStart(s[i]) {
			i--
		}
		s = s[:i] + " " + ClipTail(s, tail)
	}
	return s
}

// claudeRun is the result Claude Code prints for a -p run with
// --output-format json.
type claudeRun struct {
	Type    string `json:"type"`
	IsError bool   `json:"is_error"`
	Result  string `json:"result"`
	// SessionID is the session the run said it is (stream-json's lines)
	SessionID string `json:"session_id"`
}

// Result reads the result from what claude -p --output-format json
// printed: one object, or, when the user turned on Claude Code's verbose
// output (its own config, which --setting-sources leaves on), an array of
// every message, the result last.
func Result(b []byte) (claudeRun, bool) {
	var res claudeRun
	if json.Unmarshal(b, &res) == nil {
		return res, true
	}
	var all []claudeRun
	if json.Unmarshal(b, &all) != nil {
		return claudeRun{}, false
	}
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].Type == "result" {
			return all[i], true
		}
	}
	return claudeRun{}, false
}

// disableDeepLinkSettings keeps every spawned Claude Code from registering
// the claude-cli:// OS URL handler (#4928): --setting-sources "" keeps the
// user's own disableDeepLinkRegistration from loading, and a headless run
// has no use for the handler. --settings is not one of the sources
// --setting-sources controls, so this applies however the user's settings
// read.
var disableDeepLinkSettings = withAnthropicModels(`{"disableDeepLinkRegistration":"disable"}`)

// claudeModelEnv are the variables Claude Code picks a model by: the main
// one, each tier's (what its alias, haiku in the warm-up, resolves to) and
// what /model says of it, the small fast model, the subagents' and the auto
// mode classifier's. Where magpie wires Claude Code to itself they hold
// magpie's routing names (claude/claude-haiku-5-5, group/opus-5-5[1m]),
// while a run on an account goes to Anthropic, which knows none of them.
// One in magpie's environment, or in ~/.claude.json's env, which Claude
// Code reads whatever --setting-sources says (2.1.327), sent the warm-up's
// haiku as claude/claude-haiku-5-5: Anthropic answered "There's an issue
// with the selected model" and the 5-hour window never opened
// (@ahz2ygnhjmIJ0E0 on X).
var claudeModelEnv = func() []string {
	out := []string{"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_MODEL", "ANTHROPIC_SMALL_FAST_MODEL",
		"CLAUDE_CODE_SUBAGENT_MODEL", "CLAUDE_CODE_AUTO_MODE_MODEL"}
	for _, tier := range []string{"OPUS", "SONNET", "HAIKU", "FABLE"} {
		for _, s := range []string{"", "_NAME", "_DESCRIPTION", "_SUPPORTED_CAPABILITIES"} {
			out = append(out, "ANTHROPIC_DEFAULT_"+tier+"_MODEL"+s)
		}
	}
	return out
}()

// withAnthropicModels is the --settings JSON object settings with each of
// claudeModelEnv set empty in its env: --settings outranks both the
// environment and ~/.claude.json, and an empty one is Claude Code's own
// default, so an alias is Anthropic's model and an id stays as given.
func withAnthropicModels(settings string) string {
	var m map[string]any
	if err := json.Unmarshal([]byte(settings), &m); err != nil {
		panic(err)
	}
	env := map[string]string{}
	for _, k := range claudeModelEnv {
		env[k] = ""
	}
	m["env"] = env
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// claudeRunSettings is a run's settings: no deep link, and the thinking
// shown as a summary. -p has --thinking-display, but the interactive mode
// (interactiveArgs drops that flag) shows none unless showThinkingSummaries
// is on, so a client saw no thinking at all (DIYgod on X, #5379). It costs
// no quota.
var claudeRunSettings = withAnthropicModels(`{"disableDeepLinkRegistration":"disable","showThinkingSummaries":true}`)

func UsageArgs() []string {
	return []string{"-p", "/usage", "--output-format", "json",
		// verbose: the array of every message, whose usage_report holds
		// the extra usage (ExtraUsage); Result reads it
		"--verbose",
		"--tools", "", "--strict-mcp-config", "--setting-sources", "", "--settings", disableDeepLinkSettings, "--no-session-persistence"}
}

func WarmArgs(model string) []string {
	return []string{"-p", "--output-format", "json", "--model", model,
		"--tools", "", "--strict-mcp-config", "--setting-sources", "", "--settings", disableDeepLinkSettings, "--no-session-persistence"}
}

// TUIWarmArgs are WarmArgs for the interactive mode's
// helper, which takes the bridge's stream-json.
func TUIWarmArgs(model string) []string {
	return []string{"-p", "--output-format", "stream-json", "--input-format", "stream-json", "--verbose", "--model", model,
		"--tools", "", "--strict-mcp-config", "--setting-sources", "", "--settings", disableDeepLinkSettings}
}

func Clip(s string) string {
	if len(s) > 300 {
		return s[:300] + "…"
	}
	return s
}

// BypassEnv lets the shim accept Claude Code's Bypass Permissions
// disclaimer (#5042) only in an account folder of magpie's: Claude Code
// records the acceptance in that folder's settings.json for good, and in
// the account it is signed in to (configDir "", the user's own config
// folder) that is the user's to give.
func BypassEnv(tui bool, configDir string) []string {
	if !tui || configDir == "" {
		return nil
	}
	return []string{claudetui.BypassEnv + "=1"}
}
