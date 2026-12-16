package gateway

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/provider"
)

// Only the turn the request is in is read: an earlier turn's failures
// are over, and so is its depth.
func TestStepsFromTheTurnsStart(t *testing.T) {
	round := func(id, command, result string) []ir.Message {
		args, _ := json.Marshal(map[string]any{"command": command})
		return []ir.Message{
			{Role: "assistant", Parts: []ir.Part{{Kind: ir.ToolCall, ID: id, Name: "Bash", Args: args}}},
			{Role: "user", Parts: []ir.Part{{Kind: ir.ToolResult, CallID: id, Text: result}}},
		}
	}
	msgs := []ir.Message{{Role: "user", Parts: []ir.Part{{Kind: ir.Text, Text: "fix the build"}}}}
	msgs = append(msgs, round("call-0", "make", "fatal error: out of memory")...)
	msgs = append(msgs, round("call-1", "make", "fatal error: out of memory")...)
	msgs = append(msgs,
		ir.Message{Role: "assistant", Parts: []ir.Part{{Kind: ir.Text, Text: "the box is out of memory"}}},
		ir.Message{Role: "user", Parts: []ir.Part{{Kind: ir.Text, Text: "now rename the helper"}}})
	msgs = append(msgs, round("n", "go build ./...", "ok")...)
	req := &Request{Request: ir.Request{Messages: msgs}}
	_, _, at := turnBegun(req)
	s := stepsOf(req, at)
	if s.Severity != 0 || s.Repeated || s.Depth != 3 || s.Results != 1 || s.Stuck() != "" {
		t.Fatalf("%+v", s)
	}
}

// toolChat is a Chat conversation of one turn whose tool rounds ran these
// shell commands and got these results.
func toolChat(words string, rounds ...[2]string) string {
	ms := []string{`{"role":"user","content":` + quote(words) + `}`}
	for i, r := range rounds {
		id := fmt.Sprintf("c%d", i)
		args, _ := json.Marshal(map[string]string{"command": r[0]})
		ms = append(ms, `{"role":"assistant","content":null,"tool_calls":[{"id":"`+id+`","type":"function","function":{"name":"Bash","arguments":`+quote(string(args))+`}}]}`,
			`{"role":"tool","tool_call_id":"`+id+`","content":`+quote(r[1])+`}`)
	}
	return `{"model":"group/r","messages":[` + strings.Join(ms, ",") + `]}`
}

// A turn the decision model took to be easy goes to the easy rule's
// member; when its tool rounds then fail the same way twice, the rest of
// the turn goes to the hard rule's, and the trace says why. The turn
// stays there: a later round with nothing failing is still held on it.
func TestStepUpWithinATurn(t *testing.T) {
	s, c, _, _ := smartRuled(t, "")
	c.set("2", 0)
	words := "make the tests pass"
	fail := "--- FAIL: TestParse\npanic: runtime error: index out of range [3]\n\ngoroutine 7 [running]:\nmain.parse(/src/a.go:12)"
	out, r := postOK(t, s, "cc", toolChat(words))
	if !strings.Contains(out, "from ka") || r.Rule == nil || r.Rule.Use != "a/small" {
		t.Fatalf("turn start: %s %+v", out, r.Rule)
	}
	rounds := [][2]string{{"go test ./...", fail}}
	out, r = postOK(t, s, "cc", toolChat(words, rounds...))
	if !strings.Contains(out, "from ka") || !r.Rule.Held || r.Rule.Step != nil {
		t.Fatalf("one failure: %s %+v", out, r.Rule)
	}
	rounds = append(rounds, [2]string{"cat a.go", "package main"}, [2]string{"go test ./...", strings.Replace(fail, "[3]", "[4]", 1)})
	out, r = postOK(t, s, "cc", toolChat(words, rounds...))
	st := r.Rule.Step
	if !strings.Contains(out, "from kb") || r.Rule.Use != "b/big" || r.Rule.N != 1 || r.Rule.Held || st == nil ||
		st.N != 2 || st.From != "a/small" || st.Why != "repeated" || st.Depth != 7 || !slices.Contains(st.Patterns, "runtime_panic") {
		t.Fatalf("the same failure twice: %s %+v %+v", out, r.Rule, st)
	}
	rounds = append(rounds, [2]string{"go test ./...", "ok"})
	out, r = postOK(t, s, "cc", toolChat(words, rounds...))
	if !strings.Contains(out, "from kb") || r.Rule.Use != "b/big" || !r.Rule.Held || r.Rule.Step == nil || r.Rule.Step.From != "a/small" {
		t.Fatalf("after: %s %+v", out, r.Rule)
	}
}

// What doesn't step up: a turn whose rounds read files full of errors, a
// turn already on the hard rule, and a group that is strict.
func TestStepUpNotWhen(t *testing.T) {
	fail := "error[E0308]: mismatched types at /tmp/a/src/lib.rs:12"
	twice := [][2]string{{"cargo build", fail}, {"cargo build", fail}}
	for _, c := range []struct {
		name, aff, answer, want string
		rounds                  [][2]string
	}{
		{"reads", "", "2", "ka", [][2]string{{"cat build.log", fail}, {"grep -n error build.log", fail}, {"cat missing.log", "cat: missing.log: No such file or directory"}}},
		{"one failure", "", "2", "ka", twice[:1]},
		{"already hard", "", "1", "kb", twice},
		{"strict", provider.AffinityStrict, "2", "ka", twice},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, cls, _, _ := smartRuled(t, c.aff)
			cls.set(c.answer, 0)
			postOK(t, s, "cc", toolChat("fix the build"))
			out, r := postOK(t, s, "cc", toolChat("fix the build", c.rounds...))
			if !strings.Contains(out, "from "+c.want) || r.Rule == nil || r.Rule.Step != nil {
				t.Fatalf("%s %+v", out, r.Rule)
			}
		})
	}
}
