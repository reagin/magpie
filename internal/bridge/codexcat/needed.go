package codexcat

import (
	"encoding/json"
	"slices"
)

// CompleteNative fills the fields Codex needs in a ChatGPT backend entry,
// keeping upstream values that Codex can read. It reports whether the entry
// names a model.
func CompleteNative(e map[string]any) bool {
	slug, _ := e["slug"].(string)
	if slug == "" {
		return false
	}
	if text, _ := e["base_instructions"].(string); text == "" {
		messages, _ := e["model_messages"].(map[string]any)
		text, _ = messages["instructions_template"].(string)
		if text == "" {
			text = Official(slug)
		}
		e["base_instructions"] = text
	}
	complete(e, func() *model {
		m := &model{
			Slug: slug, DisplayName: slug, Shell: "unified_exec", Visibility: "list",
			Efforts: []level{}, Tools: []string{},
		}
		m.Truncation.Mode, m.Truncation.Limit = "tokens", 10000
		return m
	})
	return true
}

// needed are the fields of an entry Codex reads the whole catalog through,
// each with what it can read there: every field of ModelInfo that has no
// serde default (codex-rs protocol/src/openai_models.rs, rust-v0.176),
// which Codex fails the catalog without ("missing field
// `truncation_policy`": a relay's /v1/models in Codex's shape gave 17
// fields, and the Codex app didn't start), and the nullable ones of them
// (optional), which it fails on only when they hold what it can't read.
// supports_reasoning_summaries (before 0.145) and
// supports_parallel_tool_calls (0.147, #298) are those an older Codex
// required; a later one ignores them. The instructions are ownEntry's.
var needed = []struct {
	key      string
	optional bool
	reads    func(v any) bool
}{
	{key: "slug", reads: isString},
	{key: "display_name", reads: isString},
	{key: "description", optional: true, reads: nullOr(isString)},
	{key: "supported_reasoning_levels", reads: readsLevels},
	{key: "shell_type", reads: oneOf("unified_exec", "disabled", "default", "local", "shell_command")},
	{key: "visibility", reads: oneOf("list", "hide", "none")},
	{key: "supported_in_api", reads: isBool},
	{key: "priority", reads: isInt},
	{key: "support_verbosity", reads: isBool},
	{key: "default_verbosity", optional: true, reads: nullOr(oneOf("low", "medium", "high"))},
	{key: "apply_patch_tool_type", optional: true, reads: nullOr(oneOf("freeform"))},
	{key: "truncation_policy", reads: readsTruncation},
	{key: "experimental_supported_tools", reads: readsStrings},
	{key: "supports_reasoning_summaries", reads: isBool},
	{key: "supports_parallel_tool_calls", reads: isBool},
}

// complete gives e, an entry of Codex's cache or of a vendor's list as
// magpie hands it on, each needed field it lacks or holds in a form Codex
// can't read, as made, magpie's own entry for the model, says it: one such
// entry fails Codex's whole catalog. What the entry says where Codex can
// read it stays.
func complete(e map[string]any, made func() *model) {
	var mine map[string]any
	for _, f := range needed {
		v, ok := e[f.key]
		if ok && f.reads(v) || !ok && f.optional {
			continue
		}
		if mine == nil {
			// without its instructions, which no needed field is and
			// which are most of its bytes
			m := made()
			m.Instructions, m.Messages = "", nil
			b, err := json.Marshal(m)
			if err != nil || json.Unmarshal(b, &mine) != nil {
				return
			}
		}
		if mv, ok := mine[f.key]; ok {
			e[f.key] = mv
		} else {
			delete(e, f.key)
		}
	}
}

func isString(v any) bool { _, ok := v.(string); return ok }
func isBool(v any) bool   { _, ok := v.(bool); return ok }

// isInt is a whole number, as an entry decoded from JSON or made here
// holds one.
func isInt(v any) bool {
	switch n := v.(type) {
	case int:
		return true
	case float64:
		return n == float64(int64(n))
	case json.Number:
		_, err := n.Int64()
		return err == nil
	}
	return false
}

func nullOr(reads func(any) bool) func(any) bool {
	return func(v any) bool { return v == nil || reads(v) }
}

func oneOf(words ...string) func(any) bool {
	return func(v any) bool { s, ok := v.(string); return ok && slices.Contains(words, s) }
}

func readsStrings(v any) bool {
	switch xs := v.(type) {
	case []string:
		return true
	case []any:
		return !slices.ContainsFunc(xs, func(x any) bool { return !isString(x) })
	}
	return false
}

// readsLevels: each level an object with a non-empty effort and its
// description (Codex 0.166 fails the catalog on a level without one,
// #5024).
func readsLevels(v any) bool {
	xs, ok := v.([]any)
	if !ok {
		_, ok = v.([]level)
		return ok
	}
	for _, x := range xs {
		o, _ := x.(map[string]any)
		ef, _ := o["effort"].(string)
		if ef == "" || !isString(o["description"]) {
			return false
		}
	}
	return true
}

func readsTruncation(v any) bool {
	o, _ := v.(map[string]any)
	return oneOf("bytes", "tokens")(o["mode"]) && isInt(o["limit"])
}
