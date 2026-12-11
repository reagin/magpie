package fastjson

import (
	"os"
	"testing"
)

// The package's tests run with held bodies guarded, as the gateway's do.
func TestMain(m *testing.M) {
	GuardHeld()
	os.Exit(HeldWrittenAfter(m.Run()))
}
