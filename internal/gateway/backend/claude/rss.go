package claude

import (
	"fmt"
	"sync"

	"github.com/yetone/magpie/internal/platform/proc"
)

// A Claude Code run is kept for its conversation's next turn, turn after
// turn, for days on a service that is never restarted, and nothing bounded
// what one process grew to: claudeRoom bounds how many run, not how large
// each is. On a 31 GiB host one reached 8 GiB resident after four days of
// a large conversation, and the kernel's OOM killer took the machine's
// other work with it (#3256). Once a turn is over, a run holding more than
// RunBudget is let go instead of kept: its session is shelved, and
// the next turn resumes it in a new Claude Code, which asks Anthropic the
// same cached prefix.
//
// The budget is an eighth of what magpie's processes may use (MemLimit on
// Linux, the computer's memory elsewhere), RunFloor at least, and
// half of it at most: the floor alone was twice a 512 MiB container, so
// there a run grew until the kernel's OOM killer ended the container
// before it was ever let go (precis1onz on X). Where neither is known,
// RunUnknown. A Claude Code holds ~100 MiB of its own at the start
// (claudeRoom).
const (
	RunFloor   = 1 << 30
	RunUnknown = 4 << 30
)

// RunRSS reads a run's resident memory, for tests to give one.
var RunRSS = func(t *proc.Tree) (int64, bool) { return t.RSS() }

var RunBudgetOnce struct {
	sync.Once
	n   int64
	why string
}

// RunBudget is the most a Claude Code run may hold resident and
// still be kept for its next turn, and what sized it.
func RunBudget() (int64, string) {
	RunBudgetOnce.Do(func() {
		limit, why := MemLimit(MemGOOS, MemRoot)
		if limit <= 0 && MemOwn() {
			limit, why = proc.MemTotal(), "the computer's memory"
		}
		if limit <= 0 {
			RunBudgetOnce.n, RunBudgetOnce.why = RunUnknown, "memory not known"
			return
		}
		RunBudgetOnce.n = min(max(limit/8, RunFloor), limit/2)
		RunBudgetOnce.why = fmt.Sprintf("an eighth of %d MiB (%s), %d MiB at least, half at most", limit>>20, why, RunFloor>>20)
	})
	return RunBudgetOnce.n, RunBudgetOnce.why
}

// SizeUpStart runs a sizeUp reading beside the request; a var so a test
// can wait for its readings, and what they let go, before it ends.
var SizeUpStart = func(read func()) { go read() }
