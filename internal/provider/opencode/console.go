package opencode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ConsoleEvery is how long a Console answer is kept (OpenCode's
// pollInterval).
const ConsoleEvery = 5 * time.Minute

// ConsoleWait bounds one Console request (fetchConfig's timeout).
const ConsoleWait = 5 * time.Second

// ConsoleGo sends a Console request through Go's client.
func ConsoleGo(ctx context.Context, method, url string, h map[string]string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, bytesReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range h {
		req.Header.Set(k, v)
	}
	return http.DefaultClient.Do(req)
}

type ConsoleEntry struct {
	Key     string            // sha256 of the key alone, whatever the org
	Headers map[string]string // what the Console's opencode provider names, nil for none
	At      time.Time         // when it was last asked, zero before it is
	Asking  bool
	Ready   chan struct{} // closed once the first ask is answered
}

var ConsoleKeys struct {
	sync.Mutex
	M map[string]*ConsoleEntry // ConsoleID of the key and org → its answer
}

func ConsoleClear() {
	ConsoleKeys.Lock()
	ConsoleKeys.M = nil
	ConsoleKeys.Unlock()
}

// ConsoleForget drops what the Console gave key, with any org: an
// account's token once a refresh or sign-out replaced it.
func ConsoleForget(key string) {
	if key == "" {
		return
	}
	k := ConsoleKeyID(key)
	ConsoleKeys.Lock()
	defer ConsoleKeys.Unlock()
	for id, e := range ConsoleKeys.M {
		if e.Key == k {
			delete(ConsoleKeys.M, id)
		}
	}
}

// SentKey is the user's key req is signed with, "" for none or
// OpenCode's public one.
func SentKey(req *http.Request) string {
	k, _ := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	if k == "" {
		k = req.Header.Get("x-api-key")
	}
	if k = strings.TrimSpace(k); k == OpenCodeAnonymousKey {
		return ""
	}
	return k
}

// ConsoleStrip takes off h the headers the Console gave key, for
// a request asked again signed out.
func ConsoleStrip(h http.Header, key string) {
	if key == "" {
		return
	}
	// with any org: an account's token is asked with its org
	kid := ConsoleKeyID(key)
	var names []string
	ConsoleKeys.Lock()
	for _, e := range ConsoleKeys.M {
		if e.Key == kid {
			for k := range e.Headers {
				names = append(names, k)
			}
		}
	}
	ConsoleKeys.Unlock()
	for _, k := range names {
		h.Del(k)
	}
}

func ConsoleKeyID(key string) string {
	s := sha256.Sum256([]byte(key))
	return hex.EncodeToString(s[:])
}

func ConsoleID(key, org string) string {
	s := sha256.Sum256([]byte(key + "\x00" + org))
	return hex.EncodeToString(s[:])
}

// ConsoleHeader says the Console's header k: v is one to send: an
// x- name of token characters, not one OpenCode itself sets per request
// (OpenCodeClient's), and a short value of printable characters.
func ConsoleHeader(k, v string) bool {
	if !strings.HasPrefix(k, "x-") || len(k) > 64 || v == "" || len(v) > 256 {
		return false
	}
	switch k {
	case "x-opencode-client", "x-opencode-project", "x-opencode-session", "x-opencode-session-id",
		"x-session-affinity", "x-session-id", "x-opencode-parent-session-id", "x-parent-session-id", "x-api-key":
		return false
	}
	for _, c := range k {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	for _, c := range v {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}
