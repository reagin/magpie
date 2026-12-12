package proc

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/platform/testenv"
)

// The tests run in a home of their own, never the user's real files.
// With MAGPIE_PROC_RAN set, the test binary stands in for a program a
// probe asks its version (guiexe_windows_test.go): it notes that it was
// started there and answers.
//
// With MAGPIE_PROC_HOLD set to a number of MiB, it holds that much
// resident until it is killed (rss_unix_test.go).
//
// With MAGPIE_PROC_ENV set, it prints the environment it was left with,
// one variable a line, which is what it would hand a program it started
// (hostauth_test.go).
func TestMain(m *testing.M) {
	if os.Getenv("MAGPIE_PROC_ENV") != "" {
		for _, e := range os.Environ() {
			fmt.Println(e)
		}
		os.Exit(0)
	}
	if mib, err := strconv.Atoi(os.Getenv("MAGPIE_PROC_HOLD")); err == nil && mib > 0 {
		b := make([]byte, mib<<20)
		for i := 0; i < len(b); i += 4096 {
			b[i] = 1
		}
		fmt.Println("holding")
		time.Sleep(time.Hour)
		runtime.KeepAlive(b)
		os.Exit(0)
	}
	if ran := os.Getenv("MAGPIE_PROC_RAN"); ran != "" {
		if f, err := os.OpenFile(ran, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintln(f, os.Args[0])
			f.Close()
		}
		fmt.Println("2.2.5")
		os.Exit(0)
	}
	testenv.Main(m)
}
