package fastjson

import (
	"fmt"
	"hash/maphash"
	"os"
	"sync"
)

// heldWritten lists the held bodies found written in place when they were
// released, for TestMain to fail the run on, and the guard test to find
// its own in.
var heldWritten struct {
	sync.Mutex
	bodies []string
}

// GuardHeld has every body Hold lists checked, at its release, against
// the bytes it was held with (checkHeldBody): a test binary's TestMain
// calls it, and HeldWrittenAfter, so no route writes a held body in place.
func GuardHeld() {
	seed := maphash.MakeSeed()
	checkHeldBody = func(body []byte) func() {
		sum := maphash.Bytes(seed, body)
		return func() {
			if maphash.Bytes(seed, body) == sum {
				return
			}
			heldWritten.Lock()
			heldWritten.bodies = append(heldWritten.bodies, string(body))
			heldWritten.Unlock()
		}
	}
}

// HeldWrittenAfter fails a run in which a held body was written in place.
func HeldWrittenAfter(code int) int {
	heldWritten.Lock()
	defer heldWritten.Unlock()
	if len(heldWritten.bodies) == 0 {
		return code
	}
	for _, b := range heldWritten.bodies {
		fmt.Fprintf(os.Stderr, "a request body was written in place while held (Hold): %.200q\n", b)
	}
	return 1
}
