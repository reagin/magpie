package usage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The Usage page's Clear all removes the calls magpie recorded, and keeps
// who answered each conversation, which the gateway routes a Codex lead
// by: an answer only the log has, written before answered.jsonl was kept,
// is read in before the log goes. A refused call answered nothing, and a
// call after the clear is counted afresh.
func TestClearAllKeepsWhoAnswered(t *testing.T) {
	resetUsageTest(t)
	answered.Lock()
	answered.by = nil
	answered.Unlock()
	os.Remove(answeredPath())
	now := Clock()
	old, _ := json.Marshal(Record{Time: now.Add(-48 * time.Hour), Agent: "codex", Provider: "codex", ProviderAccount: "me@example.com", Host: "chatgpt.com as me@example.com", Model: "gpt-5.5", Input: 9, Output: 2, Status: 200, Session: "lead-old"})
	if err := os.MkdirAll(filepath.Dir(Path()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(), append(old, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	Append(Record{Time: now.Add(-time.Hour), Agent: "codex", Provider: "relay", ProviderKeyID: "fp", Model: "gpt-5.5", Input: 9, Output: 2, Status: 200, Session: "lead-new"})
	Append(Record{Time: now, Agent: "codex", Provider: "relay", Model: "gpt-5.5", Status: 500, Session: "lead-refused"})
	calls := func() int {
		n := 0
		Visit(time.Time{}, func(Record) { n++ })
		return n
	}
	if n := calls(); n != 3 {
		t.Fatalf("%d calls before the clear", n)
	}

	if err := ClearAll(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(Path()); !os.IsNotExist(err) {
		t.Fatalf("the log is still there: %v", err)
	}
	if n := calls(); n != 0 {
		t.Fatalf("%d calls after the clear", n)
	}
	since := now.Add(-answersKeep)
	check := func(when string) {
		t.Helper()
		if a := AnsweredIn(since, []string{"lead-old"}); len(a) != 1 || a[0].Account != "me@example.com" {
			t.Fatalf("%s: the lead the log alone had: %+v", when, a)
		}
		if a := AnsweredIn(since, []string{"lead-new"}); len(a) != 1 || a[0].KeyID != "fp" {
			t.Fatalf("%s: the lead answered since: %+v", when, a)
		}
		if a := AnsweredIn(since, []string{"lead-refused"}); len(a) != 0 {
			t.Fatalf("%s: a refused call answered: %+v", when, a)
		}
	}
	check("cleared")
	// read again from its file, as a start does
	answered.Lock()
	answered.by = nil
	answered.Unlock()
	check("read again")

	Append(Record{Time: Clock(), Agent: "codex", Provider: "relay", Model: "gpt-5.5", Input: 1, Output: 1, Status: 200})
	if n := calls(); n != 1 {
		t.Fatalf("%d calls after one more", n)
	}
}
