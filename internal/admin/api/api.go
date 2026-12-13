// Package api is the admin page's data API: the providers and their
// accounts and sign-ins, the plugins, gateway keys, routing groups, usage,
// masking and the settings the gateway runs by. Its handlers came from the
// desktop app's window, which spoke the same API under /api/; the admin
// page serves them under /admin/api/ to a signed-in session (internal/admin).
package api

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/mcp/mcpauth"
	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/provider"
)

// served is the gateway this process serves, for what the API reads of it
// (its lanes, its recent calls).
var served atomic.Pointer[gateway.Server]

// Handler is the API, its routes under /api/, for the gateway s.
func Handler(s *gateway.Server) http.Handler {
	served.Store(s)
	mux := http.NewServeMux()
	providerRoutes(mux)
	providerGroupRoutes(mux)
	callerKeyRoutes(mux)
	usageRoutes(mux)
	contextRoutesAPI(mux)
	archiveRoutes(mux)
	maskingRoutes(mux)
	privacyModelRoutes(mux)
	proxyRoutes(mux)
	modelPriceRoutes(mux)
	settingsRoutes(mux)
	mcpRoutes(mux)
	return mux
}

// fail answers a request that couldn't be done, 400, with the error and,
// for the ones the page explains, a code and what it needs to say so.
func fail(rw http.ResponseWriter, err error) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(http.StatusBadRequest)
	out := map[string]string{"error": err.Error()}
	var why *netproxy.Why
	if errors.As(err, &why) {
		out["code"], out["why"], out["addr"], out["was"], out["now"] = "proxy_why", why.Why, why.Addr, why.Was, why.Now
		if why.Err != nil {
			out["detail"] = redactProxyErr(why.Err.Error())
		}
	}
	var unreachable *mcpauth.UnreachableError
	if errors.As(err, &unreachable) {
		out["code"], out["host"], out["proxy"] = "unreachable", unreachable.Host, unreachable.Proxy
		out["detail"] = redactProxyErr(unreachable.Err.Error())
		out["error"] = redactProxyErr(out["error"])
	}
	var share *provider.ShareError
	if errors.As(err, &share) {
		out["code"], out["share"] = "share", share.Why
		out["format"], out["models"] = strconv.Itoa(share.Format), strings.Join(share.Models, ", ")
	}
	writeJSON(rw, out)
}

// signInOpened is a sign-in as it starts. The page opens its link in the
// admin's own browser: the server has none to open it in.
type signInOpened struct {
	provider.SignInState
	LinkOnly bool `json:"linkOnly,omitempty"`
}

func openSignIn(st provider.SignInState) signInOpened {
	return signInOpened{SignInState: st, LinkOnly: true}
}

func writeJSON(rw http.ResponseWriter, v any) {
	rw.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(rw).Encode(v)
}

func tilde(p string) string {
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, home) {
		return "~" + p[len(home):]
	}
	return p
}

// keptMarshaled counts the states and lists kept marshaled, for a test.
var keptMarshaled atomic.Int64

// encodedSum is the hash of v as json.Marshal writes it, with a newline
// after it, found without a copy of those bytes: each poll of the Agents
// and Providers pages marshaled what it keeps, the same as it was nearly
// always, only to compare it, 38 MB of what twenty polls allocated.
func encodedSum(v any) ([32]byte, error) {
	h := sha256.New()
	if err := json.NewEncoder(h).Encode(v); err != nil {
		return [32]byte{}, err
	}
	return [32]byte(h.Sum(nil)), nil
}

// keptSum is encodedSum of what kept is the marshaled bytes of.
func keptSum(kept []byte) [32]byte {
	h := sha256.New()
	h.Write(kept)
	h.Write([]byte{'\n'})
	return [32]byte(h.Sum(nil))
}

// lineless writes what a json.Encoder writes without the newline Encode
// ends each value with: Encode writes a value and its newline at once.
type lineless struct{ w io.Writer }

func (l lineless) Write(b []byte) (int, error) {
	if n := len(b); n > 0 && b[n-1] == '\n' {
		_, err := l.w.Write(b[:n-1])
		return n, err
	}
	return l.w.Write(b)
}

// reseat runs a change to the providers. The desktop app moved the agents
// on its computer off what a change took away; the gateway has none, so
// nothing is moved.
func reseat(change func() error) ([]struct{}, error) { return nil, change() }
