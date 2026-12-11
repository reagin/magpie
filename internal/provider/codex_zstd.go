package provider

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/yetone/magpie/internal/provider/codex"
)

// Codex's own client sends a ChatGPT account's turns to the backend
// zstd-compressed, and nothing else: read in openai/codex at a9b08151,
// codex-rs/core/src/client.rs responses_request_compression (the
// enable_request_compression feature, on by default in
// codex-rs/features/src/lib.rs, a ChatGPT sign-in, the OpenAI provider)
// and codex-rs/http-client/src/request.rs, which compresses the body at
// level 3 and sets Content-Encoding: zstd. Only POST /responses is: an API
// key, another provider, /responses/compact and /models go plain.
//
// ylorn (X, v0.1.1202): a text-only gpt-6-luna turn of 1100224 bytes sent
// plain was answered 503, the same turn zstd-compressed (259 bytes) 200,
// and through magpie, which decoded Codex's zstd and sent the backend
// plain JSON, 503 again.

// CodexCompressed sends req's body, body, zstd-compressed as Codex's own
// client sends it, when req is a turn to the ChatGPT backend
// (CodexBase/responses), and as it is otherwise. It is called once the
// body is final and signed, and returns the bytes that go on the wire. The
// body is still the plain body everywhere magpie keeps or shows it.
func CodexCompressed(req *http.Request, body []byte) int {
	if req.Method != http.MethodPost || codex.ZstdOff.Load() || !codexTurnURL(req.URL) {
		return len(body)
	}
	if enc := req.Header.Get("Content-Encoding"); enc != "" && !strings.EqualFold(enc, "identity") {
		return len(body) // already encoded: as Codex, never twice
	}
	z := codex.Zstd.EncodeAll(body, make([]byte, 0, len(body)/8+64))
	SetBody(req, z)
	req.Header.Del("Content-Length")
	req.Header.Set("Content-Encoding", "zstd")
	return len(z)
}

// codexTurnURL is CodexBase's /responses, where Codex sends a turn.
func codexTurnURL(u *url.URL) bool {
	base, err := url.Parse(CodexBase)
	return err == nil && u != nil && strings.EqualFold(u.Host, base.Host) && u.Path == base.Path+"/responses"
}

// CodexTurnURL says whether u is CodexBase's /responses, where Codex sends
// a turn.
func CodexTurnURL(u *url.URL) bool { return codexTurnURL(u) }
