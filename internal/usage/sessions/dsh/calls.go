package dsh

import "strings"

// Served is the model the vendor's own reply named, "" when the file does
// not say or says the one that was asked for (nothing was swapped).
func Served(src Source) string {
	answered := src.ReplayState.Response.ResponseModel
	if answered == "" {
		answered = src.ReplayState.Response.Model
	}
	if answered == src.Model {
		return ""
	}
	return answered
}

// Upstream is the provider dsh was told to use, "" when it names none.
// It is what the file recorded, not proof the request went there: the
// ledger keeps it as the session's own record (SessionProvider), as Codex's
// is kept, and never lets it stand in for the route a row took.
func Upstream(src Source) string {
	if p := src.Provider; p != "" {
		return p
	}
	return src.ReplayState.Response.Provider
}

// GatewayProvider is whether a dsh provider is magpie's own gateway, by the
// names magpie writes it under ("magpie", "magpie-responses",
// "magpie-anthropic" and "magpie-gemini", one route per protocol —
// agent.dshKinds — or magpie-by-<provider>, one per provider and protocol,
// and "dial"
// from before). A call
// through it is logged by the gateway itself, and dsh sends the gateway no
// session header (unlike Codex and OpenCode), so the two records cannot be
// paired afterwards: the token counts differ call to call and there is no id
// to match on. Such a call is therefore left out here, as OpenCode's and
// ZCode's are (opencode.GatewayProvider), or it would be counted twice — once by the
// gateway, with the provider and account that really answered, and once
// here as a nameless local session.
//
// It is the name alone: dsh's file records no baseURL, so a provider the user
// added under one of those names, pointing at a vendor of their own, is taken
// for the gateway too and its calls are read as neither source's. Adding the
// URL to the read would tell the two apart.
func GatewayProvider(src Source) bool {
	p := Upstream(src)
	if p == "" {
		return false
	}
	switch p {
	case "magpie", "magpie-responses", "magpie-anthropic", "magpie-gemini", "dial":
		return true
	}
	// a route per provider, written with Provider before model names
	// (agent.dshByPrefix)
	return strings.HasPrefix(p, "magpie-by-") && len(p) > len("magpie-by-")
}
