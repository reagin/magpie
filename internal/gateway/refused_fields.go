package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// refusesField recognizes a vendor turning a request away for a field it
// doesn't take — Gemini's "Unknown name", Mistral's extra_forbidden,
// Groq's "unsupported" — by the field's name in the error.
func refusesField(status int, body []byte, field string) bool {
	return badRequest(status) && fastjson.BodyHas(body, field)
}

// hourMarksRefused is an upstream that turned away the hour-long cache
// marks magpie adds (Request.hourMarks), as remembered in unfit.
const hourMarksRefused = "cache_control.ttl"

// hourMarksRefusal is a 400 over a cache mark's ttl: a relay that knows no
// ttl, or a 1h mark after a 5m one.
func hourMarksRefusal(status int, b []byte) bool {
	return badRequest(status) && fastjson.BodyHas(b, "ttl") && fastjson.BodyHas(b, "cache_control")
}

// tierValueRefused is an upstream turning a request away over its service
// tier, the field or its value: OpenAI's "Invalid service_tier argument",
// a relay's param "service_tier", "priority is not available for this
// model". Only a 400 or 422 that names the tier, and no other field's
// error: a refusal of anything else is not asked again for it (#8107).
func tierValueRefused(status int, b []byte) bool {
	if !badRequest(status) {
		return false
	}
	var fault any
	if fastjson.Decode(b, &fault) != nil {
		return tierWordsRefused(string(b))
	}
	return tierFault(fault)
}

func tierFault(fault any) bool {
	switch v := fault.(type) {
	case string:
		return tierWordsRefused(v)
	case []any:
		return slices.ContainsFunc(v, tierFault)
	case map[string]any:
		// a validation error located at a field (FastAPI's loc) is that
		// field's, and one naming another as its param is the other's
		if loc, ok := v["loc"].([]any); ok && len(loc) > 0 {
			return slices.Contains(loc, any(tierField))
		}
		param, _ := v["param"].(string)
		if param != "" && param != tierField {
			return false
		}
		if param == tierField || v["code"] == "invalid_service_tier" {
			return true
		}
		for _, key := range []string{"error", "message", "detail", "details", "errors", "description"} {
			if tierFault(v[key]) {
				return true
			}
		}
	}
	return false
}

// tierWordsRefused is an error message that says the service tier was
// turned away, the field or its value named beside a refusal's words.
func tierWordsRefused(msg string) bool {
	return tierRefusedWords.MatchString(msg)
}

var tierRefusedWords = lazyre.New(`(?i)(?:\b(?:invalid|unsupported|unknown|unrecognized)\s+(?:value\s+for\s+)?['"\x60]?service[_ ]tier\b|\bservice[_ ]tier['"\x60]?\s*(?:argument|parameter|field|value)?\s*(?:\(?['"\x60]?[a-z]+['"\x60]?\)?\s*)?(?:is\s+|was\s+)?(?:invalid|unsupported|not\s+supported|not\s+available|not\s+allowed|not\s+permitted)\b|['"\x60](?:priority|fast)['"\x60]\s+(?:is\s+)?(?:not\s+(?:supported|available|allowed)|unsupported|invalid)\b[^.\n]{0,40}\b(?:tier|service[_ ]tier)\b|(?:service[_ ]tier|服务等级|服务层级)\s*(?:参数|字段)?\s*(?:无效|不支持|不可用|不允许))`)

// tierField is the client's service tier as a request carries it upstream
// (Request.Tier); a provider that refused it is remembered under it in unfit.
const tierField = "service_tier"

// optionalFields are request fields OpenAI's APIs (or an agent's own
// vendor, Kimi's and Qwen's thinking switches) take that a request does
// without: an upstream that refuses one by name is asked again without it.
var optionalFields = []string{"store", "metadata", tierField, cacheKeyField, "prompt_cache_retention",
	"prompt_cache_options", "safety_identifier", "stream_options", "parallel_tool_calls", "verbosity", "thinking", "enable_thinking"}

// refusedOptional lists optional fields an upstream explicitly rejects as
// unsupported. An invalid value must reach the client without dropping the
// field or caching it as unsupported for later requests.
func refusedOptional(status int, msg, body []byte) []string {
	return refusedFields(status, msg, body, optionalFields)
}

// samplingFields are the sampling parameters a model can turn away by
// name, as Copilot's Auto pick does: "Unsupported parameter: 'temperature'
// is not supported with this model." (plugins#2053, AlanWu-lab). Where an
// optional field is remembered for the whole provider, one of these is
// remembered for the model alone (samplingFieldRefused): Copilot's Claude
// models take temperature, its GPT ones don't.
var samplingFields = []string{"temperature", "top_p"}

// refusedSampling lists the sampling fields an upstream turned body away
// for as unsupported, read as refusedOptional reads the optional ones: a
// value's refusal ("'1.5' is not supported for 'temperature'") is not
// one. A field the model takes at its default value alone ("Only the
// default (1) value is supported") is: without it the model runs at that
// default (onlyDefaultRefused).
func refusedSampling(status int, msg, body []byte) []string {
	out := refusedFields(status, msg, body, samplingFields)
	for _, f := range onlyDefaultRefused(status, msg, body) {
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// samplingFieldRefused is the name a model's refusal of a sampling field
// is remembered under in unfit, at the reasoning the turn asked for
// (samplingClass): OpenAI's reasoning models take it at effort none.
func samplingFieldRefused(field, model, class string) string {
	return "sampling " + field + "\x00" + model + "\x00" + class
}

// samplingTurnedAway lists the sampling fields model turned away on the
// provider before, on whichever API, at a turn of class's reasoning: the
// field is the model's, not the API's.
func (s *Server) samplingTurnedAway(providerID, model, class string) []string {
	var out []string
	for _, f := range samplingFields {
		for _, proto := range []provider.Protocol{provider.Chat, provider.Responses, provider.Anthropic} {
			if !s.fits(providerID, samplingFieldRefused(f, model, class), proto) {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

// refusedFields lists those of fields that body carries and the upstream
// explicitly rejects as unsupported.
func refusedFields(status int, msg, body []byte, fields []string) []string {
	if !badRequest(status) {
		return nil
	}
	var m map[string]json.RawMessage
	if fastjson.Decode(body, &m) != nil {
		return nil
	}
	var fault any
	if fastjson.Decode(msg, &fault) != nil {
		fault = string(msg)
	}
	var out []string
	for _, f := range fields {
		if _, ok := m[f]; !ok {
			continue
		}
		if unsupportedOptionalField(fault, f) {
			out = append(out, f)
		}
	}
	return out
}

var unknownOptionalField = lazyre.New("(?i)\\b(?:unknown (?:name|field|parameter)|unsupported (?:parameter|field|property|argument)|unrecognized (?:request )?(?:argument|parameter)(?: supplied)?):?\\s*['\"\\x60]([a-z_]+)['\"\\x60]")

var unquotedUnsupportedOptionalField = lazyre.New("(?i)\\bunsupported (?:parameter|field|property|argument):\\s*([a-z_]+)\\b")

// chineseRefusedOptionalField is a relay refusing a field in Chinese:
// 基元律动's "未知请求字段：prompt_cache_retention" (ldl123292 on X).
var chineseRefusedOptionalField = lazyre.New("(?:未知|未识别|不支持|不允许|无效)(?:的)?(?:请求)?(?:字段|参数|属性)\\s*[:：]?\\s*['\"\\x60「“]?([a-z_]+)")

var rejectedOptionalField = lazyre.New("(?i)(?:^|\\b(?:parameter|field|property|argument)\\s+)['\"\\x60]([a-z_]+)['\"\\x60]\\s+(?:is\\s+)?(?:unsupported|not supported)\\b")

// leadingRejectedOptionalField is a message that starts with the field's
// bare name: OpenAI's "prompt_cache_options is not supported on this
// model" (#2154). Only at the start, so a field named further on, in an
// echo of the input, is not taken for it.
var leadingRejectedOptionalField = lazyre.New("(?i)^\\s*([a-z_]+)\\s+is\\s+(?:unsupported|not supported)\\b")

// valueRejectedForField is a vendor naming the field after the value it
// turned away: litellm's "'priority' is not supported for 'service_tier'
// on this model" (#3978). The name after "for" is what separates this
// from a value's refusal ("... is not supported with this model"),
// which reaches the client as it came. Read for the service tier alone:
// another field's value named so is that value's refusal (#9114).
var valueRejectedForField = lazyre.New("(?i)['\"\\x60][^'\"\\x60]{0,64}['\"\\x60]\\s+is\\s+(?:unsupported|not supported)\\s+for\\s+['\"\\x60]([a-z_]+)['\"\\x60]")

// unsupportedFieldList is a vendor naming one or more fields it won't take
// after a colon: Poe's "This bot does not support these request fields:
// google" (#7821), or NVIDIA NIM's "Unsupported parameter(s)" (#6132).
var unsupportedFieldList = lazyre.New("(?i)\\b(?:does not support (?:this|these) (?:request )?(?:field|fields|parameter|parameters|property|properties|argument|arguments)|unsupported parameter(?:s|\\(s\\)))\\s*:\\s*((?:['\"\\x60][a-z_]+['\"\\x60]|[a-z_]+)(?:\\s*,\\s*(?:['\"\\x60][a-z_]+['\"\\x60]|[a-z_]+))*)(?:\\s|$|[.;](?:\\s|$))")

func unsupportedOptionalField(fault any, field string) bool {
	switch v := fault.(type) {
	case string:
		// A proxy can embed the vendor's JSON error in prose. Prefer its
		// structure to text matching, which could mistake an input echo
		// or a different parameter's error for a refusal.
		rest := v
		for {
			i := strings.IndexAny(rest, "{[")
			if i < 0 {
				break
			}
			var inner any
			dec := json.NewDecoder(strings.NewReader(rest[i:]))
			if dec.Decode(&inner) != nil {
				// not JSON there ([HTTP 400]): look on past the bracket
				rest = rest[i+1:]
				continue
			}
			if hasOptionalErrorObject(inner) {
				return unsupportedOptionalField(inner, field)
			}
			// [400] can be a status prefix. Look past it for a JSON
			// error object before falling back to the original prose.
			rest = rest[i+int(dec.InputOffset()):]
		}
		for _, match := range unknownOptionalField.FindAllStringSubmatchIndex(v, -1) {
			if v[match[2]:match[3]] != field {
				continue
			}
			// Gemini names a nested field with "at 'path'"; only an
			// absent or empty path identifies a top-level request field.
			tail := strings.ToLower(strings.TrimSpace(v[match[1]:]))
			if strings.HasPrefix(tail, "at ") && !strings.HasPrefix(tail, "at '':") && !strings.HasPrefix(tail, "at \"\":") {
				continue
			}
			return true
		}
		for _, match := range unquotedUnsupportedOptionalField.FindAllStringSubmatch(v, -1) {
			if match[1] == field {
				return true
			}
		}
		for _, match := range chineseRefusedOptionalField.FindAllStringSubmatch(v, -1) {
			if match[1] == field {
				return true
			}
		}
		for _, match := range rejectedOptionalField.FindAllStringSubmatch(v, -1) {
			if match[1] == field {
				return true
			}
		}
		// Only the tier: the request does without one and a provider that
		// turns away its value serves none (#3978). Any other field's
		// value ("'1.5' is not supported for 'temperature'", #9114) is
		// the value's refusal, and another value of it is still taken.
		if field == tierField {
			for _, match := range valueRejectedForField.FindAllStringSubmatch(v, -1) {
				if match[1] == field {
					return true
				}
			}
		}
		for _, match := range unsupportedFieldList.FindAllStringSubmatchIndex(v, -1) {
			// A named location concerns a nested field, not the root field.
			if tail := strings.ToLower(strings.TrimSpace(v[match[1]:])); strings.HasPrefix(tail, "at ") {
				continue
			}
			for f := range strings.SplitSeq(v[match[2]:match[3]], ",") {
				if strings.Trim(strings.TrimSpace(f), "'\"`") == field {
					return true
				}
			}
		}
		if match := leadingRejectedOptionalField.FindStringSubmatch(v); match != nil && match[1] == field {
			return true
		}
	case []any:
		for _, item := range v {
			if unsupportedOptionalField(item, field) {
				return true
			}
		}
	case map[string]any:
		if v["type"] == "extra_forbidden" {
			loc, _ := v["loc"].([]any)
			return len(loc) == 1 && loc[0] == field || len(loc) == 2 && loc[0] == "body" && loc[1] == field
		}
		// A located validation error concerns the value, not support for
		// the top-level field. Never inspect its input echo.
		if _, located := v["loc"]; located {
			return false
		}
		if v["code"] == "unsupported_value" || v["type"] == "unsupported_value" {
			return false
		}
		param, _ := v["param"].(string)
		if param != "" && param != field {
			return false
		}
		if v["code"] == "unsupported_parameter" && param == field {
			return true
		}
		for _, key := range []string{"error", "message", "detail", "details", "errors", "description", "metadata", "raw"} {
			if unsupportedOptionalField(v[key], field) {
				return true
			}
		}
	}
	return false
}

func hasOptionalErrorObject(fault any) bool {
	switch v := fault.(type) {
	case map[string]any:
		return true
	case []any:
		for _, item := range v {
			if hasOptionalErrorObject(item) {
				return true
			}
		}
	}
	return false
}

// withoutRefused leaves out of body the optional fields the provider has
// refused on proto before.
func (s *Server) withoutRefused(providerID string, proto provider.Protocol, body []byte) []byte {
	var drop []string
	for _, f := range optionalFields {
		if !s.fits(providerID, f, proto) {
			drop = append(drop, f)
		}
	}
	if len(drop) > 0 {
		body = withoutFields(body, drop...)
	}
	if proto != provider.Chat {
		return body
	}
	var ms []string
	for _, f := range wire.MessageReasoning {
		if !s.fits(providerID, messageField(f), proto) {
			ms = append(ms, f)
		}
	}
	return wire.WithoutMessageReasoning(body, ms)
}

// messageField is the name a field of a request's messages is remembered
// under in unfit once a provider has refused it.
func messageField(f string) string { return "messages[]." + f }

// refusedInMessages lists the thinking fields (wire.MessageReasoning) an
// upstream turned a Chat request away for where its messages carry them:
// extra_forbidden located in the messages, as Mistral's loc ["body",
// "messages",2,"assistant","reasoning_content"] (#494), or one named at a
// message's position, as Kimi's validator (and a relay in front of it)
// names it: "the reasoning_details at position 2 entry 0 must not contain
// streaming index" (#1765).
func refusedInMessages(status int, msg, body []byte) []string {
	if !badRequest(status) {
		return nil
	}
	if m := fieldAtPosition.FindSubmatch(msg); m != nil {
		if f := string(m[1]); fastjson.BodyHas(body, `"`+f+`"`) {
			return []string{f}
		}
	}
	var fault any
	if i := bytes.IndexByte(msg, '{'); i < 0 || fastjson.Decode(msg[i:], &fault) != nil {
		return nil
	}
	var out []string
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case []any:
			for _, x := range v {
				walk(x)
			}
		case map[string]any:
			if loc, _ := v["loc"].([]any); v["type"] == "extra_forbidden" && len(loc) >= 2 {
				if loc[0] == "body" {
					loc = loc[1:]
				}
				f, _ := loc[len(loc)-1].(string)
				if loc[0] == "messages" && slices.Contains(wire.MessageReasoning, f) && !slices.Contains(out, f) &&
					fastjson.BodyHas(body, `"`+f+`"`) {
					out = append(out, f)
				}
				return
			}
			for _, x := range v {
				walk(x)
			}
		}
	}
	walk(fault)
	return out
}

// fieldAtPosition is Kimi's refusal of a thinking field in a message.
var fieldAtPosition = lazyre.New(`\bthe (reasoning_details|reasoning_content|reasoning) at position \d+\b`)

// badRequest is a status an upstream refuses a request's contents with.
func badRequest(status int) bool {
	return status == http.StatusBadRequest || status == http.StatusUnprocessableEntity
}

// wrongEndpoint is catalog.WrongEndpoint, whose words a model's test
// reads too (#3766).
func wrongEndpoint(status int, body []byte) bool { return catalog.WrongEndpoint(status, body) }

// noChannelElsewhere is whether a relay said it has no channel for model on
// proto (catalog.NoChannel) while p speaks another API that may serve it. A
// relay with channels per API (New API) answers a GPT asked on its Anthropic
// URL so, and the request goes on to the next API, as for wrongEndpoint.
func (s *Server) noChannelElsewhere(p provider.Provider, model string, proto provider.Protocol, status int, body []byte) bool {
	return catalog.NoChannel(status, body) && slices.ContainsFunc(s.usable(p, model), func(o provider.Protocol) bool { return o != proto })
}

// wrongAPINote goes after an upstream's word that the model isn't served
// on the API it was asked on (wrongEndpoint), when no other API is left to
// ask: the URL asked, and the APIs the vendor's list serves the model on
// that the provider has no URL for, so "Model does not support this
// protocol" says which protocol, and what to set (#1215).
func wrongAPINote(p provider.Provider, model string, res *http.Response, body []byte) string {
	note := ""
	if res != nil && res.Request != nil && res.Request.URL != nil {
		u := *res.Request.URL
		u.RawQuery, u.User = "", nil
		note = " (asked at " + u.String()
	}
	paths := map[provider.Protocol]string{provider.Chat: "/v1/chat/completions", provider.Responses: "/v1/responses", provider.Anthropic: "/v1/messages"}
	var missing []string
	apis := p.APIs(model)
	if asksResponses(body) && !slices.Contains(apis, provider.Responses) {
		// the vendor's error names the API, where its list doesn't (#1308)
		apis = append(apis, provider.Responses)
	}
	for _, a := range apis {
		if paths[a] != "" && p.Base(a) == "" {
			missing = append(missing, paths[a])
		}
	}
	if len(missing) > 0 {
		if note == "" {
			note = " ("
		} else {
			note += "; "
		}
		note += model + " is served on " + strings.Join(missing, " or ") + ", which " + p.Name + " has no URL for"
	}
	if note != "" {
		note += ")"
	}
	return note
}

// asksResponses is an upstream's word that the model is served, or served
// with what was asked, on OpenAI's Responses API: where a provider has no
// URL for it, wrongAPINote says to set one.
func asksResponses(body []byte) bool {
	msg := strings.ToLower(string(failwords.Of(body)))
	for _, phrase := range []string{"requires responses", "use v1/responses", "use /v1/responses", "only supported in v1/responses", "only supported in /v1/responses", "改用 /v1/responses"} {
		if strings.Contains(msg, phrase) {
			return true
		}
	}
	return false
}
