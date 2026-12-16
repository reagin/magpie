package plugin

import (
	"context"
	"log"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/settings"
)

// proxyOf is the proxy ctx names for the host: "" when it names none,
// "direct", or the proxy's URL (a SOCKS5 one bridged, as Bun can't use it).
func proxyOf(ctx context.Context) string { return forHost(netproxy.Choice(ctx)) }

// forHost is a proxy choice (netproxy.With's) as the host takes it.
func forHost(choice string) string {
	switch c := strings.TrimSpace(choice); c {
	case "", "direct":
		return c
	default:
		if u, err := netproxy.Parse(c); err == nil {
			return netproxy.ForBun(u.String())
		}
		if settings.IsProxyRef(c) {
			// a saved proxy that is gone: the request goes nowhere, not direct
			return netproxy.DeadProxy
		}
		return c
	}
}

// hostProxy is the proxy env gives a host: its *_PROXY, as netproxy.Env
// put them there from magpie's Settings or the system's.
func hostProxy(env []string) string {
	var b strings.Builder
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		switch strings.ToUpper(k) {
		case "HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "NO_PROXY":
			b.WriteString(e)
			b.WriteByte(0)
		}
	}
	return b.String()
}

// proxyLookEvery is how often get asks whether the proxy moved: the
// system's is read again at most every 15 seconds anyway (netproxy.System).
// A host started with none asks every 2 seconds, as netproxy reads the
// system's again then: at login the proxy app comes up after magpie
// (#1518), and the host's requests went direct until it was asked.
var (
	proxyLookEvery = 15 * time.Second
	proxyLookNone  = 2 * time.Second
)

// proxied is whether a hostProxy names a proxy at all.
func proxied(hp string) bool {
	for _, e := range strings.Split(hp, "\x00") {
		k, v, _ := strings.Cut(e, "=")
		if v != "" && !strings.EqualFold(k, "NO_PROXY") {
			return true
		}
	}
	return false
}

// proxyMoved is whether magpie's proxy is no longer the one h was started
// with (#1363): host.js reads it once, so a host started at login before
// the proxy app had set the system's went out with none for good. Grok's
// sign-in, renewed by its CLI through the host, then lapsed after every
// restart of the computer, and only a new host (moving the account back
// to the built-in and on to the plugin again) brought it back. A proxy
// changed in Settings never reached a running host either. Nor did the
// gateway's address (hostAddr): a port changed in Settings is the next
// host's. Called under hostMu.
func (h *host) proxyMoved() bool {
	every := proxyLookEvery
	if !proxied(h.proxy) {
		every = min(every, proxyLookNone)
	}
	if h.proxyAt.IsZero() || time.Since(h.proxyAt) < every {
		return false
	}
	h.proxyAt = time.Now()
	e := env()
	if p := hostProxy(e); p != h.proxy {
		log.Printf("plugin: the proxy moved, from %s to %s; a new host takes over",
			netLine(strings.Split(h.proxy, "\x00")), netLine(strings.Split(p, "\x00")))
		return true
	}
	if a := hostAddr(e); h.addr != "" && a != h.addr {
		log.Printf("plugin: the gateway moved, from %s to %s; a new host takes over", h.addr, a)
		return true
	}
	return false
}

// netLine is a host's network settings in env as a log line says them:
// its proxy, without the user and password (netproxy.Redact), NO_PROXY,
// and what tells Bun which roots to trust. A host's TLS or proxy failure
// ("unable to get issuer certificate" for a chain that verifies outside
// it, youyo.p_10001) is read beside it.
func netLine(env []string) string {
	keys := []string{"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "NO_PROXY",
		"NODE_EXTRA_CA_CERTS", "NODE_USE_SYSTEM_CA", "NODE_TLS_REJECT_UNAUTHORIZED", "SSL_CERT_FILE", "SSL_CERT_DIR"}
	got := map[string]string{}
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		k = strings.ToUpper(k)
		if slices.Contains(keys, k) {
			got[k] = v // exec takes the last
		}
	}
	var parts []string
	for _, k := range keys {
		v := strings.TrimSpace(got[k])
		if v == "" {
			continue
		}
		if strings.HasSuffix(k, "_PROXY") && k != "NO_PROXY" {
			if v = netproxy.Redact(v); v == "" {
				v = "(malformed)"
			}
		}
		parts = append(parts, k+"="+v)
	}
	if !slices.ContainsFunc(parts, func(p string) bool { return strings.Contains(p, "_PROXY=") && !strings.HasPrefix(p, "NO_PROXY=") }) {
		parts = append([]string{"no proxy"}, parts...)
	}
	return strings.Join(parts, " ")
}

// hostAddr is the gateway's address a host is told, as MAGPIE_ADDR: the
// variable's own value when magpie runs under one, else Settings' port on
// loopback. A plugin with a service of its own reaches magpie's gateway
// there: Magiczerowxy/magpie-chat's chat server asks MAGPIE_ADDR, then
// 3425, so with the port set in Settings (or a portable magpie's) its
// model list was empty and every message failed, "Unable to connect"
// (yuesh1_ on X, Magiczerowxy/magpie-chat#1). A gateway listening on
// every interface (MAGPIE_ADDR=0.0.0.0:…) is reached on loopback, as
// gateway.URL does.
func hostAddr(env []string) string {
	a := ""
	for _, e := range env {
		if k, v, ok := strings.Cut(e, "="); ok && strings.EqualFold(k, "MAGPIE_ADDR") && v != "" {
			a = v
		}
	}
	if a == "" {
		return settings.SavedAddr()
	}
	if h, p, err := net.SplitHostPort(a); err == nil && (h == "" || net.ParseIP(h) != nil && net.ParseIP(h).IsUnspecified()) {
		a = net.JoinHostPort("127.0.0.1", p)
	}
	return a
}

// hostEnv is env for the host, MAGPIE_ADDR the gateway's (hostAddr), its
// *_PROXY named MAGPIE_*_PROXY: Bun
// reads *_PROXY once and puts every fetch through them, so a provider set
// to "direct" couldn't go around them. host.js gives each fetch the proxy
// they name instead. A SOCKS5 one, which Bun can't use, is bridged.
func hostEnv(env []string) []string {
	out := make([]string, 0, len(env)+1)
	addr := hostAddr(env)
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		switch strings.ToUpper(k) {
		case "HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY":
			out = append(out, "MAGPIE_"+k+"="+netproxy.ForBun(v))
		case "NO_PROXY":
			out = append(out, "MAGPIE_"+k+"="+v)
		case "MAGPIE_ADDR":
			// an empty one is Settings' (hostAddr)
		case "MAGPIE_EXE":
			// this magpie's own, below
		default:
			out = append(out, e)
		}
	}
	out = append(out, "MAGPIE_ADDR="+addr)
	// a plugin that drives an agent's interactive mode runs
	// `$MAGPIE_EXE tui-helper` (internal/bridge/tuihelper) for its terminal
	if exe, err := os.Executable(); err == nil {
		out = append(out, "MAGPIE_EXE="+exe)
	}
	return out
}
