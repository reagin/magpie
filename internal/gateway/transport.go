package gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/gateway/media/imagegen"
	"github.com/yetone/magpie/internal/provider"
)

// serverTransport is the server as a media adapter's transport.
type serverTransport struct{ s *Server }

func (t serverTransport) Send(ctx context.Context, p provider.Provider, method, url, contentType string, body []byte, sign bool, extra http.Header) ([]byte, int, error) {
	return t.s.sendWith(ctx, p, method, url, contentType, body, sign, extra)
}

func (t serverTransport) FetchPicture(ctx context.Context, url string) ([]byte, string, error) {
	return t.s.fetchPicture(ctx, url)
}

func (t serverTransport) Fetch(ctx context.Context, p provider.Provider, url string, limit int64) ([]byte, error) {
	return fetchVendorFile(ctx, p, url, limit)
}

func (t serverTransport) Client() *http.Client { return t.s.client }

func (t serverTransport) Each(ctx context.Context, n int, ask func(context.Context) (imagegen.Drawn, int, error)) (imagegen.Drawn, int, error) {
	return t.s.eachDrawing(ctx, n, ask)
}

func (t serverTransport) WithWait(ctx context.Context, wait *time.Duration) context.Context {
	return withWaitSink(ctx, wait)
}

func (t serverTransport) StatusOf(said string) int { return saidStatus(said) }

// media is the server as the media adapters' transport.
func (s *Server) media() serverTransport { return serverTransport{s} }

// fetchVendorFile is the file at url, a URL a vendor's answer gave: fetched
// as one a caller names is, from a public address or the vendor's own host
// (vendorClient), through p's proxy, at most limit bytes.
func fetchVendorFile(ctx context.Context, p provider.Provider, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(p.Via(ctx), http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := vendorClient(p).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("%d %s", res.StatusCode, http.StatusText(res.StatusCode))
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("it is over %d MB", limit>>20)
	}
	return b, nil
}
