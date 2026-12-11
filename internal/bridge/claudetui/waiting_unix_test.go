//go:build darwin || linux

package claudetui

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A Claude Code that draws nothing is told by what it waits on. One held
// 45s by a command that never answered, with nothing on its screen, was
// told only "0 bytes read" (sowhynot): it now names the command.
func TestShimSaysWhatAnUndrawnClaudeWaitsOn(t *testing.T) {
	helper := filepath.Join(t.TempDir(), "helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nread x\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		env  []string
		want []string
	}{
		{"command", []string{"FAKE_WAITS=" + helper}, []string{"(0 bytes read); it waits on sh helper (for", "MiB resident"}},
		{"silent", []string{"FAKE_SILENT=1"}, []string{"(0 bytes read); it runs no command,", "MiB resident"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			// the deadline is fixed before the shim and its fake start,
			// and a loaded runner spent all but 100ms of a 3s one there
			// before the fake had started its command: the window
			// leaves room for both to start
			by := time.Now().Add(10 * time.Second).UnixMilli()
			out, stderr, err := runEnds(t, t.TempDir(), append(c.env, DeadlineEnv+"="+strconv.FormatInt(by, 10)))
			if err == nil || strings.Contains(out, `"type":"result"`) {
				t.Fatalf("ended %v, wrote %q", err, out)
			}
			for _, w := range c.want {
				if !strings.Contains(stderr, w) {
					t.Fatalf("stderr lacks %q: %q", w, stderr)
				}
			}
		})
	}
}
