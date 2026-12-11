package provider

import (
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/provider/opencode"
)

// Since 2.4.3 (commit 1564bd56ea, "perf(core): gzip request bodies sent to
// OpenCode endpoints", 2026-11-29) OpenCode sends every request body to
// its own gateway gzipped: the opencode and opencode-go providers, over
// https to opencode.ai or a name under it (packages/core/src/
// model-resolver.ts, gzipProviders and defaultEncoding), at zlib's
// default level, level 1 past 2 MiB (packages/ai/src/protocols/shared.ts,
// compressBody), with content-encoding gzip. 2.4.4 sent Zen's free tier
// nothing else on 2026-12-02 (testdata/opencode-2.4.4-chat.json). A plain
// body under a User-Agent of 2.4.3 or later is a request no OpenCode
// sends: CorrectRoad on X had one free request served, the next 429
// FreeUsageLimitError ("Free models work in OpenCode"), while OpenCode on
// the same computer was served.

// OpenCodeCompressed sends req's body, body, gzipped as OpenCode 2.4.3 and
// later send theirs, when req is a POST over https to OpenCode's gateway
// (OpenCodeURL), and as it is otherwise. It is called once the body is
// final and signed, and returns the bytes that go on the wire. The body
// is still the plain body everywhere magpie keeps or shows it; a request
// asked again from req (GetBody) is the gzipped one, with its header.
func OpenCodeCompressed(req *http.Request, body []byte) int {
	if req.Method != http.MethodPost || opencode.GzipOff.Load() || len(body) == 0 ||
		req.URL == nil || req.URL.Scheme != "https" || !opencode.Host(req.URL.Hostname()) {
		return len(body)
	}
	if enc := req.Header.Get("Content-Encoding"); enc != "" && !strings.EqualFold(enc, "identity") {
		return len(body) // already encoded: never twice
	}
	z, err := opencode.Gzip(body)
	if err != nil {
		return len(body) // as OpenCode, a failure sends it plain
	}
	SetBody(req, z)
	req.Header.Del("Content-Length")
	req.Header.Set("Content-Encoding", "gzip")
	return len(z)
}
