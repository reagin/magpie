package mcp

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

// A write to a command that doesn't read its input ends with the request
// it is for, rather than once the command reads.
func TestWriteToACommandEndsWithItsRequest(t *testing.T) {
	cmd := exec.Command("sleep", "10")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Skip("no sleep here:", err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	w := deadlined(in)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	at := time.Now()
	n, err := w.write(ctx, make([]byte, 4<<20)) // more than a pipe holds
	if err == nil || time.Since(at) > 2*time.Second {
		t.Fatalf("wrote %d bytes, %v, after %s", n, err, time.Since(at))
	}
}
