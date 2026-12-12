package sessions

import (
	"os"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/gateway"
	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// A listing's titler asks once whether magpie recorded anything: with
// nothing recorded, each of its many sessions costs nothing, not a Stat and
// a folder name (#2278). Once something is recorded, a titler made after
// finds the title as GatewayTitle does.
func TestGatewayTitlerAsksOnce(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := os.Stat(gateway.Dir()); err == nil {
		t.Fatal("a fresh config folder has recordings")
	}
	title := GatewayTitler()
	if n := testing.AllocsPerRun(100, func() { _ = title("pi", "ses_1") }); n != 0 {
		t.Fatalf("a session's title with nothing recorded made %v allocations", n)
	}
	if err := gateway.SetRecording(true, false); err != nil {
		t.Fatal(err)
	}
	turn := gateway.Turn{Agent: "pi", Session: "ses_1", Time: time.Now().UTC(),
		Input: []store.Part{{Role: "user", Kind: "text", Text: "Deploy the staging server"}}}
	if err := gateway.SaveTurn(turn); err != nil {
		t.Fatal(err)
	}
	title = GatewayTitler()
	if got := title("pi", "ses_1"); got != "Deploy the staging server" || got != GatewayTitle("pi", "ses_1") {
		t.Fatalf("titler's title %q, GatewayTitle's %q", got, GatewayTitle("pi", "ses_1"))
	}
	if got := title("pi", "ses_2"); got != "" {
		t.Fatalf("another session's title %q", got)
	}
}
