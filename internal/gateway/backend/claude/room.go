package claude

import (
	"fmt"
	"runtime"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/settings"
)

// RoomWait is how long a Claude Code waits for room before its
// request is answered 503.
var RoomWait = 2 * time.Minute

// Full is the error of an ask that found no room in RoomWait.
type Full struct {
	Live, Most int
	Why        string
	Waited     time.Duration
}

// NoRoomSaid is in every Full's words, as routing finds it
// (NoRoom).
const NoRoomSaid = "Claude Code processes are running, as many as may run at once"

// NoRoom says whether a failed reply is the bridge's 503 for a full
// claudeRoom.
func NoRoom(status int, body []byte) bool {
	return status == 503 && fastjson.BodyHas(body, NoRoomSaid)
}

func (e *Full) Error() string {
	return fmt.Sprintf("%d "+NoRoomSaid+" (%s); none ended within %s. "+
		"Set how many may run with `magpie claude-code runs N` (claudeRunsMost in settings.json)",
		e.Live, e.Why, e.Waited)
}

// RunsMost is how many Claude Code processes may run at once, and
// what says so: the user's claudeRunsMost, else what this machine's memory
// holds (claudeMemRuns), else 0, no bound.
func RunsMost() (int, string) {
	if n := settings.Shared().ClaudeRunsMost; n > 0 {
		return n, "claudeRunsMost in settings"
	}
	return claudeMemRuns()
}

// ClaudeMemRuns is how many Claude Code processes this machine's memory
// holds, and why; 0 when not bounded by it (`magpie claude-code runs`).
func ClaudeMemRuns() (int, string) { return claudeMemRuns() }

// The memory a Claude Code process is given, and what is kept for magpie
// and the rest of the machine, as the bound is sized from memory: 512 MiB
// holds 2, 1 GiB 6.
const (
	claudeRunMiB     = 128
	claudeReserveMiB = 256
)

var MemRuns struct {
	sync.Mutex
	Known bool
	N     int
	Why   string
}

// claudeMemRuns is how many Claude Code processes this machine's memory
// holds: (limit - claudeReserveMiB) / claudeRunMiB, 1 at least, the
// limit the least of the cgroup's memory.max and memory.high (v1: its
// memory.limit_in_bytes) and MemTotal. A machine whose memory can't be
// read, or that isn't Linux, has no bound from it (0): a limit not known
// is not a small one. It is read once.
func claudeMemRuns() (int, string) {
	MemRuns.Lock()
	defer MemRuns.Unlock()
	if !MemRuns.Known {
		MemRuns.Known = true
		if limit, why := MemLimit(MemGOOS, MemRoot); limit > 0 {
			n := RunsFor(limit)
			MemRuns.N = n
			MemRuns.Why = fmt.Sprintf("%d MiB of memory (%s) holds %d", limit>>20, why, n)
		}
	}
	return MemRuns.N, MemRuns.Why
}

// RunsFor is how many Claude Code processes limit bytes of memory hold.
func RunsFor(limit int64) int {
	return max(int((limit>>20-claudeReserveMiB)/claudeRunMiB), 1)
}

// MemGOOS and MemRoot are the system MemLimit reads, and the root its
// files are under, for tests.
var (
	MemGOOS = runtime.GOOS
	MemRoot = "/"
)

// MemOwn says MemLimit reads this computer, so where it reads nothing
// the computer's memory may stand in. A test's root is not this computer
// even when it names this computer's system: such a root, holding
// nothing, read the test machine's own memory as its own (#5118, on Linux
// CI and WSL).
func MemOwn() bool { return MemGOOS == runtime.GOOS && MemRoot == "/" }

// MemLimit is the memory magpie's processes may use (proc.MemLimitAt).
func MemLimit(goos, root string) (int64, string) { return proc.MemLimitAt(goos, root) }

// RoomLook is how often an ask waiting for room looks again for a run to
// let go, unasked.
var RoomLook = 5 * time.Second

// RoomParkLongest is how long a run waiting on its caller's tool results
// is kept while an ask waits for room: less than RoomWait, so an ask
// can have it. A lead conversation waits on its parallel subagents' Task
// calls for as long as they work, and each subagent is a conversation of
// its own that needs a Claude Code: kept until parkLongest (5 minutes),
// the lead held a place while its subagents waited 2 minutes for one and
// were answered 503 ("4 Claude Code processes are running … none ended
// within 2m0s", Wing8Aqua on X, a 768 MiB magpie.service). Let go, the
// lead's results go to a new run told the whole conversation, as past
// parkLongest; a tool that answers within the minute (a read, a command)
// keeps its run.
var RoomParkLongest = time.Minute
