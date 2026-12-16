package gateway

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"

	"github.com/yetone/magpie/internal/provider"

	"github.com/yetone/magpie/internal/gateway/gwtest"
)

func BenchmarkLargeRequest(b *testing.B) {
	for _, tc := range []struct {
		name, path, model string
		proto             provider.Protocol
		reply             string
	}{
		{"anthropic", "/v1/messages", "fake/m1", provider.Anthropic, `{"id":"msg_1","type":"message","role":"assistant","model":"m1","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":7,"output_tokens":1}}`},
		{"anthropic-group", "/v1/messages", "group/g", provider.Anthropic, `{"id":"msg_1","type":"message","role":"assistant","model":"m1","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":7,"output_tokens":1}}`},
		{"chat", "/v1/chat/completions", "fake/m1", provider.Chat, `{"id":"c1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":1}}`},
		{"responses", "/v1/responses", "fake/m1", provider.Responses, `{"id":"r1","object":"response","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":7,"output_tokens":1}}`},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.Setenv("XDG_CONFIG_HOME", b.TempDir())
			b.Setenv("XDG_CACHE_HOME", b.TempDir())
			f := &fake{ctype: "application/json", reply: tc.reply}
			up := httptest.NewServer(f)
			defer up.Close()
			p := provider.Provider{ID: "fake", Name: "Fake", Key: "k", Models: []string{"m1"}}
			switch tc.proto {
			case provider.Chat:
				p.Chat = up.URL + "/v1"
			case provider.Responses:
				p.Responses = up.URL + "/v1"
			case provider.Anthropic:
				p.Anthropic = up.URL
			}
			if err := provider.Save(p); err != nil {
				b.Fatal(err)
			}
			if err := provider.SaveGroup(provider.Group{ID: "g", Name: "G", Members: []string{"fake/m1"}, Routing: provider.Ordered}); err != nil {
				b.Fatal(err)
			}
			body := gwtest.LargeConversation(tc.proto, tc.model, 300_000)
			s := serverOf(b)
			b.SetBytes(int64(len(body)))
			b.ResetTimer()
			for range b.N {
				// a served request's context ends with it, as a server's
				// does: one that never ends isn't held (fastjson.Hold), and
				// every reader of it decodes it again
				ctx, done := context.WithCancel(context.Background())
				rec := httptest.NewRecorder()
				s.Handler().ServeHTTP(rec, httptest.NewRequest("POST", tc.path, bytes.NewReader(body)).WithContext(ctx))
				done()
				if rec.Code != 200 || f.calls == 0 {
					b.Fatalf("%d %s", rec.Code, rec.Body.String())
				}
			}
		})
	}
}
