package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/magpie/internal/gateway/gwmw"
	"github.com/yetone/magpie/internal/privacy/masking"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// echoing is a vendor that keeps what it was sent and says the last
// message back.
type echoing struct {
	mu   sync.Mutex
	sent []string
}

func (e *echoing) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	e.mu.Lock()
	e.sent = append(e.sent, string(b))
	e.mu.Unlock()
	var req struct {
		Messages []struct{ Content string } `json:"messages"`
	}
	json.Unmarshal(b, &req)
	said := ""
	if n := len(req.Messages); n > 0 {
		said = req.Messages[n-1].Content
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"id": "x", "choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": "you said " + said}, "finish_reason": "stop"}}})
}

func (e *echoing) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.sent)
}

func (e *echoing) last() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sent[len(e.sent)-1]
}

// panicky is a masker that fails, on each way the gateway asks it to
// mask (a Teller is asked through JSONHits and TextHits, a ContextTeller
// through JSONHitsContext and TextHitsContext, which masking.Masker has).
type panicky struct{ masking.Masker }

func (panicky) JSONHitsContext(context.Context, []byte) ([]byte, []gwmw.Hit) { panic("masker broke") }
func (panicky) TextHitsContext(context.Context, string) (string, []gwmw.Hit) { panic("masker broke") }

func (panicky) JSON([]byte) ([]byte, int)            { panic("masker broke") }
func (panicky) JSONHits([]byte) ([]byte, []gwmw.Hit) { panic("masker broke") }
func (panicky) Text(string) (string, int)            { panic("masker broke") }
func (panicky) TextHits(string) (string, []gwmw.Hit) { panic("masker broke") }

// The same for a web search's query, which goes to a search service, not
// a model: off with masking asked for, the search MCP's query isn't sent.
func TestMaskedQueryFailsClosed(t *testing.T) {
	fresh(t)
	if err := settings.Save(settings.Settings{Redact: true}); err != nil {
		t.Fatal(err)
	}
	const secret = "sk-proj-abcdEFGH1234ijklMNOP5678qrst"
	if q, err := maskedQuery(context.Background(), "find "+secret, nil); err != nil || strings.Contains(q, secret) {
		t.Fatalf("on: %q %v", q, err)
	}
	withoutMasker(t)
	if q, err := maskedQuery(context.Background(), "find "+secret, nil); err == nil {
		t.Fatalf("off: sent %q", q)
	}
	// one the user set to go unmasked keeps it, plugin or not
	p := &provider.Provider{ID: "local", Unredacted: true, Chat: "http://127.0.0.1:1/v1"}
	if q, err := maskedQuery(context.Background(), "find "+secret, p); err != nil || q != "find "+secret {
		t.Fatalf("off, to a provider set unmasked: %q %v", q, err)
	}
}
