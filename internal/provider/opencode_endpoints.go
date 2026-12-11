package provider

import (
	"cmp"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/provider/opencode"
)

// openCodeEndpoints fills in the APIs of OpenCode's gateway a provider at
// it was saved without. Zen and Go serve each model on one API of three,
// all under one root — chat completions and Responses at /v1, Anthropic's
// Messages at the root — and turn it away on the other two. OpenCode asks
// a model through the AI SDK package models.dev's per-model provider.npm
// names: @ai-sdk/openai (Responses) for GPT, Grok and Muse Spark,
// @ai-sdk/anthropic (Messages) for Claude, MiniMax and some Qwen,
// @ai-sdk/google (Gemini's generateContent) for Gemini, and
// @ai-sdk/openai-compatible (chat) for the rest. A provider at Go added by
// hand or brought from another app with its chat URL alone had nowhere
// but chat to send GPT, Grok, MiniMax or Muse Spark, which Go answers
// with "Model does not support this protocol" (#1215), and none had
// anywhere but those three to send a Gemini model (#2168). A URL the user
// gave an API keeps it, and so does a catalog they named.
func (p *Provider) openCodeEndpoints() {
	root, catalogID := "", ""
	for _, u := range []string{p.Chat, p.Responses, p.Anthropic, p.Gemini} {
		if root, catalogID = opencode.Root(u); root != "" {
			break
		}
	}
	if root == "" {
		return
	}
	chat, anthropic := root+"/v1", root
	if strings.HasSuffix(root, "/inference/go") && slices.ContainsFunc([]string{p.Chat, p.Responses, p.Anthropic, p.Gemini}, opencode.GoSplit) {
		chat, anthropic = root+"/openai/v1", root+"/anthropic"
	}
	if p.Preset == "opencode-go" {
		// the preset's own URLs, saved before Go's docs named one per API
		for _, f := range []struct {
			have *string
			to   string
		}{{&p.Chat, opencode.OpenCodeGoChat}, {&p.Responses, opencode.OpenCodeGoChat}, {&p.Anthropic, opencode.OpenCodeGoAnthropic}} {
			if opencode.GoOld[strings.ToLower(*f.have)] {
				*f.have = f.to
			}
		}
		if strings.EqualFold(p.Gemini, "https://opencode.ai/inference/go/v1") {
			p.Gemini = opencode.OpenCodeGoGemini
		}
		root, catalogID = opencode.Root(cmp.Or(p.Chat, p.Responses, p.Anthropic, p.Gemini))
		if strings.HasSuffix(root, "/inference/go") {
			chat, anthropic = root+"/openai/v1", root+"/anthropic"
		}
	}
	p.Chat = cmp.Or(p.Chat, chat)
	p.Responses = cmp.Or(p.Responses, chat)
	p.Anthropic = cmp.Or(p.Anthropic, anthropic)
	p.Gemini = cmp.Or(p.Gemini, opencode.Gemini(root))
	p.Catalog = cmp.Or(p.Catalog, catalogID)
}

// openCodeCatalogs are the models.dev providers that say which API a model
// of OpenCode's gateway is served on: the list of the gateway its URL is
// at (Go's for Go, Zen's for Zen) alone, whatever catalog the provider was
// saved with — the two serve one model on different APIs (MiniMax M2.7 on
// Messages at Go, on chat at Zen) — or, at another path, its own.
func (p Provider) openCodeCatalogs() []string {
	for _, u := range []string{p.Chat, p.Responses, p.Anthropic, p.Gemini} {
		if _, id := opencode.Root(u); id != "" {
			return []string{id}
		}
	}
	return p.Catalogs()
}

// NamedOnlyOn is whether p serves on proto only the models its list names
// that API for, so that one it names none for isn't asked there:
// OpenCode's Gemini API, which serves the Gemini models alone (each of
// OpenCode's models is served on one API family, its inference docs say).
// The rest are asked on chat, Responses or Messages, as before it had a
// Gemini URL (#2168).
func (p Provider) NamedOnlyOn(proto Protocol) bool { return proto == Gemini && p.IsOpenCode() }
