package gateway

import (
	"context"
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
