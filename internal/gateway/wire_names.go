package gateway

import (
	"context"
	"net/http"
	"sync"

	"github.com/yetone/magpie/internal/settings"
)

// wiresKey carries the upstream names in force on a request's context: read
// once where the request comes in rather than once per place a name is
// looked up, since settings.Load reads and parses the whole file every call
// and one chat request looks names up in several places — the id a try went
// out under, the body the vendor is sent, the token count asked of it. The
// names of one request are then one set, the way the ledger reads them once
// for a whole report.
type wiresKey struct{}

// withWires carries the names in force on r's context, read at most once and
// only where something asks for one: a request refused before any name is
// looked up pays for nothing.
func withWires(r *http.Request) *http.Request {
	load := sync.OnceValue(func() map[string]string { return settings.Shared().Wires() })
	return r.WithContext(context.WithValue(r.Context(), wiresKey{}, load))
}

// wiresOf is the names in force for ctx: the ones withWires read, or the
// ones in force now for a request magpie made for itself and never carried
// them on.
func wiresOf(ctx context.Context) map[string]string {
	if load, ok := ctx.Value(wiresKey{}).(func() map[string]string); ok {
		return load()
	}
	return settings.Shared().Wires()
}
