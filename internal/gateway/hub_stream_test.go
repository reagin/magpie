package gateway

import (
	"bufio"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
)

// hubEvents reads a stream's data lines, one message each.
func hubEvents(t *testing.T, res *http.Response) <-chan mcpserver.Message {
	t.Helper()
	out := make(chan mcpserver.Message, 8)
	go func() {
		defer close(out)
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				var m mcpserver.Message
				json.Unmarshal([]byte(d), &m)
				out <- m
			}
		}
	}()
	return out
}

func nextEvent(t *testing.T, ev <-chan mcpserver.Message, what string) mcpserver.Message {
	t.Helper()
	select {
	case m, ok := <-ev:
		if !ok {
			t.Fatalf("the stream ended before %s", what)
		}
		return m
	case <-time.After(10 * time.Second):
		t.Fatalf("no %s in 10s", what)
	}
	return mcpserver.Message{}
}

func hubPostTo(t *testing.T, url, body, accept, ua string) *http.Response {
	t.Helper()
	r, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", accept)
	r.Header.Set("User-Agent", ua)
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

const bothAccept = "application/json, text/event-stream"
