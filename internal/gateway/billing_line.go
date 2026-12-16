package gateway

import (
	"bytes"
	"encoding/json"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
)

// Claude Code begins its system prompt with a billing line, a block of its
// own: x-anthropic-billing-header: cc_version=…; cc_entrypoint=…; cch=…;
// whose cch changes every turn. It is for Anthropic; any other vendor's
// model reads it as the prompt's first words, so its prefix cache
// (DeepSeek's, behind Command Code's plan) missed from the first byte on
// every turn: 4% of a day's input read from the cache, against 96–99%
// without the line (#1600, justrun1983). It goes on only to a Claude model
// asked on Anthropic's Messages API (Anthropic's own, a relay's, Bedrock's),
// as Claude Code sent it. The Claude subscription's run sends its own
// (claude.WithoutBillingHeader), and another magpie decides for the provider it
// picks.
//
// A Gemini CLI sign-in goes without it too: Code Assist was sent it as
// Gemini's first system words, so Gemini's implicit cache, which needs the
// same prefix, read nothing on any turn in Claude Code (niyezaimenglima on
// X: "缓存命中是0"). Every other Code Assist route is handed it as before.
// The built-in Antigravity account's cloak leaves it out on the way
// (antigravityCloak), and its refusal is told against the system as
// written, line and all (antigravity.TurnsAway, #666). A plugin's request is
// the plugin's: Antigravity's, agy-cli's and Zed's cloaks match the line to
// the end of its line, which takes Claude Code's identity sentence after
// it, so with the line cut here that sentence reached Antigravity, and it
// answered the 429 it gives Claude Code's prompt.

// billingLine is a system block that is the billing line and nothing else.
var billingLine = lazyre.New(`^x-anthropic-billing-header:(\s*[A-Za-z_]+=[^;\s]*;)*\s*$`)

const billingHeader = "x-anthropic-billing-header:"

// keepsBillingLine says whether a request for model (upModel, the
// vendor's name for it) asked on to keeps Claude Code's billing line: a
// Claude model on Anthropic's Messages API.
func keepsBillingLine(to provider.Protocol, model, upModel string) bool {
	return to == provider.Anthropic && (wire.AnthropicModel.MatchString(model) || wire.AnthropicModel.MatchString(upModel))
}

// dropsBillingLine says whether p's request for model asked on to goes
// without the billing line.
func dropsBillingLine(p provider.Provider, to provider.Protocol, model, wire string) bool {
	if to == provider.CodeAssist {
		return accountAgent(p) == "gemini"
	}
	return !p.IsRemoteMagpie() && !keepsBillingLine(to, model, wire)
}

// withoutBillingLine is an Anthropic Messages body without Claude Code's
// billing line in its system: a block that is the line is left out, and the
// line at the start of the first block or of a system string is cut from
// it. Everything else goes as it was sent, byte for byte; a body without
// the line is body itself.
func withoutBillingLine(body []byte) []byte {
	if !fastjson.BodyHas(body, billingHeader) {
		return body
	}
	sys := fastjson.TopView(body, "system")
	if sys.Index <= 0 || sys.IsArray() && !gjson.Valid(sys.Raw) {
		return body
	}
	out, changed := systemWithoutBilling(sys)
	if !changed {
		return body
	}
	if out == nil {
		return fastjson.WithoutTopMember(body, "system")
	}
	return fastjson.Spliced(body, sys, out)
}

// systemWithoutBilling reads a valid system value in place. A nil result
// with changed set means every block was a billing line.
func systemWithoutBilling(sys gjson.Result) (out []byte, changed bool) {
	switch {
	case sys.Type == gjson.String:
		cut := claude.WithoutBillingHeader(sys.Str)
		if cut == sys.Str {
			return nil, false
		}
		return billingJSON(cut), true
	case sys.IsArray():
		out = make([]byte, 0, len(sys.Raw))
		out = append(out, '[')
		first := true
		sys.ForEach(func(_, block gjson.Result) bool {
			raw := block.Raw
			var replacement []byte
			text := gjson.Get(raw, "text")
			if gjson.Get(raw, "type").Str == "text" && text.Type == gjson.String {
				if billingLine.MatchString(text.Str) {
					changed = true
					first = false
					return true
				}
				if first && text.Index > 0 {
					if cut := claude.WithoutBillingHeader(text.Str); cut != text.Str {
						replacement = billingJSON(cut)
						changed = true
					}
				}
			}
			first = false
			if len(out) > 1 {
				out = append(out, ',')
			}
			if replacement == nil {
				out = append(out, raw...)
			} else {
				out = append(out, raw[:text.Index]...)
				out = append(out, replacement...)
				out = append(out, raw[text.Index+len(text.Raw):]...)
			}
			return true
		})
		if !changed {
			return nil, false
		}
		if len(out) == 1 {
			return nil, true
		}
		return append(out, ']'), true
	}
	return nil, false
}

// billingJSON is s as a JSON string, with <, > and & as they are.
func billingJSON(s string) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}
