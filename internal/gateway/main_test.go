package gateway

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/bridge/claudecode"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/gwbudget"
	"github.com/yetone/magpie/internal/gateway/gwmw"
	"github.com/yetone/magpie/internal/gateway/routes"
	"github.com/yetone/magpie/internal/mcp/coderun"
	"github.com/yetone/magpie/internal/platform/agentenv"
	"github.com/yetone/magpie/internal/platform/proc/tool"
	"github.com/yetone/magpie/internal/platform/testenv"
	"github.com/yetone/magpie/internal/plugin/middleware"
	"github.com/yetone/magpie/internal/privacy/masking"
	"github.com/yetone/magpie/internal/provider"
	providercodex "github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/provider/opencode"
	"github.com/yetone/magpie/internal/usage/budget"
)

// standInsEnv names the folder of a test binary's stand-in CLIs, for a
// test binary it starts again.
const standInsEnv = "MAGPIE_GATEWAY_TEST_STAND_INS"

func TestMain(m *testing.M) {
	if coderun.Helping() {
		// a run_code script: the test binary is the helper (hubCodeRun)
		os.Exit(coderun.Main())
	}
	serveRotation()
	serveMiddleware()
	limitsOn = gwbudget.Limit(budget.Limiter{})
	// the test binary is no magpie: it runs no claude-tui-helper
	claude.TUIRuns = false
	// the tests serve their Remote magpie from this process, which is
	// then this magpie itself (remote_self_test.go turns it on again)
	provider.LeaveOutSelf = false
	// a test never reaches the network: a request from a LAN address
	// (RemoteAddr 192.168.…) asks no DNS or computer for its name
	clientNames.look = func(context.Context, netip.Addr) string { return "" }
	code, err := isolatedTests(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}

// Isolate every process, including the cold-start redaction tests. HOME
// alone does not isolate the system keyring or the CLIs on PATH, and
// account caches eventually expire: discovery must keep finding only the
// test's sign-ins and CLIs.
func isolatedTests(m *testing.M) (int, error) {
	home, err := os.MkdirTemp("", "magpie-gateway-test-")
	if err != nil {
		return 1, err
	}
	defer os.RemoveAll(home)
	for name, value := range map[string]string{
		"HOME": home, "USERPROFILE": home,
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"XDG_CACHE_HOME":  filepath.Join(home, ".cache"),
		"XDG_DATA_HOME":   filepath.Join(home, ".local", "share"),
		"APPDATA":         filepath.Join(home, "AppData", "Roaming"),
		"LOCALAPPDATA":    filepath.Join(home, "AppData", "Local"),
	} {
		if err := os.Setenv(name, value); err != nil {
			return 1, err
		}
	}
	// The package isolates itself rather than through testenv.Run, so it
	// says so as testenv does: what reads the marker (a CLI identity kept
	// on disk, provider.keepsIdentities; the machine's own folders,
	// tool.SystemDirs) then acts as in any isolated test binary. Without it
	// an ask still going when its test ended wrote cli-identity.json into
	// the next test's folder as that was removed (#1524, again after
	// 9c377231 dropped this package's own switch).
	if err := os.Setenv(testenv.Marker, home); err != nil {
		return 1, err
	}
	for _, name := range agentenv.Vars {
		if err := os.Unsetenv(name); err != nil {
			return 1, err
		}
	}
	// The machine's proxy variables too: net/http freezes them into its
	// first routed request, so a test that sets its own afterwards (search's
	// Auto, by ALL_PROXY alone) reads the machine's instead, and its
	// searcher goes out through a proxy that cannot reach the test's
	// servers.
	testenv.ClearProxy()
	// The fakes of ChatGPT's backend read turns plain; codex_zstd_test's
	// send them zstd, as the real one is sent.
	providercodex.ZstdForTests(false)
	// So do the fakes of OpenCode's gateway; opencode_gzip_test's get
	// bodies gzipped, as OpenCode 2.4.3 and later send them.
	opencode.GzipForTests(false)
	// and speak HTTP: codex_socket_test's fakes speak the WebSocket
	codex.SocketOff.Store(true)
	// Finding an inert CLI also prevents discovery from falling back to
	// one installed at an absolute system path. A machine's own Claude
	// Code is passed over too: FindTools would otherwise compare its
	// version with a test's fake by running the fake, which turns that
	// version probe into an extra bridge run (#8274). Its PATH folder
	// stays, so the other tools beside it remain usable.
	// A test binary this one starts again (the cold-start redaction tests)
	// runs the stand-ins its parent made: on macOS a newly written program
	// waits for the system's first-run check, and under a full suite's load
	// a child's account discovery spent its whole 20s on new stand-ins.
	bin := os.Getenv(standInsEnv)
	if bin == "" {
		bin = filepath.Join(home, "bin")
		if err := os.Mkdir(bin, 0o755); err != nil {
			return 1, err
		}
		if err := testenv.StandIns(bin, []string{"secret-tool", "claude", "codex", "cursor-agent", "devin", "grok", "kiro-cli", "qwen"}); err != nil {
			return 1, err
		}
		defer testenv.RemovePrograms()
		if err := os.Setenv(standInsEnv, bin); err != nil {
			return 1, err
		}
	}
	if err := os.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		return 1, err
	}
	findClaude := func() string {
		if p, err := tool.LookPath("claude"); err == nil {
			return p
		}
		p, _ := claudecode.Downloaded()
		return p
	}
	claude.Find = findClaude
	restoreClaude := provider.ClaudeExecutableForTest(findClaude)
	defer restoreClaude()
	tool.Forget()
	// no route is written to disk behind a test's back; the history's own
	// tests call saveRoute themselves
	keepRoutes = false
	// no test asks a vendor: a provider with a real base URL and a made-up
	// key would, in the background (a plan key's windows, #1016), and a
	// plugin host's first start fetched models.dev
	testenv.Offline()
	// and no rest waits on a reading in the background: it would ask a
	// test's fake upstream after the test ended (#2036, CodeAlex52)
	awaitAllowance = func(context.Context, string, string) bool { return false }
	// a Codex side call (a title, a commit message) whose turn the test
	// never sends takes the last model at once, not after the 5s a real
	// one waits for its conversation's next turn: a test of that wait
	// sets its own (codex_follow_test.go)
	codex.SideWait = 100 * time.Millisecond
	// no route writes a request body in place while it is held
	fastjson.GuardHeld()
	return fastjson.HeldWrittenAfter(m.Run()), nil
}

// The package's tests run as an isolated test binary: nothing the marker
// turns off (a CLI identity kept on disk, #1524) runs behind a test's back.
func TestRunsAsAnIsolatedTestBinary(t *testing.T) {
	if os.Getenv(testenv.Marker) == "" {
		t.Fatalf("TestMain left %s unset", testenv.Marker)
	}
}

// rotation is what serveRotation registered: the routings plugins/rotation
// serves, which the gateway's tests route by as a user with it on does.
var rotation []func()

// masked and chained are the gateway's middleware point as
// plugins/redact and plugins/middleware serve it, on in every test but
// those of it off (withoutMasker, withoutMiddleware).
var masked, chained func()

func serveMiddleware() {
	masked = gwmw.Mask(masking.Masker{})
	chained = gwmw.Use(middleware.Chain{})
}

// withoutMasker takes the masker away for t, as plugins/redact off does.
func withoutMasker(t *testing.T) {
	masked()
	t.Cleanup(func() { masked = gwmw.Mask(masking.Masker{}) })
}

// withoutMiddleware takes the JS middleware chain away for t, as
// plugins/middleware off does.
func withoutMiddleware(t *testing.T) {
	chained()
	t.Cleanup(func() { chained = gwmw.Use(middleware.Chain{}) })
}

func serveRotation() {
	for name, s := range routes.Builtin {
		rotation = append(rotation, routes.Register(name, s))
	}
}

// withoutRotation takes them away for t, as plugins/rotation off does.
func withoutRotation(t *testing.T) {
	for _, remove := range rotation {
		remove()
	}
	rotation = nil
	t.Cleanup(serveRotation)
}

// limitsOn is plugins/budget on: the gateway's tests hold gateway keys to
// their limits, as a user with it on has.
var limitsOn func()

// withoutLimits is plugins/budget off for t, with no refresh to turn it
// on: a key held to a limit is refused with nothing sent.
func withoutLimits(t *testing.T) {
	limitsOn()
	t.Cleanup(func() { limitsOn = gwbudget.Limit(budget.Limiter{}) })
}
