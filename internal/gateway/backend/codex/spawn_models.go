package codex

import (
	"encoding/json"
	"strings"

	"github.com/yetone/magpie/internal/bridge/codexcat"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/settings"
)

// SpawnMore heads the models spawnAgentModels adds to spawn_agent's
// description; one that has it already is left as it is. It goes upstream
// with the rest of the prompt, to OpenAI too when the lead is a ChatGPT
// account, so it stays neutral: it names neither magpie nor Codex's limit,
// and says nothing of who the agent is.
const SpawnMore = "More models that may be set as `model`:"

// spawnMost is the most models spawnAgentModels adds, to keep the tool's
// description in bounds.
const spawnMost = 200

type SpawnChoice struct{ Slug, Name string }

// MoreSpawnInput is input, a request's input list, with each
// inline or search tool list naming choices too; false when there is
// none to widen. Only those items are decoded and written again.
func MoreSpawnInput(input []byte, choices []SpawnChoice) ([]byte, bool) {
	raw := fastjson.Trim(input)
	if len(raw) == 0 || raw[0] != '[' {
		return input, false
	}
	var out []byte
	last := 0
	i := fastjson.SkipSpace(raw, 1)
	for raw[i] != ']' {
		at := i
		i = fastjson.SkipValue(raw, i)
		if el := raw[at:i]; el[0] == '{' && (fastjson.BodyHas(el, "tool_search_output") || fastjson.BodyHas(el, "additional_tools") || HasSpawnCatalog(el)) {
			if it, ok := moreSpawnItem(el, choices); ok {
				out = append(append(out, raw[last:at]...), it...)
				last = i
			}
		}
		if i = fastjson.SkipSpace(raw, i); raw[i] == ',' {
			i = fastjson.SkipSpace(raw, i+1)
		}
	}
	if out == nil {
		return input, false
	}
	return append(out, raw[last:]...), true
}

// moreSpawnItem is el, an input item, when it is a tool_search_output or
// an additional_tools item whose spawn_agent can name more choices, or a
// developer message with Codex's <model_catalog>, written again naming
// them.
func moreSpawnItem(el []byte, choices []SpawnChoice) ([]byte, bool) {
	var it map[string]json.RawMessage
	if json.Unmarshal(el, &it) != nil {
		return nil, false
	}
	var kind, role string
	json.Unmarshal(it["type"], &kind)
	json.Unmarshal(it["role"], &role)
	if kind == "message" && role == "developer" {
		return moreSpawnCatalog(it, choices)
	}
	if kind != "tool_search_output" && kind != "additional_tools" {
		return nil, false
	}
	tools, ok := MoreSpawnTools(it["tools"], choices)
	if !ok {
		return nil, false
	}
	it["tools"] = tools
	return fastjson.RawOf(it), true
}

// WithMembers is body, a valid JSON object, with the members set names
// given set's values, every other byte of it as it was (a name the body
// has twice is given the value at both).
func WithMembers(body []byte, set map[string][]byte) []byte {
	raw := fastjson.Trim(body)
	out := make([]byte, 0, len(raw)+len(set["tools"])+len(set["input"]))
	last := 0
	fastjson.EachMemberAt(raw, func(k0, k1, v0, v1 int) bool {
		name, ok := fastjson.Unquote(raw[k0:k1])
		if v, has := set[name]; ok && has {
			out = append(append(out, raw[last:v0]...), v...)
			last = v1
		}
		return true
	})
	return append(out, raw[last:]...)
}

// MoreSpawnTools is raw, a list of tools (a request's, or the ones a
// tool_search_output hands the model), with the spawn_agent among them,
// on its own or in Codex's collaboration namespace, naming choices too;
// false when there is none to widen.
func MoreSpawnTools(raw json.RawMessage, choices []SpawnChoice) (json.RawMessage, bool) {
	var tools []map[string]json.RawMessage
	if json.Unmarshal(raw, &tools) != nil {
		return raw, false
	}
	changed := false
	for _, t := range tools {
		if MoreSpawnModels(t, choices) {
			changed = true
			continue
		}
		// Codex's collaboration namespace holds it
		var kind string
		json.Unmarshal(t["type"], &kind)
		var inner []map[string]json.RawMessage
		if kind != "namespace" || json.Unmarshal(t["tools"], &inner) != nil {
			continue
		}
		in := false
		for _, it := range inner {
			in = MoreSpawnModels(it, choices) || in
		}
		if in {
			t["tools"] = fastjson.RawOf(inner)
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	return fastjson.RawOf(tools), true
}

// MoreSpawnModels adds to t, when it is spawn_agent with a model
// argument and Codex's list of models in its description, the choices
// that list doesn't name.
func MoreSpawnModels(t map[string]json.RawMessage, choices []SpawnChoice) bool {
	var name, kind, desc string
	json.Unmarshal(t["name"], &name)
	json.Unmarshal(t["type"], &kind)
	json.Unmarshal(t["description"], &desc)
	// Code Mode gives the lead exec instead of a spawn_agent descriptor,
	// and its ALL_TOOLS lookup runs in the client, which can show the
	// short list again (#5375). Name the overrides where the lead sees
	// exec. The note goes upstream with the prompt, so it names neither
	// magpie nor the client's limit.
	if name == "exec" && kind == "custom" && strings.Contains(desc, "ALL_TOOLS") && codexcat.V1() {
		const heading = "V1 subagent model overrides:"
		if strings.Contains(desc, heading) {
			return false
		}
		var ids []string
		seen := make(map[string]bool)
		for _, c := range choices {
			if !seen[c.Slug] {
				ids = append(ids, c.Slug)
				seen[c.Slug] = true
			}
			if len(ids) == spawnMost {
				break
			}
		}
		note := heading + " When multi_agent_v1__spawn_agent is available, its model argument also accepts these catalog IDs. Include them when listing choices: " + string(fastjson.RawOf(ids))
		if settings.Shared().CodexSubagentModel != "" {
			note += ". A fixed subagent model is configured and takes precedence over the requested model."
		}
		t["description"] = fastjson.RawOf(desc + "\n\n" + note)
		return true
	}
	if name != "spawn_agent" || kind != "function" || !strings.Contains(desc, "Available model overrides") || strings.Contains(desc, SpawnMore) {
		return false
	}
	var params struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(t["parameters"], &params) != nil || params.Properties["model"] == nil {
		return false
	}
	lines := spawnLines(desc, choices)
	if len(lines) == 0 {
		return false
	}
	// after Codex's own list, its header's line and a "- `slug`: …" line
	// each, ahead of the text that follows it
	end := strings.Index(desc, "Available model overrides")
	for {
		nl := strings.IndexByte(desc[end:], '\n')
		if nl < 0 {
			end = len(desc)
			break
		}
		end += nl
		if !strings.HasPrefix(desc[end+1:], "- `") {
			break
		}
		end++
	}
	add := "\n" + SpawnMore + "\n" + strings.Join(lines, "\n")
	t["description"] = fastjson.RawOf(desc[:end] + add + desc[end:])
	return true
}

// spawnLines is a "- `slug`: name" line for each of choices that text,
// Codex's list of models, doesn't name, spawnMost at most.
func spawnLines(text string, choices []SpawnChoice) []string {
	var lines []string
	for _, c := range choices {
		if strings.Contains(text, "`"+c.Slug+"`") {
			continue
		}
		line := "- `" + c.Slug + "`"
		if c.Name != "" && c.Name != c.Slug {
			line += ": " + c.Name
		}
		lines = append(lines, line)
		if len(lines) == spawnMost {
			break
		}
	}
	return lines
}

// spawnCatalog opens the developer message part in which Codex, with
// features.model_catalog_in_context, lists the models spawn_agent may be
// set to (codex-rs core/src/context/world_state/model_catalog.rs), its
// first five as well, in place of spawn_agent's description.
const spawnCatalog = "<model_catalog>"

// HasSpawnCatalog says b, JSON, may hold a <model_catalog> listing: as Codex
// writes it, or with its angle brackets escaped, as Go's encoder writes a
// body magpie has written again (WithModel).
func HasSpawnCatalog(b []byte) bool {
	return fastjson.BodyHas(b, spawnCatalog) || fastjson.BodyHas(b, `\u003cmodel_catalog\u003e`)
}

// moreSpawnCatalog is it, a developer message, with each of its
// <model_catalog> listings naming choices too, ahead of its closing tag;
// false when it has none to widen. One saying the listing no longer
// applies names no model and is left as it is.
func moreSpawnCatalog(it map[string]json.RawMessage, choices []SpawnChoice) ([]byte, bool) {
	var parts []map[string]json.RawMessage
	if json.Unmarshal(it["content"], &parts) != nil {
		return nil, false
	}
	changed := false
	for _, p := range parts {
		var text string
		json.Unmarshal(p["text"], &text)
		end := strings.LastIndex(text, "</model_catalog>")
		if !strings.HasPrefix(text, spawnCatalog) || end < 0 || !strings.Contains(text, "\n- `") || strings.Contains(text, SpawnMore) {
			continue
		}
		lines := spawnLines(text, choices)
		if len(lines) == 0 {
			continue
		}
		head := text[:end]
		if !strings.HasSuffix(head, "\n") {
			head += "\n"
		}
		p["text"] = fastjson.RawOf(head + SpawnMore + "\n" + strings.Join(lines, "\n") + "\n" + text[end:])
		changed = true
	}
	if !changed {
		return nil, false
	}
	it["content"] = fastjson.RawOf(parts)
	return fastjson.RawOf(it), true
}
