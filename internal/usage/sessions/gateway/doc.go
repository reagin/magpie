// Package gateway keeps the conversations magpie's own gateway records,
// listed as sessions of their own: each turn saved as it ends, by day,
// with the sizes and limits that bound them (gateway.go), and those the
// user hid or deleted (delete.go). Callers outside the sessions packages
// import it as sessionsgateway. What needs the sessions package's
// listing and caches stays there, in the files of the same names
// (gateway.go, gateway_delete.go).
package gateway
