package opencode

import (
	"net/url"
	"strings"
)

// Root is the root of OpenCode's gateway a base URL is at — Zen's
// (https://opencode.ai/zen) or Go's (…/zen/go), or the inference API's
// that serves the same paths (…/inference, …/inference/go: models.dev's
// URL for both since October 2026), given with /v1 or without — and the
// models.dev provider that lists its models: opencode or opencode-go.
// Both are "" for any other URL.
func Root(base string) (root, catalogID string) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(base), "/"))
	if err != nil || u.Scheme == "" {
		return "", ""
	}
	if !Host(u.Hostname()) {
		return "", ""
	}
	path := strings.TrimRight(u.Path, "/")
	if r, ok := strings.CutSuffix(path, "/google/v1beta"); ok {
		path = r
	} else {
		path = strings.TrimSuffix(path, "/v1")
		for _, api := range []string{"/openai", "/anthropic", "/google"} {
			path = strings.TrimSuffix(path, api)
		}
	}
	switch path {
	case "/zen/go", "/inference/go":
		return u.Scheme + "://" + u.Host + path, "opencode-go"
	case "/zen", "/inference":
		return u.Scheme + "://" + u.Host + path, "opencode"
	}
	return "", ""
}

// Gateway says which of OpenCode's gateways base is at: "go" for
// Go's (…/zen/go, or the inference API's …/inference/go, whatever follows:
// /v1, or /openai/v1 and /anthropic, the URLs models.dev and Go's docs
// give since October 2026), "zen" for Zen's (…/zen, …/inference: the
// workspace's pay-as-you-go credits), "" for any other, a provider of the
// user's own at …/inference/custom among them, which its vendor bills.
func Gateway(base string) string {
	// every host Host takes holds it: another base isn't parsed
	if !strings.Contains(strings.ToLower(base), "opencode.ai") {
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || !Host(u.Hostname()) {
		return ""
	}
	seg := strings.Split(strings.Trim(u.Path, "/"), "/")
	if seg[0] != "zen" && seg[0] != "inference" {
		return ""
	}
	if len(seg) > 1 {
		switch seg[1] {
		case "go":
			return "go"
		case "custom":
			return ""
		}
	}
	return "zen"
}

// Gemini is the base of Gemini's generateContent at the gateway
// root is: models/{model}:streamGenerateContent is asked under it. Zen's
// /zen/v1 relays it to the inference API's Google route, reading the key
// from x-goog-api-key; Go's /zen/go/v1 has no such route (404), so Go's
// Gemini models are asked at the inference API, where Go's docs give
// their endpoint: /inference/go/google/v1beta/models/{model} (since
// November 2026; before it /inference/go/v1, #2168).
func Gemini(root string) string {
	if r, ok := strings.CutSuffix(root, "/zen/go"); ok {
		return r + "/inference/go/google/v1beta"
	}
	if strings.HasSuffix(root, "/inference/go") {
		return root + "/google/v1beta"
	}
	return root + "/v1"
}

// GoSplit is whether a Go URL names its API in the path, the way
// Go's docs give them since November 2026: …/inference/go/openai/v1 (chat
// and Responses), …/inference/go/anthropic (Messages) and
// …/inference/go/google/v1beta (Gemini).
func GoSplit(u string) bool {
	pu, err := url.Parse(strings.TrimSpace(u))
	if err != nil || Gateway(u) != "go" {
		return false
	}
	for _, seg := range strings.Split(pu.Path, "/") {
		if seg == "openai" || seg == "anthropic" || seg == "google" {
			return true
		}
	}
	return false
}

// GoOld are the URLs the OpenCode Go preset gave before Go's docs
// named an endpoint per API; a provider of the preset saved with them is
// moved to where the docs have them (openCodeEndpoints).
var GoOld = map[string]bool{
	"https://opencode.ai/zen/go/v1":       true,
	"https://opencode.ai/zen/go":          true,
	"https://opencode.ai/inference/go/v1": true,
	"https://opencode.ai/inference/go":    true,
}

// OpenCodeGo are the URLs Go's docs give each API (opencode.ai/docs/console/go,
// Endpoints).
const (
	OpenCodeGoChat      = "https://opencode.ai/inference/go/openai/v1"
	OpenCodeGoAnthropic = "https://opencode.ai/inference/go/anthropic"
	OpenCodeGoGemini    = "https://opencode.ai/inference/go/google/v1beta"
)
