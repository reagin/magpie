package fastjson

import (
	"bytes"
	"math/rand/v2"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestBodySampleChoosesRareByteAndReusesSubslice(t *testing.T) {
	for i := range samples {
		samples[i].Store(nil)
	}
	body := []byte(strings.Repeat(`{"text":"vivid evolving vv",`, 4000) + `"advisor_x"`)
	const needle = `"advisor_`
	if got := needle[rarestIn(body, needle)]; got != '_' {
		t.Fatalf("sample chose %q, want '_'", got)
	}
	if sampleOf(body) != sampleOf(body[1200:]) || sampleOf(body) == sampleOf(bytes.Clone(body)) {
		t.Fatal("sample reuse should be limited to subslices of the same body")
	}
	runtime.KeepAlive(body)
}

func TestBodyIndexMatchesBytesIndex(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	re := regexp.MustCompile(`"a\s*:\s*_`)
	alphabet := []byte("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/=\\")
	for round := range 100 {
		body := make([]byte, (64<<10)+r.IntN(64<<10))
		for i := range body {
			body[i] = alphabet[r.IntN(len(alphabet))]
		}
		insert := len(body) / 2
		copy(body[insert:], `"\"_x "a`+"\f:\t_")
		for repeat := range 2 {
			for _, needle := range []string{`"tools"`, `"a`, `a"`, `\"_x`, `_x`, `a=_`, string(body[insert-3 : insert+3]), "", "Q", `"role"`} {
				if got, want := BodyIndex(body, needle), bytes.Index(body, []byte(needle)); got != want {
					t.Fatalf("round %d: BodyIndex(%q) = %d, want %d", round, needle, got, want)
				}
			}
			if got, want := BodyHasValue(body, `"a`, "_"), re.Match(body); got != want {
				t.Fatalf("round %d: BodyHasValue = %t, want %t", round, got, want)
			}
			if repeat == 0 {
				// The address is unchanged, while the original sample can now be stale.
				copy(body, bytes.Repeat([]byte("aaa__v"), len(body)/6+1))
			}
		}
	}
}

func TestMayEscapeASCII(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  bool
	}{
		{`{"text":"plain"}`, false},
		{`{"text":"\u4f60\u597d\uff0c\ud83d\ude00\u001b"}`, false},
		{`{"type":"\u0069mage"}`, true},
		{`{"type":"tool\u005Fuse"}`, true},
		{`{"text":"C:\\u0041"}`, true},
		{`{"text":"\u00`, true},
		{`{"text":"\u007f"}`, true},
	} {
		if got := MayEscapeASCII([]byte(tc.input)); got != tc.want {
			t.Errorf("MayEscapeASCII(%s) = %t, want %t", tc.input, got, tc.want)
		}
	}
}
