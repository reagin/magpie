package claude

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/bridge/claudecode"
	"github.com/yetone/magpie/internal/gateway/egress"
	"github.com/yetone/magpie/internal/platform/edit"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/platform/wslrun"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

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

// Exe is magpie's own executable, as this Claude Code starts it.
func (c CLI) Exe() (string, error) {
	if c.Wsl != nil {
		return c.Wsl.Exe()
	}
	return os.Executable()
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

// AfterSubscriptionStart, when non-nil in tests, runs right after start
// returns and before serveSubscriptionAs calls req.runTold(run), pinning the
// window a resumed run's agent could otherwise race ahead of req.runTold.
var AfterSubscriptionStart func()

// BridgeHeardAfter is how long a Claude Code run may work on its turn
// with nothing of the reply before its client is told the reply goes on
// (keepBridgeHeard). Before it, a failure is still a status for the next
// account; after it, the client's stream begins, held for another account
// all the same (holdLead), so that its first event reaches the client
// well within the 600s Claude Code waits for one.
var BridgeHeardAfter = time.Minute
