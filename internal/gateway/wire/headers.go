package wire

import (
	"net/http"
	"net/url"
	"time"
)

// HeaderTriesMost is how many upstream requests a call keeps the headers
// of: the first ones, then a count of the rest.
const HeaderTriesMost = 8

type HeaderTry struct {
	Method string
	URL    *url.URL
	Sent   http.Header
	Plugin string // the plugin the request was handed to, "" for a vendor's address
	Start  time.Time
	Took   time.Duration
	Status int
	Proto  string
	Got    http.Header
	Err    string
}

type HeaderLogKey struct{}

// CallHeaders is a call's headers both ways, every secret taken out.
type CallHeaders struct {
	// Request: the client's, as it reached magpie
	Request map[string][]string `json:"request"`
	// Upstream: each request magpie sent for it, in order
	Upstream []UpstreamHeaders `json:"upstream"`
	// More: the upstream requests past the first HeaderTriesMost, not kept
	More int `json:"more,omitempty"`
}

// UpstreamHeaders is one request magpie sent upstream, and its answer's
// head.
type UpstreamHeaders struct {
	Method string `json:"method"`
	URL    string `json:"url"`
	// Plugin: the plugin it was handed to, which sends it on to its
	// vendor itself, with headers of its own magpie doesn't see
	Plugin   string              `json:"plugin,omitempty"`
	Request  map[string][]string `json:"request"`
	Millis   int64               `json:"ms"`
	Status   int                 `json:"status,omitempty"`
	Proto    string              `json:"proto,omitempty"`
	Response map[string][]string `json:"response,omitempty"`
	Error    string              `json:"error,omitempty"`
}
