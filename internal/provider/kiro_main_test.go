package provider

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/platform/testenv"
	"github.com/yetone/magpie/internal/provider/antigravity"
	"github.com/yetone/magpie/internal/provider/claude"
	"github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/provider/copilot"
	"github.com/yetone/magpie/internal/provider/opencode"
)

// TestMain keeps the package's tests off the Kiro and Copilot CLI sign-ins
// of whoever runs them: Accounts() reads them, and asks Kiro who the account is. It also
// gives the package a home of its own (testenv), so what a test leaves
// behind it — a CLI's answer kept by refresh after the test is over —
// never lands in the runner's magpie, nor in APPDATA on Windows. And it
// keeps them off the network (testenv.Offline): a test of a sign-in or a
// key at a vendor's real address asks only what it serves on loopback.
// testSelfPID is what the package's tests take for magpie's own PID.
const testSelfPID = 1 << 30

func TestMain(m *testing.M) {
	testenv.NoTestLog() // #8401
	os.Exit(testenv.RunIn(m, func(home string) {
		testenv.Offline()
		kiroCLIDB = func() string { return filepath.Join(home, "kiro-test", "kiro-cli", "data.sqlite3") }
		kiroIDEDir = func() string { return filepath.Join(home, "kiro-test", "sso") }
		askKiroIdentity = func(string, string) (string, string) { return "", "" }
		// never the runner's keyring: a test that wants the Copilot
		// CLI's token there stands one in itself
		copilot.CLISecret = func(string) string { return "" }
		// the fakes of ChatGPT's backend read turns plain; codex_zstd's
		// tests send them as the real one is sent
		codex.ZstdForTests(false)
		// and bodies to OpenCode's gateway plain; opencode_gzip's tests send
		// them gzipped, as OpenCode 2.4.3 and later do
		opencode.GzipForTests(false)
		// the fakes' device sign-ins give an interval of 0: polled at
		// once, not a second apart (#2051)
		devicePollFloor = 10 * time.Millisecond
		// magpie's own PID, which antigravity.RunningNow and CodexPIDs leave out,
		// is one no fake process list gives: the tests' lists use small
		// PIDs, and in a fresh PID namespace the binary's own can be one
		// of them (#8810). Past every system's highest PID.
		antigravity.SelfPID = func() int { return testSelfPID }
		codex.SelfPID = func() int { return testSelfPID }
		// a sign-out ends a Claude sign-in through Claude Code, a program
		// testenv.Offline can't hold back: none is found, and the tests of
		// it stand one in
		claudeLogoutCLI = func() (claude.CLI, bool) { return claude.CLI{}, false }
	}))
}
