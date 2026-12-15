package gateway

import (
	"bytes"
	"encoding/json"
	"log"
	"math"
	"net/http"
	"slices"
	"strconv"
	"sync/atomic"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/bridge/codexcat"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

// codexCatalog answers CodexCatalogPath: the models magpie shows Codex, as
// the model_catalog_json magpie writes for a Codex here describes them,
// kept to the models a gateway key may use (keyAllowed, as /v1/models is).
// For a Codex before 0.166 (by its ?client_version=, codex.ReadsWholeCatalog)
// entries that would take the answer past codex.CatalogMost are left out,
// the last first, and the answer says how many in X-Magpie-Left-Out.
func (s *Server) codexCatalog(w http.ResponseWriter, r *http.Request) {
	// the catalog, the groups and the windows read the providers over and
	// over: held, they are built once (#746)
	defer provider.Hold()()
	shown, _ := provider.CatalogFor("codex")
	ms := provider.CodexCatalog(keyListed(r, shown, provider.ModelOff("codex")))
	head, tail := []byte(`{"models":[`), []byte("]}\n")
	var b bytes.Buffer
	b.Write(head)
	n, out := 0, 0
	most := codex.CatalogMost
	if codex.ReadsWholeCatalog(r.URL.Query().Get("client_version")) {
		most = math.MaxInt
	}
	// the Codex app reads the first 100 alone (codexcat.AppList): a ChatGPT
	// account's own models and the ones this key's Codex used are among
	// them, and kept when the end is cut
	entries := codexcat.Entries(ms, 0)
	codexcat.FitOwn(entries, usage.CodexUsedBy(access.Caller(r.Context()).KeyID), codexcat.OwnIn(ms))
	for _, e := range entries {
		var one bytes.Buffer
		enc := json.NewEncoder(&one)
		enc.SetEscapeHTML(false)
		if enc.Encode(e) != nil {
			continue
		}
		raw := bytes.TrimRight(one.Bytes(), "\n")
		if b.Len()+1+len(raw)+len(tail) > most {
			out++
			continue
		}
		if n > 0 {
			b.WriteByte(',')
		}
		b.Write(raw)
		n++
	}
	b.Write(tail)
	if out > 0 {
		log.Printf("%s: %d of Codex's %d models left out, past the %d bytes Codex reads of a catalog; pick fewer for Codex on the Agents page, or hold the key to fewer", codex.CatalogPath, out, n+out, codex.CatalogMost)
		w.Header().Set("X-Magpie-Left-Out", strconv.Itoa(out))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write(b.Bytes())
}

// codexTiersFor shares the tiers of an unfiltered catalog while it is held.
// A key can present a smaller list, which must use its own tiers.
func codexTiersFor(agent string, shown []provider.Entry) map[string][]any {
	if !slices.EqualFunc(shown, provider.ShownFor(agent), func(a, b provider.Entry) bool { return a.ID == b.ID }) {
		return buildCodexTiers(shown)
	}
	return provider.Kept("codex-tiers\x00"+agent, func() map[string][]any {
		return buildCodexTiers(provider.ShownFor(agent))
	})
}

var codexTiersBuilt atomic.Int64 // counts builds in tests

func buildCodexTiers(shown []provider.Entry) map[string][]any {
	codexTiersBuilt.Add(1)
	return codex.Tiers(shown)
}
