package gateway

import (
	"bytes"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/grok"
)

// A tool whose parameters are an anyOf, oneOf or allOf at the root, as
// Codex desktop's codex_app automation_update is, is turned away by xAI's
// models wherever they are served ("tool parameter root must be an object
// type", #1271: Grok on a relay's key or xAI's own API, not only the Grok
// subscription, whose requests grokBody folds) and by Anthropic's
// ("input_schema does not support oneOf, allOf, or anyOf at the top
// level", #646) behind a relay's Chat API, and by OpenAI's API and any
// upstream that validates tools as it does ("schema must have type
// 'object' and not have 'oneOf'/'anyOf'/'allOf'/'enum'/'const'/'not' at
// the top level", #1493; for a root with no type, "schema must be a JSON
// Schema of 'type: "object"', got 'type: "None"'"). xAI's own API gets
// such a tool folded to an object root (provider.ObjectRoot) from the
// start; any other upstream that refuses one is asked once more with them
// folded, and so from then on for that model. An Anthropic Messages body is
// folded from the start for every upstream, as one translated to Messages
// is (wire.ObjectSchema): a client that speaks Messages itself (ZCode, Claude
// Code) had its tools sent as they came, and Claude behind Zed's
// subscription refused every request whose tools had a oneOf at a root.

// rootUnionRefusal is an upstream refusing a tool's parameters for a
// union at their root.
var rootUnionRefusal = lazyre.New(`(?i)tool parameter root must be an object type|does not support oneOf, allOf, or anyOf at the top level|schema must have type .object. and not have .oneOf.|schema must be a JSON Schema of .type: \\?"object\\?".`)

// rootUnionRefused is how unfit remembers model refusing one.
func rootUnionRefused(model string) string { return "root union\x00" + model }

// foldsRoots reports whether p's requests for model go with their tools'
// parameters folded to an object root.
func (s *Server) foldsRoots(p provider.Provider, model string, proto provider.Protocol) bool {
	return proto == provider.Anthropic || p.VendorHost() == "api.x.ai" || !s.fits(p.ID, rootUnionRefused(model), proto)
}

// objectRootsBody is a Chat, Responses or Messages body whose function
// tools' parameters (a Messages tool's input_schema) have an object root,
// and whether any was changed.
func objectRootsBody(proto provider.Protocol, body []byte) ([]byte, bool) {
	if (proto != provider.Chat && proto != provider.Responses && proto != provider.Anthropic) || !fastjson.BodyHas(body, `Of"`) {
		return body, false
	}
	changed := false
	out := fastjson.RewriteTopMember(body, "tools", func(raw []byte) ([]byte, bool) {
		if !toolsFold(proto, raw) {
			return nil, false
		}
		var tools []any
		if fastjson.DecodeNumbers(raw, &tools) != nil || !foldTools(proto, tools) {
			return nil, false
		}
		encoded, err := fastjson.MarshalPlain(tools)
		changed = err == nil
		return encoded, changed
	})
	return out, changed
}

// toolsFold peeks at the schema roots foldTools reads. It skips descriptions,
// properties and other nested values without allocating or decoding them.
func toolsFold(proto provider.Protocol, tools []byte) bool {
	if len(tools) == 0 || tools[0] != '[' {
		return false
	}
	key := "parameters"
	switch proto {
	case provider.Anthropic:
		key = "input_schema"
	case provider.Chat:
		key = "function"
	}
	fold := false
	fastjson.EachElement(tools, func(tool []byte) bool {
		if tool[0] != '{' {
			return true
		}
		var typ, nested, schema []byte
		fastjson.EachMember(tool, func(k, v []byte) bool {
			switch {
			case fastjson.KeyIs(k, key):
				schema = v
			case proto == provider.Responses && fastjson.KeyIs(k, "type"):
				typ = v
			case proto == provider.Responses && fastjson.KeyIs(k, "tools"):
				nested = v
			}
			return true
		})
		if fastjson.StringIs(typ, "namespace") {
			fold = toolsFold(proto, nested)
			return !fold
		}
		if proto == provider.Chat && len(schema) > 0 && schema[0] == '{' {
			schema, _ = fastjson.MemberOf(schema, "parameters")
		}
		fold = len(schema) > 0 && schema[0] == '{' && rootFolds(schema)
		return !fold
	})
	return fold
}

// rootFolds matches grok.ObjectRoot's early return for an object with no
// root union. The last type wins, just as it does in the decoded map.
func rootFolds(schema []byte) bool {
	object, union := false, false
	fastjson.EachMember(schema, func(k, v []byte) bool {
		switch {
		case fastjson.KeyIs(k, "type"):
			object = fastjson.StringIs(v, "object")
		case fastjson.KeyIs(k, "anyOf"), fastjson.KeyIs(k, "oneOf"), fastjson.KeyIs(k, "allOf"):
			union = true
		}
		return !union
	})
	return !object || union
}

// foldTools folds the parameters of the function tools among tools, a
// namespace's included, and reports whether it changed any.
func foldTools(proto provider.Protocol, tools []any) bool {
	changed := false
	for _, t := range tools {
		tm, _ := t.(map[string]any)
		if tm == nil {
			continue
		}
		if proto == provider.Responses && tm["type"] == "namespace" {
			nested, _ := tm["tools"].([]any)
			if foldTools(proto, nested) {
				changed = true
			}
			continue
		}
		if proto == provider.Anthropic {
			// a client tool; a server tool (web_search_…) has a type and
			// no input_schema
			if ps, _ := tm["input_schema"].(map[string]any); ps != nil && grok.ObjectRoot(ps) {
				changed = true
			}
			continue
		}
		fn := tm
		if proto == provider.Chat {
			fn, _ = tm["function"].(map[string]any)
		}
		if ps, _ := fn["parameters"].(map[string]any); ps != nil && grok.ObjectRoot(ps) {
			changed = true
		}
	}
	return changed
}

// objectRootsReq is a translated request whose tools' schemas have an
// object root, and whether any was changed.
func objectRootsReq(req *Request) (*Request, bool) {
	var tools []ir.Tool
	for i, t := range req.Tools {
		s := wire.ObjectSchema(t.Schema)
		if bytes.Equal(s, t.Schema) {
			continue
		}
		if tools == nil {
			tools = append([]ir.Tool(nil), req.Tools...)
		}
		tools[i].Schema = s
	}
	if tools == nil {
		return req, false
	}
	r := *req
	r.Tools = tools
	return &r, true
}
