package listen

import (
	"fmt"
	"io"
	"net"
	"os"
	"testing"

	"github.com/yetone/magpie/internal/platform/testenv"
)

// The tests run in a home of their own, never the user's real files.
// With MAGPIE_PROC_SLEEP set, the test binary runs until its stdin closes
// (listen_test.go).
//
// With MAGPIE_PROC_LISTEN set to an address, it listens there first, says
// "listening" and then runs the same way (holder_test.go).
func TestMain(m *testing.M) {
	if addr := os.Getenv("MAGPIE_PROC_LISTEN"); addr != "" {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			fmt.Println("error", err)
			os.Exit(1)
		}
		defer ln.Close()
		fmt.Println("listening")
		io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	if os.Getenv("MAGPIE_PROC_SLEEP") != "" {
		io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	testenv.Main(m)
}
