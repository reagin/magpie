package gateway

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/media/imagegen"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// send posts to the vendor and reads its answer; a failure's code is the
// vendor's, with its own message.
func (s *Server) send(ctx context.Context, p provider.Provider, url, contentType string, body []byte, sign bool) ([]byte, int, error) {
	return s.sendAs(ctx, p, http.MethodPost, url, contentType, body, sign)
}

// sendAs is send with the method: a video's progress is asked with a GET.
func (s *Server) sendAs(ctx context.Context, p provider.Provider, method, url, contentType string, body []byte, sign bool) ([]byte, int, error) {
	return s.sendWith(ctx, p, method, url, contentType, body, sign, nil)
}

// sendWith is sendAs with headers of the vendor's own besides.
func (s *Server) sendWith(ctx context.Context, p provider.Provider, method, url, contentType string, body []byte, sign bool, extra http.Header) ([]byte, int, error) {
	ctx = s.metered(p.Via(ctx), p, "") // counted against its MaxRPM (rpm.go)
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return nil, 500, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	// magpie's, or the agent's own where the provider passes it on (#1851)
	stampUA(ctx, p, req.Header)
	if p.IsRemoteMagpie() {
		req.Header.Set("User-Agent", "magpie/"+Version)
		passOnCaller(ctx, req)
		passOnUA(req, callerUA(ctx))
		if err := passOnHold(ctx, req, p); err != nil {
			return nil, http.StatusForbidden, err
		}
	}
	if sign {
		if err := p.Sign(ctx, req, provider.Chat, body); err != nil {
			return nil, 502, err
		}
		if imagegen.DrawsCodex(p) {
			// the images API answers in JSON, not the stream Codex's
			// signing asks of its Responses; the id is Codex CLI's own
			req.Header.Set("Accept", "application/json")
			req.Header.Set("x-codex-imagegen-request-id", newUUID())
			req.Header.Set("x-codex-image-turn-id", newUUID())
		}
	} else {
		// Google's API keys go in their own header
		req.Header.Set("x-goog-api-key", p.Key)
		for k, v := range p.SentHeaders(ctx) {
			catalog.PutUserHeader(req.Header, k, v)
		}
	}
	for k, v := range extra {
		req.Header[k] = v
	}
	asked := time.Now()
	res, err := p.Do(s.client, req) // a plugin's through the plugin
	if err != nil {
		if ctx.Err() != nil {
			return nil, 504, fmt.Errorf("%s didn't answer in %s", p.Name, imagegen.GivenTo(ctx, asked))
		}
		return nil, 502, err
	}
	defer res.Body.Close()
	heardReply(ctx, p, res)
	if imagegen.DrawsCodex(p) {
		// the image window a ChatGPT account's reply tells, a 200's too,
		// for its card and a refusal's rest (#6412)
		heardCodexImage(p, res.Header)
	}
	answered := time.Since(asked)
	rb := &tracked{r: res.Body, last: time.Now()}
	b, err := io.ReadAll(io.LimitReader(rb, 256<<20))
	if err != nil {
		if ctx.Err() != nil {
			// not a bare "context deadline exceeded" (#1576): the vendor
			// began answering, and its answer is what ran out of time
			return nil, 504, fmt.Errorf("%s began answering after %s (%d %s) but hadn't sent all of its answer in %s: %s", p.Name, answered.Round(time.Second), res.StatusCode, http.StatusText(res.StatusCode), imagegen.GivenTo(ctx, asked), stalledAt(b, time.Since(rb.last)))
		}
		return nil, 502, err
	}
	if res.StatusCode >= 300 {
		heardWait(ctx, res.Header)
		hint := ""
		if imagegen.DrawsCodex(p) && res.StatusCode == http.StatusForbidden {
			hint = fmt.Sprintf(" — ChatGPT turned %s's images away: its plan or workspace may not draw, or not with this model (Codex CLI draws with %s)", p.Name, codexDrawer)
		}
		return b, res.StatusCode, fmt.Errorf("%s: %d %s%s%s", provider.HostOf(url), res.StatusCode, http.StatusText(res.StatusCode), errorSaid(b), hint)
	}
	return b, res.StatusCode, nil
}

// tracked is a body that notes when its last bytes came.
type tracked struct {
	r    io.Reader
	last time.Time
}

func (t *tracked) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n > 0 {
		t.last = time.Now()
	}
	return n, err
}

// stalledAt says where an answer that didn't finish stopped (#1576): how
// much had come, how long nothing more had, and whether the image was
// coming as a link (so the answer itself stuck, after its start) or as
// b64_json (so it was the image's own bytes that came too slowly). A relay
// may answer one size with either, so the two point at different fixes.
func stalledAt(got []byte, quiet time.Duration) string {
	where := fmt.Sprintf("%s had come, and nothing more for the last %s", sizeOf(len(got)), quiet.Round(time.Second))
	switch {
	case fastjson.BodyHas(got, `"b64_json"`):
		return "it was sending the image itself as b64_json; " + where
	case fastjson.BodyHas(got, `"url"`):
		return "it was answering with the image's url, not the image; " + where
	}
	return "what came doesn't yet say whether the image was coming as a url or as b64_json; " + where
}

// sizeOf is n bytes for a reader: 386 B, 12.4 KB, 3.0 MB.
func sizeOf(n int) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d B", n)
	case n < 1000*1000:
		return fmt.Sprintf("%.1f KB", float64(n)/1000)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/1000/1000)
}

// errorSaid is what an HTTP error's body said, for after its status: the
// vendor's message, a web page by its title, or, for an empty body, that
// it was refused with no details.
func errorSaid(b []byte) string {
	if said, ok := provider.Unsaid(b); ok {
		return ": " + said
	}
	return imagegen.VendorSaid(imagegen.VendorMessage(b))
}
