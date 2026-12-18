package mcpserver

import (
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/mcp/mcpauth"
)

// Hop are the headers a relay doesn't pass on.
var Hop = map[string]bool{
	"Authorization": true, "Host": true, "Connection": true, "Keep-Alive": true,
	"Proxy-Authorization": true, "Proxy-Connection": true, "Te": true, "Trailer": true,
	"Transfer-Encoding": true, "Upgrade": true, "Content-Length": true, "Accept-Encoding": true,
}

// Refused answers an agent whose request magpie has no token for. It is
// not a 401, which would set the agent signing in itself.
func Refused(w http.ResponseWriter, name string, err error) {
	status := http.StatusBadGateway
	msg := err.Error()
	if errors.Is(err, mcpauth.ErrExpired) || errors.Is(err, mcpauth.ErrNotSignedIn) {
		msg = "magpie's sign-in to the MCP server " + name + " has run out: sign in to it again in magpie's Library"
	}
	// a renewal the server rate-limited: the agent is told how long to
	// wait, and that the sign-in stands (#7451)
	var rl *mcpauth.RateLimitError
	if errors.As(err, &rl) {
		status = http.StatusTooManyRequests
		w.Header().Set("Retry-After", strconv.Itoa(int(rl.Wait()/time.Second)))
		msg = "the MCP server " + name + ": " + msg
	}
	var unavailable *mcpauth.RenewalUnavailableError
	if errors.As(err, &unavailable) {
		status = http.StatusServiceUnavailable
		w.Header().Set("Retry-After", strconv.Itoa(int(unavailable.Wait()/time.Second)))
		msg = "the MCP server " + name + ": " + msg
	}
	http.Error(w, msg, status)
}

// LoopbackHost: a Host header naming this computer, localhost or a loopback
// address, with or without a port.
func LoopbackHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// RelayedServer is a Library server as the relay (/mcp/<name>) reads it:
// where it is now, whether it is on, and the tools the user turned off.
type RelayedServer struct {
	URL      string
	HTTP     bool // streamable HTTP, the transport the relay speaks
	Off      bool
	Disabled []string
}

// Relayed is the Library's server called name, set by the Library
// (internal/mcp); nil, the relay has none.
var Relayed func(name string) (RelayedServer, bool)
