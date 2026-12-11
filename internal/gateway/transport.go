package gateway

import (
	"context"
	"net/http"

	"github.com/yetone/magpie/internal/gateway/media"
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

// media is the server as the media adapters' transport.
func (s *Server) media() media.Transport { return serverTransport{s} }
