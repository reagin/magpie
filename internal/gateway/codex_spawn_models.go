package gateway

import (
	"cmp"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/bridge/codexcat"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

// Codex's spawn_agent tool names only the first five models of its
// catalog to its lead (codex-rs core/src/agent/child_config.rs
// MAX_SPAWN_AGENT_MODEL_OVERRIDES, in multi_agents_spec.rs
// spawn_agent_models_description and, with model_catalog_in_context,
// context/world_state/model_catalog.rs), Codex's own ahead of magpie's,
// though it takes any model of the catalog named in spawn_agent's model
// argument (find_spawn_agent_model_name). So a lead could put its
// subagents on five models at most, with "Codex subagents on any model"
// on or not (Gearclickist on Discord). spawnAgentModels has the tool name
// the rest of the catalog too, the models a subagent spawned from that
// lead can work on: every one, but only a ChatGPT account's when the lead
// is answered by the ChatGPT backend in multi-agent V2, which seals its
// subagents' tasks for a ChatGPT account alone (#619).

// spawnAgentModels is body, a Codex request at CodexPath (codexPath) or at
// /v1/responses (Codex with magpie as its model provider), with its
// spawn_agent tool naming every model of the catalog that Codex was handed
// there, not only the first five. lead is the request's model.
func spawnAgentModels(r *http.Request, body []byte, lead string, codexPath bool) []byte {
	listed := fastjson.BodyHas(body, `"spawn_agent"`) && fastjson.BodyHas(body, "Available model overrides")
	codeMode := fastjson.BodyHas(body, "ALL_TOOLS") && codexcat.V1()
	if !listed && !codex.HasSpawnCatalog(body) && !codeMode {
		return body
	}
	choices := spawnChoices(r, lead, codexPath)
	if _, held := keyHolds(r); held && codexPath && codeMode {
		// The backend list includes native models; don't advertise anything
		// outside the calling gateway key's own catalog in Code Mode.
		allowed := make(map[string]bool)
		for _, c := range spawnChoices(r, lead, false) {
			allowed[c.Slug] = true
		}
		choices = slices.DeleteFunc(choices, func(c codex.SpawnChoice) bool { return !allowed[c.Slug] })
	}
	if len(choices) == 0 {
		return body
	}
	// Codex sends spawn_agent on every request, so only the members that
	// change are decoded and put back, the rest of the body (the
	// conversation) left as it is: decoding the whole body and encoding it
	// again walked the conversation twice a request (#3394).
	// A Lite request (one of OpenAI's own models, use_responses_lite) has
	// no tools member: its tools are in the input
	tools, found, ok := fastjson.TopMember(body, "tools")
	if !ok {
		return body
	}
	set := map[string][]byte{}
	if found {
		if t, ok := codex.MoreSpawnTools(tools, choices); ok {
			set["tools"] = t
		}
	}
	// A model that can search tools is handed spawn_agent only when it
	// searches for it: Codex defers its multi-agent V1 tools behind
	// tool_search (codex-rs core/src/tools/spec_plan.rs, Deferred when
	// supports_search_tool), and the tool comes back in the conversation,
	// in a tool_search_output, not in tools (Gearclickist on Discord, after
	// v0.1.1214). Codex sends that output as it got it on every turn, so
	// it is widened the same way on each. A Lite request hands the model
	// the tools it doesn't defer in an additional_tools input item, which
	// is where Codex 0.169 has spawn_agent in multi-agent V2; and with
	// features.model_catalog_in_context the models are in a
	// <model_catalog> developer message, not in spawn_agent at all
	// (@m0eaki on X, Codex 0.169).
	if input, found, _ := fastjson.TopMember(body, "input"); found && (fastjson.BodyHas(input, "tool_search_output") || fastjson.BodyHas(input, "additional_tools") || codex.HasSpawnCatalog(input)) {
		if in, ok := codex.MoreSpawnInput(input, choices); ok {
			set["input"] = in
		}
	}
	if len(set) == 0 {
		return body
	}
	return codex.WithMembers(body, set)
}

// spawnChoices is the models of the catalog Codex was handed, at CodexPath
// or at /v1, that a subagent of a lead on lead can work on, in the
// catalog's order.
func spawnChoices(r *http.Request, lead string, codexPath bool) []codex.SpawnChoice {
	sealed := !codexcat.V1() && (codexPath && !strings.Contains(lead, "/") || provider.CodexAccountModel(lead))
	var out []codex.SpawnChoice
	if codexPath {
		// Codex's own, as its backend lists them to it, less the ones
		// taken out of its list on the Agents page
		hidden := provider.CodexNativeHidden()
		// and those the codex provider's picks leave out, every one under
		// Usage only (#2530), as codexModels leaves them out of its list,
		// and with Show Codex's own models off those codexMerged leaves
		// out of Codex's picker (#8969)
		keep, narrowed := provider.CodexNativePicked()
		leftOut := provider.CodexOwnLeftOut("")
		type own struct {
			codex.SpawnChoice
			at int
		}
		var owns []own
		cached := codexcat.CacheEntries()
		for slug, e := range cached {
			if v, _ := e["visibility"].(string); v != "list" || hidden[slug] || narrowed && !keep[slug] || leftOut != nil && leftOut(slug) {
				continue
			}
			name, _ := e["display_name"].(string)
			at, _ := e["priority"].(float64)
			owns = append(owns, own{codex.SpawnChoice{Slug: slug, Name: name}, int(at)})
		}
		slices.SortFunc(owns, func(a, b own) int { return cmp.Or(a.at-b.at, strings.Compare(a.Slug, b.Slug)) })
		for _, o := range owns {
			out = append(out, o.SpawnChoice)
		}
		if sealed {
			return out
		}
		// and a ChatGPT account's own the sign-in's list lacks, by
		// magpie's id, as codexMerged lists them
		backend := make(map[string]bool, len(cached))
		for slug := range cached {
			backend[slug] = true
		}
		for _, m := range provider.CodexListedBeside(backend) {
			out = append(out, codex.SpawnChoice{Slug: m.ID, Name: m.Name})
		}
		return out
	}
	shown, _ := provider.CatalogFor("codex")
	for _, m := range provider.CodexCatalog(keyListed(r, shown, provider.ModelOff("codex"))) {
		if sealed && !provider.CodexAccountModel(m.ID) {
			continue
		}
		out = append(out, codex.SpawnChoice{Slug: m.ID, Name: m.Name})
	}
	return out
}
