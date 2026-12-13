package server

import (
	"strings"
	"testing"
)

// The soft memory limit is a quarter of what the process may use, never
// under the floor; a GOMEMLIMIT the user set wins without the memory being
// read, and memory not known sets none.
func TestSoftLimitFor(t *testing.T) {
	const gib = int64(1) << 30
	for _, c := range []struct {
		usable, want int64
	}{
		{2 * gib, 512 << 20},
		{64 * gib, 16 * gib},
		{512 << 20, softLimitFloor},
		{128 << 20, softLimitFloor},
	} {
		got, line := softLimitFor("", func() (int64, string) { return c.usable, "cgroup /memory.max" })
		if got != c.want || !strings.Contains(line, "cgroup /memory.max") {
			t.Errorf("%d MiB usable: limit %d MiB (%q), want %d MiB", c.usable>>20, got>>20, line, c.want>>20)
		}
	}
	read := false
	got, line := softLimitFor("1GiB", func() (int64, string) { read = true; return 2 * gib, "MemTotal" })
	if got != 0 || read || !strings.Contains(line, "GOMEMLIMIT=1GiB") {
		t.Errorf("GOMEMLIMIT=1GiB: limit %d, memory read %v, line %q; want the user's kept", got, read, line)
	}
	if got, line := softLimitFor("", func() (int64, string) { return 0, "" }); got != 0 || !strings.Contains(line, "no soft memory limit") {
		t.Errorf("memory not known: limit %d, line %q; want none", got, line)
	}
}
