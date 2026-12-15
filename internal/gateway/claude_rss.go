package gateway

import (
	"fmt"
	"log"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
)

// sizeUp reads what the run holds once its turn is over, off the
// request, and lets it go past claude.RunBudget times share/2 (2 a whole
// turn, 3 a run that waits on tool calls): letGo is given why, and lets it
// go if it still waits where its turn left it. What it holds is logged
// either way: a run's growth across turns is in the log, for an OOM to be
// put down to the process it was. One waiting on its caller's tool
// results has no session to shelve there: let go, it is started anew with
// the whole conversation, which Anthropic's cache has not seen, so it is
// let go only past half as much again.
//
// The reading asks the system about the run's processes, and that can
// hang where nothing ends it: `ps -A` on a Mac with a stale NFS mount sat
// in the kernel past its kill. Read before the request's handler returned,
// it held the request's slot for good, one more each turn, until every
// request waited and was refused (mayne_wong on X). The run is kept, or
// left waiting, first; a reading that comes late, or never, holds nothing.
func (r *subscriptionRun) sizeUp(share int64, letGo func(why string)) {
	r.mu.Lock()
	t := r.tree
	r.mu.Unlock()
	if t == nil {
		return
	}
	// read here, on the request: a test's own are put back as it ends
	read, start := claude.RunRSS, claude.SizeUpStart
	budget, why := claude.RunBudget()
	budget = budget * share / 2
	pid := r.pid()
	start(func() {
		rss, ok := read(t)
		if !ok {
			return
		}
		log.Printf("claude: Claude Code pid %d (%s) holds %d MiB after its turn; %d MiB may be kept (%s)", pid, r.model, rss>>20, budget>>20, why)
		if rss <= budget {
			return
		}
		letGo(fmt.Sprintf("its Claude Code held %d MiB, over the %d MiB a run may hold to be kept (%s)", rss>>20, budget>>20, why))
	})
}

// pid is the run's Claude Code process id, 0 before it starts. It is
// read once tree is set under mu: cmd.Process is written by cmd.Start,
// which a list of the runs may be reading through.
func (r *subscriptionRun) pid() int {
	r.mu.Lock()
	t := r.tree
	r.mu.Unlock()
	if t == nil || r.cmd == nil || r.cmd.Process == nil {
		return 0
	}
	return r.cmd.Process.Pid
}

// letGoOversized lets go of a run whose turn was whole and that holds too
// much to be kept (sizeUp), if it still waits at key, where keepIdle left
// it: its session is shelved there, as one let go past idleMost is, so the
// next turn resumes it in a new Claude Code. One taken for its next turn
// meanwhile is read again once that is over.
func (b *subscriptionBridge) letGoOversized(r *subscriptionRun, key, why string) {
	b.mu.Lock()
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed || r.idleKey != key || b.idle[key] != r {
		b.mu.Unlock()
		return
	}
	delete(b.idle, key)
	b.shelve(r, false)
	r.idleKey = ""
	b.mu.Unlock()
	log.Printf("claude: Claude Code pid %d (%s) is let go: %s; its conversation's next turn resumes its session in a new one", r.pid(), r.model, why)
	r.abortFor(why)
}
