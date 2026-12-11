package admin

import (
	"testing"

	"github.com/yetone/magpie/internal/platform/testenv"
)

// the tests read settings.json (the page's look): a home of their own
func TestMain(m *testing.M) { testenv.Main(m) }
