package ghtoken

import (
	"testing"

	"github.com/yetone/magpie/internal/platform/testenv"
)

// The tests run in a home of their own, so Settings is theirs.
func TestMain(m *testing.M) { testenv.Main(m) }
