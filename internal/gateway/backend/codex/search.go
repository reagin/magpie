package codex

import (
	"encoding/json"

	"github.com/yetone/magpie/internal/provider"
)

// AlphaSearchPath is where Codex's own web search, its web.run tool, goes:
// "alpha/search" under the model provider's base URL, so /v1/alpha/search
// on magpie's provider and CodexPath+"/alpha/search" when Codex is signed in
// to ChatGPT. Codex offers web.run since 0.143 for a provider that sends
// x-openai-actor-authorization, as magpie's does, on a model whose catalog
// entry says use_responses_lite, as a ChatGPT account's do in magpie
// (codexcat copies Codex's own entry). Unanswered, the 404 ended the turn:
// Codex takes any failure of web.run as fatal (anton on Discord).
const AlphaSearchPath = "/alpha/search"

// AlphaSearchRequest is the part of Codex's SearchRequest magpie reads; the
// rest goes on to the ChatGPT backend as it came.
type AlphaSearchRequest struct {
	Model    string `json:"model"`
	Commands struct {
		SearchQuery []alphaQuery `json:"search_query"`
		ImageQuery  []alphaQuery `json:"image_query"`
	} `json:"commands"`
	Settings struct {
		// Codex's web_search mode: false "cached", true "live"
		ExternalWebAccess json.RawMessage `json:"external_web_access"`
	} `json:"settings"`
}

type alphaQuery struct {
	Q       string   `json:"q"`
	Domains []string `json:"domains"`
}

// AlphaSearchReply is Codex's SearchResponse: output is what the model is
// shown as the tool's result.
type AlphaSearchReply struct {
	EncryptedOutput *string `json:"encrypted_output"`
	Output          string  `json:"output"`
}

// SearchTarget is where a web.run search goes: the provider, its model
// as it knows it, and the address its search is at.
type SearchTarget struct {
	P     provider.Provider
	Model string
	Url   string
}

// UpstreamSearches is whether p answers Codex's web.run itself, at
// alpha/search under its Responses address: a key+URL provider set to
// search the web by itself (Searches, #359), as a relay of OpenAI's API
// or of the ChatGPT backend does. Such a relay's web.run was searched by
// magpie, and the relay's own search never used (YIXIE233 on X). A
// partner's word (provider.PresetSearches) is not read: it is about the
// web_search tools, and CoreCode, which runs both, has no alpha/search,
// so its web.run is magpie's search as before.
func UpstreamSearches(p provider.Provider) bool {
	return p.Account == nil && !p.IsPlugin() && p.Searches && p.Base(provider.Responses) != ""
}
