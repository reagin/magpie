package wire

import (
	"bytes"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway/fastjson"
)

func TestWithDisplayRewritesThinkingOnly(t *testing.T) {
	for _, padding := range []string{"", strings.Repeat("x", fastjson.MemoMin)} {
		prefix := ` {"model":"glm-5", "messages":[{"role":"user","content":"<file> \u00e9 ` + padding + `"}], "thinking" : `
		suffix := " ,\n\"stream\": true } \t"
		for _, tc := range []struct {
			raw, want string
			all       bool
		}{
			{`{"type":"adaptive","display":"omitted","budget_tokens":12345678901234567}`, `{"budget_tokens":12345678901234567,"type":"adaptive"}`, true},
			{`{"type":"adaptive","display":"highlights"}`, `{"display":"summarized","type":"adaptive"}`, false},
			{`{"type":"adaptive","display":"updates"}`, `{"type":"adaptive"}`, false},
			{`{"type":"adaptive", "display":"omitted"}`, `{"type":"adaptive", "display":"omitted"}`, false},
			{`{"type":"adaptive", "budget_tokens":1}`, `{"type":"adaptive", "budget_tokens":1}`, true},
			{`null`, `null`, true},
			{`[]`, `[]`, true},
		} {
			body := []byte(prefix + tc.raw + suffix)
			got := WithDisplay(body, tc.all)
			if !bytes.Equal(got, []byte(prefix+tc.want+suffix)) {
				t.Errorf("thinking %s, padding %d: got %.100s ... %.100s", tc.raw, len(padding), got, got[max(0, len(got)-100):])
			}
			if tc.raw == tc.want && &got[0] != &body[0] {
				t.Errorf("thinking %s was copied", tc.raw)
			}
		}
	}
}

func TestWithDisplayDuplicateThinkingUsesLastValue(t *testing.T) {
	const want = ` {"thinking":{"type":"adaptive"},"model":"glm-5","th\u0069nking":{"type":"adaptive"}} `
	for _, last := range []string{`{"type":"adaptive","display":"omitted"}`, `{"type":"adaptive"}`} {
		body := []byte(` {"thinking":{"display":"x"},"model":"glm-5","th\u0069nking":` + last + `} `)
		if got := WithDisplay(body, true); string(got) != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	}
}

func TestWithDisplayInvalidEnvelope(t *testing.T) {
	for _, raw := range []string{`{"thinking":{"display":"omitted"},}`, `{"thinking":{"display":"omitted"}} {}`, `[]`} {
		body := []byte(raw)
		if got := WithDisplay(body, true); &got[0] != &body[0] || !bytes.Equal(got, []byte(raw)) {
			t.Errorf("input %s: got %s", raw, got)
		}
	}
}
