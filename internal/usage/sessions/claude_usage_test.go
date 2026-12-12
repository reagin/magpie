package sessions

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/usage/sessions/store"
)

// These fixtures contain only invented identities, usage and tool names.
func claudeUsageLine(at time.Time, id, request, model string, tokens store.Tokens, content string, fast bool) []byte {
	if content == "" {
		content = `[]`
	}
	message := fmt.Sprintf(`"model":%q,"id":%q`, model, id)
	if !fast {
		message = fmt.Sprintf(`"id":%q,"model":%q`, id, model)
	}
	return []byte(fmt.Sprintf(`{"type":"assistant","timestamp":%q,"requestId":%q,"message":{%s,"role":"assistant","content":%s,"usage":{"input_tokens":%d,"output_tokens":%d,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d}}}`,
		at.Format(time.RFC3339Nano), request, message, content, tokens.Input, tokens.Output, tokens.CacheRead, tokens.CacheWrite))
}

func claudeUsageReplies(s *store.State) int {
	n := 0
	for _, d := range s.Days.All() {
		n += d.Replies
	}
	return n
}

func TestClaudeUsageNonAdjacentReplay(t *testing.T) {
	for _, fast := range []bool{false, true} {
		t.Run(fmt.Sprint("fast=", fast), func(t *testing.T) {
			s := &store.State{}
			at := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
			a, b := store.Tokens{Input: 10, Output: 2, CacheRead: 30, CacheWrite: 4, CacheWrite1h: 0}, store.Tokens{Input: 20, Output: 4, CacheRead: 60, CacheWrite: 8, CacheWrite1h: 0}
			claudeLine(s, claudeUsageLine(at, "a", "req-a", "m", a, "", fast), true)
			claudeLine(s, claudeUsageLine(at.Add(time.Second), "b", "req-b", "m", b, "", fast), true)
			claudeLine(s, claudeUsageLine(at.Add(48*time.Hour), "a", "req-a", "m", a, "", fast), true)
			want := a
			want.Add(b)
			if s.Models.Of("m") != want || claudeUsageReplies(s) != 2 {
				t.Fatalf("tokens=%+v replies=%d, want %+v / 2", s.Models, claudeUsageReplies(s), want)
			}
			if s.Days.Of(store.DateOf(at)).Models.Of("m") != want {
				t.Fatal("replay moved the original contribution to its observation date")
			}
		})
	}
}

func TestClaudeUsageRevisionAndTools(t *testing.T) {
	for _, fast := range []bool{false, true} {
		t.Run(fmt.Sprint("fast=", fast), func(t *testing.T) {
			s := &store.State{}
			at := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
			old, updated := store.Tokens{Input: 10, Output: 1, CacheRead: 30, CacheWrite: 4, CacheWrite1h: 0}, store.Tokens{Input: 10, Output: 7, CacheRead: 30, CacheWrite: 4, CacheWrite1h: 0}
			tool := `[{"type":"tool_use","id":"tool-1","name":"Read","input":{"requestId":"not-the-response"}}]`
			newTool := `[{"type":"tool_use","id":"tool-2","name":"Skill","input":{"skill":"review"}}]`
			line := func(d time.Duration, model string, tok store.Tokens, tools string) []byte {
				return claudeUsageLine(at.Add(d), "a", "req-a", model, tok, tools, fast)
			}
			claudeLine(s, line(0, "m", old, tool), true)
			claudeLine(s, line(time.Second, "m", updated, newTool), true)
			claudeLine(s, line(2*time.Second, "m", old, tool), true)
			claudeLine(s, line(time.Millisecond, "m", store.Tokens{Input: 10, Output: 99, CacheRead: 30, CacheWrite: 4, CacheWrite1h: 0}, tool), true)
			if s.Models.Of("m") != updated || claudeUsageReplies(s) != 1 {
				t.Fatalf("old replay undid newer usage: %+v", s)
			}
			d := s.Days.Of(store.DateOf(at))
			if d.Tools.Of("Read") != 1 || d.Tools.Of("Skill") != 1 || d.Skills.Of("review") != 1 {
				t.Fatalf("tools=%v skills=%v", d.Tools, d.Skills)
			}
			// A genuinely newer correction can reduce tokens and change model.
			correction := store.Tokens{Input: 8, Output: 5, CacheRead: 20, CacheWrite: 0, CacheWrite1h: 0}
			claudeLine(s, line(48*time.Hour, "m2", correction, ""), true)
			if !s.Models.Of("m").Zero() || s.Models.Of("m2") != correction || d.Replies != 1 {
				t.Fatalf("correction failed: %+v", s)
			}
			if !d.Models.Of("m").Zero() || s.Days.Of(store.DateOf(at.Add(48*time.Hour))).Models.Of("m2") != correction {
				t.Fatal("correction did not replace both date/model buckets")
			}
			claudeLine(s, line(49*time.Hour, "m", updated, newTool), true)
			if s.Models.Of("m2") != correction || !s.Models.Of("m").Zero() {
				t.Fatal("known old snapshot with new observation time replaced correction")
			}
		})
	}
}

func TestClaudeUsageIdentity(t *testing.T) {
	at := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	tok := store.Tokens{Input: 3, Output: 4, CacheRead: 5, CacheWrite: 6, CacheWrite1h: 0}
	cases := []struct {
		name       string
		identities [][2]string
		calls      int
	}{
		{"missing request upgrade", [][2]string{{"a", ""}, {"a", "r1"}, {"a", ""}}, 1},
		{"request conflict", [][2]string{{"a", "r1"}, {"a", "r2"}, {"a", "r1"}}, 2},
		{"ambiguous missing request", [][2]string{{"a", "r1"}, {"a", "r2"}, {"a", ""}}, 3},
		{"request only", [][2]string{{"", "r1"}, {"", "r1"}}, 1},
		{"no identity", [][2]string{{"", ""}, {"", ""}}, 2},
		{"different message same request", [][2]string{{"a", "r1"}, {"b", "r1"}}, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &store.State{}
			st := &store.CallFile{Agent: "claude"}
			for i, identity := range tc.identities {
				b := claudeUsageLine(at.Add(time.Duration(i)*time.Second), identity[0], identity[1], "m", tok, "", true)
				claudeLine(s, b, true)
				claudeCallLine(st, b)
			}
			want := store.Tokens{}
			for range tc.calls {
				want.Add(tok)
			}
			if s.Models.Of("m") != want || claudeUsageReplies(s) != tc.calls || len(st.Calls) != tc.calls {
				t.Fatalf("tokens=%+v replies=%d calls=%d, want %+v / %d", s.Models, claudeUsageReplies(s), len(st.Calls), want, tc.calls)
			}
			if tc.name == "missing request upgrade" && st.Calls[0].RequestID != "r1" {
				t.Fatal("request upgrade was not retained in call")
			}
		})
	}
}

func TestClaudeUsageMissingToolIdentityAndSubagent(t *testing.T) {
	s := &store.State{}
	at := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	tok := store.Tokens{Input: 3, Output: 4, CacheRead: 5, CacheWrite: 6, CacheWrite1h: 0}
	content := `[{"type":"tool_use","name":"Read","input":{}}]`
	for i := range 2 {
		claudeLine(s, claudeUsageLine(at.Add(time.Duration(i)*time.Second), "a", "r", "m", tok, content, true), false)
	}
	if s.Models.Of("m") != tok || claudeUsageReplies(s) != 0 || s.Days.Of(store.DateOf(at)).Tools.Of("Read") != 2 {
		t.Fatalf("subagent/missing tool ID behavior changed: %+v", s)
	}
}

func TestClaudeToolRevisionRejectsReplayedName(t *testing.T) {
	s := &store.State{}
	at := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	for i, name := range []string{"Read", "Write", "Read"} {
		content := fmt.Sprintf(`[{"type":"tool_use","id":"tool-1","name":%q,"input":{}}]`, name)
		claudeLine(s, claudeUsageLine(at.Add(time.Duration(i)*time.Second), "a", "r", "m", store.Tokens{Input: 3}, content, true), true)
	}
	d := s.Days.Of(store.DateOf(at))
	if d.Tools.Of("Read") != 0 || d.Tools.Of("Write") != 1 {
		t.Fatalf("old tool snapshot undid newer name: %v", d.Tools)
	}
}

func TestClaudeCallReplayKeepsCompletionWithoutUUID(t *testing.T) {
	st := &store.CallFile{Agent: "claude"}
	at := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	tok := store.Tokens{Input: 3, Output: 4, CacheRead: 5, CacheWrite: 6, CacheWrite1h: 0}
	content := `[{"type":"text","text":"original block"}]`
	claudeCallLine(st, claudeUsageLine(at, "a", "ra", "m", tok, content, true))
	claudeCallLine(st, claudeUsageLine(at.Add(time.Second), "b", "rb", "m", tok, "", true))
	claudeCallLine(st, claudeUsageLine(at.Add(2*time.Second), "a", "ra", "m", tok, content, true))
	if len(st.Calls) != 2 || !st.Calls[0].Time.Equal(at) {
		t.Fatalf("replay changed call completion time: %+v", st.Calls)
	}
}

func TestClaudeRepeatedBlockRejectsZeroedHistoricalSnapshot(t *testing.T) {
	for _, fast := range []bool{false, true} {
		t.Run(fmt.Sprint("fast=", fast), func(t *testing.T) {
			s, calls := &store.State{}, &store.CallFile{Agent: "claude"}
			at := time.Date(2026, 9, 25, 3, 0, 0, 0, time.UTC)
			tokens := store.Tokens{Input: 69, Output: 31852, CacheRead: 185103, CacheWrite: 998, CacheWrite1h: 0}
			// Two blocks report the same whole-message usage. Historical
			// copies later retain both original timestamps but zero usage.
			for i, usage := range []store.Tokens{tokens, tokens, {}, {}} {
				b := claudeUsageLine(at.Add(time.Duration(i%2)*time.Second), "a", "r", "m", usage, "", fast)
				claudeLine(s, b, true)
				claudeCallLine(calls, b)
			}
			if s.Models.Of("m") != tokens || len(calls.Calls) != 1 || calls.Calls[0].Tokens != tokens {
				t.Fatalf("zeroed historical blocks removed original usage: summary=%v calls=%+v", s.Models, calls.Calls)
			}
		})
	}
}

func TestClaudeUsageResumeEquivalence(t *testing.T) {
	at := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	old, updated := store.Tokens{Input: 10, Output: 1, CacheRead: 30, CacheWrite: 4, CacheWrite1h: 0}, store.Tokens{Input: 10, Output: 7, CacheRead: 30, CacheWrite: 4, CacheWrite1h: 0}
	tool := `[{"type":"tool_use","id":"tool-1","name":"Read","input":{}}]`
	lines := [][]byte{
		claudeUsageLine(at, "a", "", "m", old, tool, true),
		claudeUsageLine(at.Add(time.Second), "b", "rb", "m", old, "", false),
		claudeUsageLine(at.Add(2*time.Second), "a", "ra", "m", updated, tool, true),
		claudeUsageLine(at.Add(48*time.Hour), "a", "ra", "m", old, tool, false),
		claudeUsageLine(at.Add(49*time.Hour), "a", "ra-other", "m", old, tool, true),
	}
	parse := func(split int) (*store.State, *store.CallFile) {
		s, st := &store.State{}, &store.CallFile{Agent: "claude"}
		for i, b := range lines {
			if i == split {
				s = s.Clone()
				st = st.Clone()
			}
			claudeLine(s, b, true)
			claudeCallLine(st, b)
		}
		return s, st
	}
	want, wantCalls := parse(-1)
	for split := range len(lines) {
		got, gotCalls := parse(split)
		if !reflect.DeepEqual(got.Models, want.Models) || !reflect.DeepEqual(got.Days, want.Days) || !reflect.DeepEqual(gotCalls.Calls, wantCalls.Calls) {
			t.Fatalf("split=%d differs from full parse", split)
		}
	}
	// Cloning must not mutate identities, revisions or tool maps of the source.
	s := &store.State{}
	claudeLine(s, lines[0], true)
	before := s.Clone()
	c := s.Clone()
	for _, b := range lines[1:] {
		claudeLine(c, b, true)
	}
	if !reflect.DeepEqual(before, s) {
		t.Fatal("continuing the clone modified its source state")
	}
}

func TestClaudeFastRequestIdentityMatchesFullReader(t *testing.T) {
	for _, raw := range []string{`"outer"`, `null`, `123`, `{}`, `true`} {
		var expected string
		for _, fast := range []bool{false, true} {
			s := &store.State{}
			line := claudeUsageLine(time.Now(), "msg", "placeholder", "m", store.Tokens{Input: 10}, `[{"type":"tool_use","id":"t","name":"Read","input":{"requestId":"nested"}}]`, fast)
			line = []byte(strings.Replace(string(line), `"requestId":"placeholder"`, `"requestId":`+raw, 1))
			claudeLine(s, line, true)
			for _, branches := range s.Claude.Messages {
				for _, m := range branches {
					if !fast {
						expected = m.Request
					} else if m.Request != expected {
						t.Fatalf("identity %s: got %q want %q", raw, m.Request, expected)
					}
				}
			}
		}
	}
}
