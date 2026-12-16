package plugin

import (
	"log"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/platform/proc"
)

// Restart stops the host, so the next call starts one with the plugins
// as they are now. A host answering calls (a reply streaming, a sign-in
// waiting for its browser) finishes them first, while the calls made
// from now on go to the new one: a plugin updating never cuts a reply.
func Restart() { RestartFor() }

// RestartFor is Restart for a change of the plugins in specs alone (an
// install, an update, a removal, a switch): the next listing asks only
// their providers, and every other plugin's keep the lists they told
// (listScope). No spec is every plugin, as Restart. Each update had
// every plugin listed again, every vendor asked.
func RestartFor(specs ...string) {
	// the next host loads the plugins as they are now: what this magpie
	// installed is not another magpie's change (checkList)
	seeList(true)
	hostMu.Lock()
	h := current
	current = nil
	hostMu.Unlock()
	if h != nil {
		h.retire()
	}
	if len(specs) == 0 {
		specs = nil
	}
	forgetListing(false, specs)
	tellChanged()
}

// retireWait is how long a retired host may go on answering its calls.
var retireWait = 10 * time.Minute

// retiring are the hosts finishing their calls before they stop.
var retiring = map[*host]bool{}

// retire stops h now when it answers no call, else once it has answered
// them (retireWait at most), in the background.
func (h *host) retire() {
	if h.stopIfIdle() {
		return
	}
	hostMu.Lock()
	retiring[h] = true
	hostMu.Unlock()
	go func() {
		defer func() {
			hostMu.Lock()
			delete(retiring, h)
			hostMu.Unlock()
		}()
		end := time.Now().Add(retireWait)
		for time.Now().Before(end) {
			if h.stopIfIdle() {
				return
			}
			select {
			case <-h.dead:
				return
			case <-time.After(250 * time.Millisecond):
			}
		}
		h.stop()
	}()
}

// stopIfIdle stops h when it answers no call. A slot is held by every live
// or retiring call, so a call whose body is still draining counts too. The
// check and the stop are one step under h.mu, where admit takes a slot: a
// call admitted after it was found idle is never written to a closed stdin.
func (h *host) stopIfIdle() bool {
	h.mu.Lock()
	idle := len(h.slots) == 0
	if idle {
		h.stopping = true
	}
	h.mu.Unlock()
	if idle {
		h.stop()
	}
	return idle
}

// stopWait is how long a stopped host has to finish its calls; while it
// is renewing a sign-in it has up to stopRenewing in all, since a vendor
// that rotates its refresh token has already spent the old one, and the
// account is signed out unless the new one is saved. A renewal a plugin
// makes in a request under client.auth.lock counts too (host.js'
// tellRenewing).
var (
	stopWait     = 2 * time.Second
	stopRenewing = 15 * time.Second
)

func (h *host) stop() {
	h.mu.Lock()
	h.stopping = true
	h.mu.Unlock()
	h.in.Close()
	start := time.Now()
	wait := time.NewTimer(stopWait)
	defer wait.Stop()
	select {
	case <-h.dead:
		return
	case <-wait.C:
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for h.renewing.Load() > 0 && time.Since(start) < stopRenewing {
		select {
		case <-h.dead:
			return
		case <-tick.C:
		}
	}
	h.kill()
}

// kill ends the host's child and every process it started: a plugin's
// headless browser or daemon outlived a host killed alone, with no parent
// to end it (620 msedge.exe and 57GB of temp profiles in an hour on one
// Windows machine, #5402). The tree is the host's session on Unix and its
// job on Windows (proc.StartTree), so nothing outside it is reached.
func (h *host) kill() {
	if h.tree != nil {
		h.tree.Kill()
		return
	}
	if h.cmd.Process != nil {
		_ = h.cmd.Process.Kill()
	}
}

// stale counts the hosts in a row a change to the plugins replaced
// young (staleRetired), and holds the timer that takes a change once the
// host has lived its wait (staleLater). Under hostMu.
var stale struct {
	n     int
	timer *time.Timer
}

// staleYoung is how long after its wait a host must have lived for its
// replacement not to count as one more in a row; staleFloor is the first
// wait, from the third host in a row on, doubled each one after, up to
// staleCap. A var for the tests.
var (
	staleYoung = 15 * time.Second
	staleFloor = 5 * time.Second
	staleCap   = 5 * time.Minute
)

// staleNeed is how long a host must live before a change to the plugins
// replaces it, after n hosts in a row replaced young: none for the first
// two, so an edit to a plugin is taken at once.
func staleNeed(n int) time.Duration {
	if n < 2 {
		return 0
	}
	d := staleFloor
	for i := 2; i < n && d < staleCap; i++ {
		d *= 2
	}
	return min(d, staleCap)
}

// staleWait is how much longer h goes on before a change to the plugins
// replaces it. A plugin that writes into its own files as it starts, or
// anything else that changes them each time the host starts, had a new
// host started every few seconds for as long as magpie ran, every other
// plugin with it (lzyleo on Discord). A host not started here (the
// tests' fakes) has none.
func staleWait(h *host) time.Duration {
	if h.started.IsZero() {
		return 0
	}
	return staleNeed(stale.n) - time.Since(h.started)
}

// staleRetired counts h, replaced by a change to the plugins.
func staleRetired(h *host) {
	if !h.started.IsZero() && time.Since(h.started) < staleNeed(stale.n)+staleYoung {
		stale.n++
	} else {
		stale.n = 0
	}
	if stale.timer != nil {
		stale.timer.Stop()
		stale.timer = nil
	}
}

// staleLater takes the change to the plugins once wait has passed, the
// host asked for again then.
func staleLater(wait time.Duration) {
	if stale.timer != nil {
		return
	}
	log.Printf("plugin: the plugins keep changing (%d hosts in a row); the next host starts in %s", stale.n, wait.Round(time.Second))
	var t *time.Timer
	t = time.AfterFunc(wait, func() {
		hostMu.Lock()
		mine := stale.timer == t
		if mine {
			stale.timer = nil
		}
		hostMu.Unlock()
		if mine {
			changed()
		}
	})
	stale.timer = t
}

// staleStop forgets the hosts replaced in a row, and the change waiting.
func staleStop() {
	hostMu.Lock()
	if stale.timer != nil {
		stale.timer.Stop()
		stale.timer = nil
	}
	stale.n = 0
	hostMu.Unlock()
}

// heavyMB is how much memory a host may hold before it is replaced:
// past it, and still past it after a full collection, the host says so
// ("heavy") and a new host takes the calls made from then on while the
// old one finishes its own (recycle). A plugin that holds on to what
// its requests leave behind grows the shared host until the system ends
// it: 783 MiB after 2h25m on a small Linux server, where the kernel's
// OOM killer took it, with four plugins and their requests going through
// it. Measured with every plugin of that report loaded and 3000 600KB
// requests, 4 at a time, a host holds 84 to 236 MiB, so the bound leaves
// room for that twice over. The host checks every heavyEvery, once it
// has been up heavyAfter; tests shorten all three.
var (
	heavyMB    = 512
	heavyAfter = 10 * time.Minute
	heavyEvery = time.Minute
)

// heavyBound is the host's memory bound, in MiB: heavyMB, or half of what
// magpie's processes may use when that is less (a container's limit,
// proc.MemLimit), heavyFloorMB at least. heavyMB alone is the whole of a
// 512 MiB container, so a host growing in one was ended by the kernel's
// OOM killer, magpie with it, before it was ever replaced (precis1onz on
// X). Half leaves the other half to magpie and the Claude Code it runs.
func heavyBound() int {
	limit, _ := heavyMemLimit()
	if limit <= 0 {
		return heavyMB
	}
	return min(heavyMB, max(int(limit>>21), heavyFloorMB))
}

// heavyFloorMB is the least heavyBound gives: a host with a few plugins
// holds ~60 MiB before its first request.
const heavyFloorMB = 128

// heavyMemLimit is what heavyBound reads the limit from; a var for tests.
var heavyMemLimit = proc.MemLimit

// recycle replaces h, when it is still the host calls go to, as a plugin
// update does (Restart): the calls h is answering finish on it, and the
// next call starts a new host. recycles counts the hosts it replaced.
func (h *host) recycle() {
	hostMu.Lock()
	if current != h {
		hostMu.Unlock()
		return
	}
	current = nil
	hostMu.Unlock()
	recycles.Add(1)
	h.retire()
	changed()
}

var recycles atomic.Int64
