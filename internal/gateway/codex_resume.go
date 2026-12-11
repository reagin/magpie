package gateway

import (
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/usage"
)

// A Codex subagent resumed with resume_agent went on its lead's model, not
// the one it was spawned on (HoGee_xxl on X). Codex's multi-agent V1, which
// magpie's own models ask for, builds the resumed subagent's config from
// the lead's current turn (codex-rs core/src/agent/child_config.rs,
// build_agent_resume_config → build_agent_shared_config sets config.model
// to turn.model_info().slug), and resume_single_agent_from_rollout
// (core/src/agent/control/spawn.rs) starts the thread on that config
// without reading back the model the thread has stored; neither the
// spawn_agent model nor [agents] default_subagent_model is asked again.
// Multi-agent V2's own reload does put a thread back on its stored model
// (spawn.rs, ensure_v2_agent_loaded: config.model = stored_model), so
// keeping a subagent on the model it was spawned with is Codex's own rule,
// which the V1 path misses.
//
// So the gateway notes the model each Codex subagent thread first asked
// for, and puts a later request of that thread asking for another back on
// it. Within a V1 thread the model never changes otherwise: a subagent has
// no /model. Kept on disk (codex-subagents.json, next to the providers) so
// a subagent resumed after magpie restarted, an update's included, is
// still known. A model set for every subagent (codexSubagentPick) still
// moves the request after this.

// codexSubagentThread is the thread a Codex subagent's request is of:
// thread_id in its turn metadata. Codex's session_id is shared by a root
// thread and every subagent under it, so it names a subagent only in a
// Codex from before that, where it differs from the parent thread.
func codexSubagentThread(h http.Header, meta sessionMetadata) string {
	if t := strings.TrimSpace(meta.Thread); t != "" && len(t) <= 128 {
		return t
	}
	parent := strings.TrimSpace(meta.Parent)
	if parent == "" {
		parent = strings.TrimSpace(h.Get("x-codex-parent-thread-id"))
	}
	if s := sessionOf(h); s != "" && parent != "" && s != parent {
		return s
	}
	return ""
}

// threadOf is the thread a request names apart from its session, for
// ${threadId} (provider/conversation.go): Codex's thread_id, in its turn
// metadata or its thread-id header. "" when it names none — no other
// agent does — and ${threadId} is then the session's.
func threadOf(h http.Header, body []byte) string {
	for _, t := range []string{requestSessionMetadata(h, body).Thread, h.Get("thread-id")} {
		if t = strings.TrimSpace(t); t != "" && len(t) <= 128 {
			return t
		}
	}
	return ""
}

// codexResumeTo is the model a Codex subagent's request goes on instead
// of asked: the one its thread was spawned on, when it asks for another.
// "" leaves the request as it came: not a Codex subagent's, a thread not
// seen before (noted now), or its own model asked for.
func (s *Server) codexResumeTo(r *http.Request, agent, kind, asked string, meta sessionMetadata) string {
	if agent != "codex" && !fromCodex(r.Header) || asked == "" || usage.PurposeOf(kind) != "kind:collab_spawn" {
		return ""
	}
	thread := codexSubagentThread(r.Header, meta)
	if thread == "" {
		return ""
	}
	to := s.codexSpawns.Keep(thread, asked)
	// a spawn model of magpie's it no longer serves (its provider removed
	// or switched off) is not gone back to: the subagent was sent there,
	// to a 404, after the user had removed the provider and moved Codex
	// to another model (jockyer on X). It goes on as asked, and that is
	// its model from now on.
	if strings.Contains(to, "/") && unserved(to) {
		s.codexSpawns.Moved(thread, to, asked)
		return ""
	}
	return to
}
