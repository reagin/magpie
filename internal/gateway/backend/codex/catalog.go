package codex

import (
	"fmt"

	"github.com/yetone/magpie/internal/bridge/codexcat"
	"github.com/yetone/magpie/internal/provider"
)

// CodexCatalogPath is Codex's model list in its own shape, for a Codex that
// names magpie its model_provider (base_url <gateway>/v1) on another
// computer, with a gateway key (#1281): its model_catalog_url. /v1/models
// stays OpenAI's list, which Codex can't read, and CodexPath's list is the
// ChatGPT backend's, for a Codex signed in to ChatGPT here.
const CodexCatalogPath = "/v1/codex/models"

// CatalogMost is the most of a catalog Codex reads from a
// model_catalog_url (MAX_MODEL_CATALOG_BYTES in codex-rs's models
// endpoint): past it the whole list fails to load and Codex's picker has
// none of magpie's models. Codex 0.166 reads it whole (models_endpoint.rs
// passes no response_body_limit_bytes), see ReadsWholeCatalog.
const CatalogMost = 1 << 20

// ReadsWholeCatalog says whether the Codex asking, by the
// ?client_version= it sends with a model_catalog_url, reads the catalog
// whatever its size: 0.166 and later. Every entry carries the instructions
// official Codex sends its model (~21 KB for GPT-6's and for a model Codex
// doesn't know), so 1 MiB holds about 48 of them; a Codex that doesn't say
// its version is held to it.
func ReadsWholeCatalog(v string) bool {
	var major, minor int
	if _, err := fmt.Sscanf(v, "%d.%d", &major, &minor); err != nil {
		return false
	}
	return major > 0 || minor >= 166
}

// Tiers are the service tiers Codex here is offered on each of shown,
// by id: Fast on a ChatGPT account's GPT model, the tiers of Codex's own
// entry on a relay's. Another magpie that has this one as its provider
// offers its Codex the same, and sends the tier asked on (#1234).
func Tiers(shown []provider.Entry) map[string][]any {
	out := map[string][]any{}
	for id, ts := range codexcat.ServiceTiers(provider.CodexCatalog(shown)) {
		for _, t := range ts {
			out[id] = append(out[id], t)
		}
	}
	return out
}
