package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

func streamOf(body []byte) bool {
	var v struct {
		Stream bool `json:"stream"`
	}
	fastjson.Decode(body, &v)
	return v.Stream
}

// decodeRequest requires one complete JSON object before fields are rewritten
// or a request is routed. In particular, null is not an empty object.
func decodeRequest(body []byte, dst any) error {
	body = bytes.TrimSpace(body)
	if len(body) == 0 || body[0] != '{' {
		return errors.New("invalid request: expected a JSON object")
	}
	if err := fastjson.Decode(body, dst); err != nil {
		return fmt.Errorf("invalid request: %w", err)
	}
	return nil
}

func validateModel(model string) (string, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		return "", errors.New("invalid request: model must be a nonempty string")
	}
	if p, m, ok := strings.Cut(model, "/"); ok && (p == "" || m == "") {
		return "", errors.New("invalid request: expected provider/model with both parts nonempty")
	}
	if real, ok := provider.ClaudeUndashed(model); ok {
		// Claude Code is given a dotted Claude id with dashes, which it
		// otherwise reads as Claude Opus 4 (provider.ClaudeSpelled)
		return real, nil
	}
	// a found group's auto/<model> as group/auto-<slug>, the one id its
	// key limits, routing, stats and usage rows know it by
	return provider.CanonicalRef(unflat(model)), nil
}

// unflat is the catalog id a flat one stands for (provider.Unflat): MiniMax
// Code asks for "bb-codex~gpt-6.1-sol", as its SubAgents can't name a model
// with a slash in it (#1387). The request goes on as the catalog id, so its
// key's models, its routing, the middleware and the usage row see that. An
// id that resolves as it is stays as it is.
func unflat(id string) string {
	if !strings.Contains(id, provider.FlatSep) || strings.Contains(id, "/") {
		return id
	}
	if _, _, ok := provider.Resolve(id); ok {
		return id
	}
	if real, ok := provider.Unflat(id); ok {
		return real
	}
	return id
}

// requestModel checks the envelope without restricting vendor-specific fields.
// Only a model with surrounding whitespace needs its body rewritten.
func requestModel(body []byte) ([]byte, string, error) {
	var q struct {
		Model string `json:"model"`
	}
	if err := decodeRequest(body, &q); err != nil {
		return nil, "", err
	}
	model, err := validateModel(q.Model)
	if err != nil {
		return nil, "", err
	}
	if model != q.Model {
		// only the model changes: a map written again sorted the agent's
		// fields, escaped its <, > and &, and copied the body twice over
		body = fastjson.WithModel(body, model)
	}
	return body, model, nil
}

func modelOf(body []byte) string {
	var v struct {
		Model string `json:"model"`
	}
	fastjson.Decode(body, &v)
	return v.Model
}

func rewriteModelHeld(body []byte, model string) ([]byte, func()) {
	out, release, _ := rewriteModelHeldCut(body, model, modelCuts{})
	return out, release
}

func rewriteModelHeldCut(body []byte, model string, cuts modelCuts) ([]byte, func(), bool) {
	if cuts != (modelCuts{}) && len(body) >= fastjson.MemoMin {
		if valid, members := fastjson.LongBody(body); valid && members != nil {
			if out, pre, billed := modelWithCuts(body, members, model, cuts); pre != nil {
				return out, fastjson.HoldScoped(out, pre), billed
			}
		}
	}
	out, pre := fastjson.WithModelLong(body, model, true)
	if pre == nil {
		return out, nil, false
	}
	return out, fastjson.HoldScoped(out, pre), false
}

// rewriteModelAndThinkingOffHeld applies fastjson.WithModel and wire.ThinkingOffUnlessAsked
// in a single allocation when body is a held long JSON object that needs both.
func rewriteModelAndThinkingOffHeld(body []byte, model string) ([]byte, func()) {
	out, release, _ := rewriteModelAndThinkingOffHeldCut(body, model, modelCuts{})
	return out, release
}

func rewriteModelAndThinkingOffHeldCut(body []byte, model string, cuts modelCuts) ([]byte, func(), bool) {
	if len(body) < fastjson.MemoMin {
		if out, ok := rewriteModelAndThinkingOffShort(body, model); ok {
			return out, nil, false
		}
	} else {
		valid, members := fastjson.LongBody(body)
		if valid && members != nil {
			lead := fastjson.SkipSpace(body, 0)
			raw := body[lead:]
			modelIdx := -1
			hasThinking := false
			for i, m := range members {
				k := raw[m.K0:m.K1]
				if modelIdx < 0 && fastjson.KeyIs(k, "model") {
					modelIdx = i
				} else if fastjson.KeyIs(k, "thinking") {
					hasThinking = true
				}
			}
			if !hasThinking && modelIdx >= 0 {
				m := members[modelIdx]
				val := raw[m.V0:m.V1]
				if len(val) >= 2 && val[0] == '"' {
					if s, ok := fastjson.StringBytes(val); ok && string(s) == model {
						out, release := wire.ThinkingOffUnlessAskedHeld(body)
						return out, release, false
					}
					b := bytes.TrimRight(body, " \t\r\n")
					if len(b) >= 2 && b[len(b)-1] == '}' {
						name, _ := json.Marshal(model)
						idx := lead + m.V0
						needComma := len(members) > 0
						extra := len(wire.ThinkingOffSuffix)
						if needComma {
							extra++
						}
						out := make([]byte, 0, len(b)-1-len(val)+len(name)+extra)
						out = append(out, b[:idx]...)
						out = append(out, name...)
						out = append(out, b[idx+len(val):len(b)-1]...)
						if needComma {
							out = append(out, ',')
						}
						kStart := len(out)
						out = append(out, wire.ThinkingOffSuffix...)
						shifted := fastjson.ShiftSpans(members, m.V0, len(val), len(name))
						ks := kStart - lead
						ke := ks + len(`"thinking"`)
						vs := ke + 1
						ve := len(out) - 1 - lead
						shifted = append(shifted, fastjson.Span{K0: ks, K1: ke, V0: vs, V1: ve})
						return out, fastjson.HoldScoped(out, &fastjson.LongFacts{N: len(out), Valid: true, Members: shifted}), false
					}
				}
			}
		}
	}
	return rewriteModelHeldCut(body, model, cuts)
}

// rewriteModelAndThinkingOffShort is the same for a body short of
// fastjson.MemoMin, most requests: the two rewrites in turn each copied the
// whole body, this copies it once. ok is false when it can't tell the
// result would be byte for byte theirs; the caller then does them in
// turn. Neither holds a short body, so there is nothing to release.
func rewriteModelAndThinkingOffShort(body []byte, model string) ([]byte, bool) {
	// as fastjson.WithModelLong reads a short body
	v := fastjson.TopGet(body, "model")
	if v.Type != gjson.String || v.Index <= 0 || v.Str == model || !fastjson.Valid(body) {
		return nil, false
	}
	// as thinkingOffWithLong does
	if _, found, ok := fastjson.TopMember(body, "thinking"); !ok || found {
		return nil, false
	}
	b := bytes.TrimRight(body, " \t\r\n")
	end := v.Index + len(v.Raw)
	if len(b) < 2 || b[len(b)-1] != '}' || end > len(b)-1 {
		return nil, false
	}
	name, _ := json.Marshal(model)
	// the model's member is there, so the object is never empty: a comma
	out := make([]byte, 0, len(b)-len(v.Raw)+len(name)+len(wire.ThinkingOffSuffix))
	out = append(out, b[:v.Index]...)
	out = append(out, name...)
	out = append(out, b[end:len(b)-1]...)
	out = append(out, ',')
	return append(out, wire.ThinkingOffSuffix...), true
}

// developerAsSystem turns "developer" messages into "system" ones. Agents
// such as Pi send the developer role to reasoning models, which OpenAI
// accepts, but other Chat Completions backends (DeepSeek among them) reject
// the whole request; every backend accepts system, OpenAI included.
func developerAsSystem(body []byte) []byte {
	if !fastjson.BodyHas(body, `"developer"`) {
		return body
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return body
	}
	msgs, _ := m["messages"].([]any)
	changed := false
	for _, v := range msgs {
		if msg, ok := v.(map[string]any); ok && msg["role"] == "developer" {
			msg["role"] = "system"
			changed = true
		}
	}
	if !changed {
		return body
	}
	out, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return out
}
