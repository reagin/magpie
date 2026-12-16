package gateway

import (
	"net/http"
	"os"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/provider"
)

// catalogSize is how many models the catalog has, as info says, kept by
// provider.StampNow: every magpie on this computer asks another which
// it is (ServedBy, a window's every 15s, each look at its state while it
// doesn't serve), and each question built the whole catalog to count it,
// 5.4 GB of a day's 36 GB of allocations.
var catalogSize stamped[struct{}, int]

func (s *Server) info(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"name": "magpie", "version": Version, "models": catalogSize.get(struct{}{}, func() int { return len(provider.Catalog()) }), "window": Window,
		"apis": []string{"/v1/chat/completions", "/v1/responses", "/v1/messages", "/v1/systemone", "/v1beta/models/{model}:generateContent", interactionsPath, "/v1/images/generations", "/v1/images/edits", "/v1/videos", NativePath + "{provider}/{path}", "/v1/embeddings", "/v1/rerank", "/v1/decisions", "/v1/audio/transcriptions", "/v1/audio/translations", "/v1/audio/speech", "/v1/realtime", "/v1/magpie/quotas", "/v1/magpie/quotas/history", AccountsPath, "/v1/magpie/usage", "/v1/magpie/usage/requests", "/v1/magpie/route", StatuslinePath, "/v1/magpie/trace", mcpserver.OwnPath, mcpserver.SearchPath, mcpserver.VisionPath, mcpserver.SpeechPath, mcpserver.ImagePath, mcpserver.ToolsPath, mcpserver.HubAll, mcpserver.HubPath + "{agent}"}}
	// whether this is the magpie that asked (selfproof.go): told to anyone,
	// as it proves nothing to one without the secret
	if n := r.URL.Query().Get(SelfParam); n != "" && len(n) <= 128 {
		if p := SelfProof(n); p != "" {
			out["self"] = p
		}
	}
	// which process serves, for another magpie on this computer to name it
	// on its Routing page (#2606); not told to another machine
	if local(r) {
		out["pid"], out["serves"] = os.Getpid(), Serves
	}
	// its MCP router has a server to give, for another magpie that has
	// this one as a Remote magpie to give it a server of its own
	// (provider/remote_hub.go); told to whoever the router answers
	if (local(r) || sharedWith(r)) && mcpserver.HubServes() {
		out["mcp_hub"] = true
	}
	// a gateway ending (Drain) is no longer ready: `magpie healthcheck`,
	// a container's probe, fails on it, so a load balancer sends new
	// requests to another while this one finishes its own
	if s.draining.Load() {
		out["draining"] = true
		writeJSON(w, http.StatusServiceUnavailable, out)
		return
	}
	writeJSON(w, 200, out)
}
