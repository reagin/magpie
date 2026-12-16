package gateway

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/picture"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/copilot"
	"github.com/yetone/magpie/internal/provider/opencode"
)

// quotaWords are how vendors say "out of quota" or "slow down" when their
// status code doesn't: some answer 400 or 403 with it. AStudio's spent
// points (pointsSpent) too.
var quotaWords = lazyre.New(`(?i)quota|insufficient|balance|credit|billing|` + pointsSpent + `|out of budget|budget (exceeded|exhausted)|exceeded|rate.?limit|usage.?limit|limit.?reached|(?:hit|reached) your .*limit|limit.{0,24}resets|too many requests|overloaded|余额|额度|欠费|限流|频率|频繁|速率|套餐|用量|上限`)

// quotaSaid is whether an error's words, with no status to go by, say
// out of quota or slow down: quotaWords, unless they say the conversation
// is too long for the model, whose "context_length_exceeded" or "exceeds
// the maximum" holds quotaWords' "exceeded" (#1944).
func quotaSaid(msg string) bool {
	return quotaWords.MatchString(msg) && !tooLong(http.StatusBadRequest, msg) && !strings.Contains(msg, claude.TUIErrLead)
}

// unservedWords are how a vendor says the model isn't one it serves this
// key, or this way — words another provider, or key, may not answer with.
// provider.ModelUnserved owns them: a plugin's 401 that says them doesn't
// mark the account's sign-in either.
var unservedWords = provider.ModelUnserved

// modelRefused says the vendor turned the request away over its model
// alone — not one this key's plan, or this key, may use: SenseNova's 403
// "model is not available in the current token plan" for
// deepseek-v4.1-flash, while the same key serves deepseek-v4-flash
// (#1235). The key or account isn't at fault, so only its model rests,
// and its other models are asked as before. A refusal that also says
// quota, credit or a rate limit is about the account, and rests it.
func modelRefused(status int, body []byte) bool {
	if status >= 500 {
		// a relay pooling accounts says why each refused it in the last
		// one's words (poolLastError): when those are the model's, the
		// model is what the relay can't serve, not the key
		if m := poolLastError.FindSubmatch(wordsOf(body)); m != nil {
			return modelRefused(http.StatusNotFound, m[1])
		}
		return false
	}
	if modelRetired(status, body) {
		return true
	}
	switch status {
	case 400, 403, 404, 422:
	default:
		return false
	}
	// the words are matched decoded, too (#1669)
	body = wordsOf(body)
	return unservedWords.Match(body) && !quotaWords.Match(body) && !refusedWords.Match(body) && !zdrRefused(status, body)
}

// poolLastError is a relay that pools accounts (CLIProxyAPI) answering,
// once every account it has for the model refused, its 503
// "auth_unavailable: no auth available (providers=codex, model=gpt-6-sol;
// last upstream error: model_not_found: The 'gpt-6-sol' model is not
// supported when using Codex with a ChatGPT account.)" (Jray05343207 on
// X): its accounts are ChatGPT plans that lack the model, which the relay
// lists all the same. Read as the 503 it came with, it rested the whole
// key as an outage, with every model on it, and another provider of the
// model was never asked for it. The words after "last upstream error:"
// are the refusal itself.
var poolLastError = lazyre.New(`(?i)no auth available \(providers=[^;)"]*; last upstream error: ([^"\n]+)`)

// codeAssistModelMissing says a Google account's Code Assist — the
// Antigravity or Gemini CLI built-in's — answered 404 NOT_FOUND
// ("Requested entity was not found."). Its endpoint is the same for every
// model, so what isn't there is the model: one fetchAvailableModels lists
// that the account's plan doesn't serve (Packing1 on Discord: Argon on
// Google AI Pro). Only that model rests, on that account; its others are
// asked as before.
func codeAssistModelMissing(p provider.Provider, status int, body []byte) bool {
	if status != http.StatusNotFound || p.Account == nil || p.IsPlugin() {
		return false
	}
	if p.Account.Agent != "antigravity" && p.Account.Agent != "gemini" {
		return false
	}
	return fastjson.BodyHas(body, "NOT_FOUND") || fastjson.BodyHas(bytes.ToLower(body), "not found")
}

// retiredWords are how a vendor says the model is retired, though its
// list may still name it: OpenCode Zen's 410 {"type":"error","error":
// {"type":"ModelDeprecated","message":"Model exo-free has been
// deprecated."}} (MOMO on Discord), OpenAI's "The model … has been
// deprecated".
var retiredWords = lazyre.New(`(?i)"ModelDeprecated"|model_deprecated|model.{0,80}(has been|was|is now|is) (deprecated|retired|discontinued|decommissioned|sunset)`)

// modelRetired says the vendor turned the request away because the model
// is retired there: it leaves that provider's place in the lists
// (provider.Retire), only it rests, and another provider of it, or the
// group's next member, is asked. Not when it also says quota or credit.
func modelRetired(status int, body []byte) bool {
	switch status {
	case 400, 404, 410, 422:
	case 401:
		// OpenCode Zen's word for a model it serves no more, said with
		// its sign-in status: the key is good (a bad one is AuthError)
		return zenModelGone.Match(body)
	default:
		return false
	}
	// the safety filter turning the request away (#3274) is about the
	// request, whatever its message says of the model
	if _, refused := policyRefusal(body); refused {
		return false
	}
	// the words are matched decoded, too (#1669)
	body = wordsOf(body)
	if quotaWords.Match(body) {
		return false
	}
	// OpenCode Go's 400 for a model its plan doesn't include ("Model
	// hy4-flash-free isn't included in OpenCode Go", plugins#1818) is
	// about the model alone, as its 410 for one deprecated is
	return retiredWords.Match(body) || opencode.NotIncluded(string(body))
}

// zenModelGone is OpenCode Zen's 401 for a model it no longer serves,
// as it answered glm-5-free and kimi-k2.5-free on 2026-10-10 once they
// left its free list: {"type":"error","error":{"type":"ModelError",
// "message":"Model glm-5-free is not supported"}}. Read in the vendor's
// body, or in the message magpie put it into ("OpenCode Zen Free: Model
// glm-5-free is not supported"). Not its "is not supported for format
// anthropic", a model served on another API (wrongEndpoint), and not its
// AuthError "Invalid API key." for a key it doesn't take.
var zenModelGone = lazyre.New(`(^|[\s:"])Model [^"\s]+ is not supported("|\s*$)`)

// refusedWords are how a vendor says it won't take requests from this
// client at all — WorkBuddy's "Illegal API invocation from an unapproved
// channel" to a chat opening with another agent's own system prompt — a
// refusal of the provider, not of the request, another member may serve.
// The AutoClaw plugin's 406 says it in its own words: "AutoClaw refuses
// chats whose system prompt carries another agent's identity line …, so an
// unknown one needs another provider in this group". Read as anything
// else, the group stopped at AutoClaw, and its six other members, which
// take the same prompt, were never asked (plugins#1094: ZCode's subagent
// line).
var refusedWords = lazyre.New(`(?i)unapproved channel|illegal api invocation|system prompt carries another agent's identity line`)

// imageSizeLimitWords are a member's per-image or image-payload size cap,
// not a request-shape, image-format or model-context refusal.
var imageSizeLimitWords = lazyre.New(`(?i)\b(?:images?|pictures?|photos?)\b[^.!?\r\n]{0,40}\b(?:larger than|too large|exceed(?:s|ed)?|over)\b[^.!?\r\n]{0,30}\b\d+(?:\.\d+)?\s*(?:bytes?|b|[kmgt]i?b|kilobytes?|megabytes?|gigabytes?)\b|\b(?:maximum|max)\b[^.!?\r\n]{0,30}\b(?:images?|pictures?|photos?)\b[^.!?\r\n]{0,25}\b(?:size|payload)\b|\b(?:images?|pictures?|photos?)\b[^.!?\r\n]{0,25}\b(?:size|payload|file size)\b[^.!?\r\n]{0,35}\b(?:limit|max(?:imum)?)\b|\b(?:images?|pictures?|photos?)\b[^.!?\r\n]{0,25}\b(?:size|payload)\b[^.!?\r\n]{0,25}\b(?:exceed(?:s|ed)?|over)\b[^.!?\r\n]{0,25}\b\d+(?:\.\d+)?\s*(?:bytes?|b|[kmgt]i?b|kilobytes?|megabytes?|gigabytes?)\b`)

// imageSizeLimitRefused identifies only an upstream image-size limit that a
// sibling provider may accept. Context overflows keep their existing path.
func imageSizeLimitRefused(status int, body []byte) bool {
	if status != http.StatusBadRequest && status != http.StatusRequestEntityTooLarge || tooLong(status, string(wordsOf(body))) {
		return false
	}
	return imageSizeLimitWords.MatchString(provider.VendorWords(body))
}

// promptRefused says a vendor answered with that refusal: the agent's
// prompt, not the account, is at fault.
func promptRefused(status int, body []byte) bool {
	return status >= 400 && refusedWords.Match(body)
}

// shapeWords are how a vendor says it can't read the request's shape — an
// item, field or parameter it doesn't know, which another vendor's API may
// take: xAI's 422 "Failed to deserialize the JSON body …: unknown item type"
// (#350), OpenAI's "Unknown parameter", and a limit of its own on a tool's
// JSON schema: OpenCode Go's 400 "JSON schema exceeds the maximum nesting
// depth of 10 levels" on muse-spark-1.3-contributor for Claude Code's MCP
// tools (#1870), which another member's model may take as they are; and a
// Huawei CodeArts's HTTP 200 "The request param is invalid" over a
// parameter it can't take, InferHub.001001005.400 (a `stop` array, #6342),
// which the plugin now sends as a string; and a custom tool turned away (customToolRefusal, DeepSeek's "Unsupported
// custom tool: 'exec'", #2656) where no translation took it in. A
// request missing what every API requires ("field required") or too long
// for the model isn't one. Google's refusal of a function declaration's
// schema, which points at it (GenerateContentRequest.tools[0].
// function_declarations[17].parameters.properties[batch].items: missing
// field, plugins#375), is the same kind as OpenCode Go's: its subset of
// JSON Schema is its own, and another vendor's model took the reporter's
// same tools. A relay passing Google's own Gemini on says the same in the
// words Google gave it, camel-case and with no path: "Unable to submit
// request because `tool` functionDeclaration `parameters.response` schema
// specified other fields alongside any_of. When using any_of, it must be
// the only field set." (#5374, worksyang) — a description beside an
// anyOf, which Google's Schema takes alone, the reporter's same tools
// another member took. And pydantic's word for an item whose type its
// tagged union has no member for, a DeepSeek channel's 422 "Input tag
// 'reasoning' found using 'type' does not match any of the expected tags:
// 'message', 'tool_result'" (yyhhyyyyyy on X): the same kind as xAI's
// unknown item type, which DeepSeek's own API, another member, takes.
var shapeWords = lazyre.New(`(?i)failed to deserialize|unknown (item |content |input )?(type|variant|field|parameter)|does not match any of the expected tags|unknown_parameter|unrecognized (request argument|field|parameter)|extra (inputs|fields) are not permitted|additional properties are not allowed|schema exceeds the maximum (nesting )?depth|schema[^"]{0,60}\bnesting depth\b|function_declarations\[\d+\]\.parameters\b|schema specified other fields alongside any_?of|InferHub\.001001005\.400`)

// unsaidWords are Command Code's Provider API turning a request away with
// nothing but a trace id: {"message":"invalid request error trace_id:
// <hex>","type":"invalid_request_error"}, a 400 (a 422 before), no code,
// no param (#2313, lqisgod). What it turns away is the request's size:
// the reporter's A/B on one agent conversation (~748K tokens of history
// and tools) answered 200 with max_completion_tokens 64000 and this 400
// with 384000, the model's own listed max output, so the history and the
// output asked for together are over a limit below the 1M context it
// lists; its tracker has more of the kind (CommandCodeAI/command-code#960,
// #976). The key and the account are fine, and another member, whose
// model has room for it, may well take the same request: it is asked,
// once, as for shapeWords, and Command Code doesn't rest. Its overflow
// that says so names the model's context length before the trace id, and
// isn't one. The message may come after a provider's name ("Command Code:
// "), as magpie tells it on.
var unsaidWords = lazyre.New(`(?i)(^|"|\\"|: )invalid request error trace_id: [0-9a-f]{16,}(\\?"|\s*$)`)

// shapeRefused says a request failed over its shape alone: the next
// member is asked, and this one doesn't rest, as nothing is wrong with it.
// An upstream's word that the request is served on another API than the
// one asked (wrongEndpoint) is one too, once it reaches the group: the
// member has tried every API it has a URL for (forwardTranslated), and
// another member, on another API or another vendor, may serve it (#2670:
// a relay with a Chat URL alone, refusing tools with reasoning there).
// A relay's own word that the provider behind it turned the request away
// (codex.UpstreamFailedWords: "sub2api: Upstream request failed", type
// upstream_error) is the relay's failure, not this seat's and not the
// request's — the words the Codex compaction already reads (#866, #1511) —
// and another member may answer (#4632: the group's second member never
// ran, and every turn died on the first seat).
// GLM's word for a picture it can't read (picture.ZhipuRefusal, #4732) is
// one: another vendor takes the webp as it is.
// A model's demand for an earlier turn's reasoning the history doesn't
// have (reasoningBackRefused: Beam's "Missing required parameter:
// 'messages[1].reasoning_content'", EDwinpzy) is one too: the client's
// request is whole, and a group of Beam then another model stopped at
// Beam before.
// Google's word for a thought signature it didn't give (wire.SignatureRefused:
// "Corrupted thought signature.", one Vertex AI gave replayed to AI Studio,
// mimi001234) is one: the member that gave it may take it.
// One that also says the account is out of quota or credit (quotaWords,
// creditWords: "请充值") is that, and rests it (#4095).
func shapeRefused(status int, body []byte) bool {
	// the words are matched decoded, too (#1669)
	body = wordsOf(body)
	return (status == 400 || status == 422) && (shapeWords.Match(body) || unsaidWords.Match(body) || customToolRefusal.Match(body) || picture.ZhipuRefusal.Match(body) || wrongEndpoint(status, body) || codex.UpstreamFailedWords.Match(body) || reasoningBackRefused(body) || wire.SignatureRefused.Match(body)) &&
		!quotaWords.Match(body) && !creditWords.Match(body) && !unservedWords.Match(body) && !refusedWords.Match(body)
}

// shapeToldHeader carries, from forward through keepRetry to the routing
// loop, that a plugin said its error was over something it alone can't
// send on (provider.ShapeRefusedHeader): the next member is asked, as for
// shapeRefused, and the plugin doesn't rest.
const shapeToldHeader = "X-Magpie-Shape-Told"

// notePluginShape takes provider.ShapeRefusedHeader off a reply, and
// keeps it as shapeToldHeader only when p is a plugin and the reply a 400
// or 422: a vendor, a relay or another magpie saying so is not taken at
// its word, and neither is a note of magpie's own it sent.
func notePluginShape(p provider.Provider, res *http.Response) {
	if res == nil || res.Header == nil {
		return
	}
	said := strings.TrimSpace(res.Header.Get(provider.ShapeRefusedHeader)) == "1"
	res.Header.Del(provider.ShapeRefusedHeader)
	res.Header.Del(shapeToldHeader)
	if said && p.IsPlugin() && (res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusUnprocessableEntity) {
		res.Header.Set(shapeToldHeader, "1")
	}
}

// pluginShapeRefused says a try's error was a plugin's word that another
// member may take the request (notePluginShape).
func pluginShapeRefused(status int, header http.Header) bool {
	return (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity) && header.Get(shapeToldHeader) != ""
}

// regionWords are how a vendor says it doesn't serve where the request
// comes from: Google's 400 FAILED_PRECONDITION "User location is not
// supported for the API use." (Gemini, Antigravity, Code Assist; #1621),
// and OpenAI's "unsupported_country_region_territory", which a relay may
// pass on as a 400. It is about the address the request leaves from, not
// the request, the model or the account: another member, going another
// way, may answer, and none rests for it (restAfterMarked, #5182). Google
// decides it per connection, so the connection it came on is not used
// again (regionFresh).
// A request's own field named location ("location field is not
// supported") isn't one.
var regionWords = lazyre.New(`(?i)\buser location is not supported for the api use\b|unsupported_country_region_territory|country, region,? or territory not supported`)

// regionRefused says the vendor refused the request for where it came
// from, with regionWords.
func regionRefused(status int, body []byte) bool {
	return status >= 400 && regionWords.Match(body)
}

// googleRegionWords is Google's wording of the refusal (Gemini, Code
// Assist, Antigravity), which names the vendor in regionNote.
var googleRegionWords = lazyre.New(`(?i)\buser location is not supported for the api use\b`)

// regionNote is what the agent is told beside a refusal of where the
// request came from (regionRefused), or "" for any other reply: the
// vendor's restriction is on the model asked, from where the request
// leaves, so its other models may answer on the same account
// (taoxiaoxin, #5182: Antigravity's gemini-3.8-flash refused, its Claude
// models answered), and no account rests for it.
func regionNote(model string, status int, body []byte) string {
	words := wordsOf(body)
	if !regionRefused(status, words) {
		return ""
	}
	who := "the vendor"
	if googleRegionWords.Match(words) {
		who = "Google"
	}
	return fmt.Sprintf("%s doesn't serve %s to requests from the region this one left from: a regional restriction on the model, not on the account, so no account rests for it and the provider's other models may still answer. Use another provider for %s, or give it a proxy in a region %s serves: the model alone (right-click it in the provider's editor, Proxy) or the whole provider (its Proxy setting)", who, model, model, who)
}

// explained is p's words for a failed reply b, as the agent is told them
// (Provider.Explain), with regionNote for a refusal of where it came from.
func explained(p provider.Provider, model string, res *http.Response, b []byte) string {
	msg := p.Explain(providerError(p, res.Status, b), res.StatusCode, b)
	if note := regionNote(model, res.StatusCode, b); note != "" {
		msg += " — " + note
	}
	return msg
}

// protectionWords are how the ChatGPT backend answers a long Codex
// conversation it won't take as it is: 502 "response protection is
// unavailable" (vs on Discord, 0.1.1108). It comes back the same for the
// same history on every account and model the backend serves, and the
// history as plain text is answered, so it is about the request, not the
// account: asked again there, it only drains the accounts' allowances.
var protectionWords = lazyre.New(`(?i)response protection is unavailable`)

// protectionRefused says the vendor turned the request's content away
// with protectionWords: the account is not at fault, and none of its
// provider's other accounts or models is asked the same.
func protectionRefused(status int, body []byte) bool {
	return status >= 400 && protectionWords.Match(body)
}

// zdrCoded is Command Code's error code for a model no Zero Data
// Retention upstream serves, as the error's code or type, asked with
// x-cmd-zdr: 1 (its plugin's switch, magpie-community/plugins#246): the
// Provider API's 422 {"error":{"message":"This model has no
// zero-data-retention upstream. Remove the x-cmd-zdr header or choose a
// different model.","type":"invalid_request_error","code":
// "cmd_zdr_no_providers"}}, and the 400 the plugin makes of Go's error
// line, {"error":{…,"type":"cmd_zdr_no_providers","code":400}}. Matched
// where the error names its code, not in its words: "…a different
// model.","type":"invalid_request_error" reads as a model unserved
// (unservedWords) otherwise.
var zdrCoded = lazyre.New(`\\?"(type|code)\\?"\s*:\s*\\?"cmd_zdr_no_providers\\?"`)

// zdrRefused says Command Code turned the request away for its Zero Data
// Retention setting: a choice the user made for every request to the
// provider, not the model or the account failing. Nothing rests for it,
// so the model answers again as soon as the switch is off; the same
// model at the same provider, sent the same header, isn't asked again;
// another member may be.
func zdrRefused(status int, body []byte) bool {
	return (status == 400 || status == 422) && zdrCoded.Match(body)
}

// zdrHeader carries, from keepRetry to the routing loop and restAfter,
// that a vendor's error was zdrRefused: the error the agent gets keeps
// Command Code's words but, in Anthropic's shape or for the 400 whose
// code is a number, not its code.
const zdrHeader = "X-Magpie-ZDR-Refused"

// notMates is, of the candidates left, those not c's model at c's
// provider: its other accounts are sent the same Zero Data Retention
// header, and refuse the same.
func notMates(left []candidate, c candidate) []candidate {
	var out []candidate
	for _, x := range left {
		if x.p.ID != c.p.ID || x.model != c.model {
			out = append(out, x)
		}
	}
	return out
}

// elsewhere is, of the candidates left, those not at c's provider, whose
// every account and model the same request reaches the same backend
// through.
func elsewhere(left []candidate, c candidate) []candidate {
	var out []candidate
	for _, x := range left {
		if x.p.ID != c.p.ID {
			out = append(out, x)
		}
	}
	return out
}

// riskRefused says c's vendor refused it for the account's safety — its
// risk control restricted or blocked the account (failRestricted:
// WorkBuddy's 11140, ZCode's 3012, or any plugin's refusal ending in
// provider.WBRestrictedHint or provider.ZCodeRestrictedHint) — rather
// than for quota or a passing fault. A vendor's risk control reads the
// request as well as the account, so the same request sent on to another
// of its accounts trips it there too. Another computer's magpie that
// says so (remoteModelRest) speaks for one account of its own, and its
// other models may be other vendors: it walls off nothing here. Nor does
// Google's suspension of an account for its terms (googleSuspended): it
// says the service was disabled in this account before the request came,
// a ruling on the account, not on what was sent, so the provider's other
// accounts are asked (bestony on Discord). Nor does Anthropic's disabling
// of a Claude account or organization (claudeAccountOff): the same. Nor
// GitHub's turning a Copilot account away under its terms
// (provider.CopilotToSHint): it refuses the account's GitHub token before
// the request is sent, so nothing of the request was read.
func riskRefused(c candidate, status int, header http.Header, body []byte) bool {
	if failureOf(c, status, body) != failRestricted || remoteModelRest(c, failRestricted, header) {
		return false
	}
	status = carriedStatus(status, body)
	return !googleSuspended(c.p, status, body) && !claudeAccountOff(c.p, status, body) && !fastjson.BodyHas(wordsOf(body), copilot.ToSHint)
}

// elsewhereWeighed is elsewhere on a list of candidates beside their
// weights (roomy's left out as too small), the two kept paired: weights
// that don't pair with the list are kept as they are.
func elsewhereWeighed(left []candidate, w []Weighed, c candidate) ([]candidate, []Weighed) {
	paired := len(w) == len(left)
	var out []candidate
	var outW []Weighed
	for k, x := range left {
		if x.p.ID == c.p.ID {
			continue
		}
		out = append(out, x)
		if paired {
			outW = append(outW, w[k])
		}
	}
	if !paired {
		outW = w
	}
	return out, outW
}

// retryable says whether another provider may do better with a request
// that failed this way: the vendor was busy, out of quota or failing, or
// this key or provider can't serve it — not the request itself at fault.
func retryable(status int, body []byte) bool {
	if bodyArrivalTimeout(status, body) {
		return true
	}
	raw := body
	// the words are matched decoded, too (#1669)
	body = wordsOf(body)
	switch {
	case overflowed(status, body):
		// a conversation too long for the model is as long on every
		// account of it: the agent is told, and compacts
		return false
	case status == http.StatusBadRequest && fastjson.BodyHas(body, claude.TUIErrLead):
		// a tuiRefusal (400) is the same on every account: words quoted
		// from Claude Code's TUI screen (such as "5-hour usage limit")
		// must not make the fallback ask the next account
		return false
	case status == 401, status == 402, status == 403, status == 404, status == 408, status == 429, status >= 500:
		return true
	case status == http.StatusUnavailableForLegalReasons:
		// a 451, whatever its body says: the vendor won't serve this
		// request's content, or not from here (legalRefused). Another
		// member, another vendor or account, may (Winnie7572 on X: a
		// group ended at its first member's 451, five ready ones unasked)
		return true
	case modelRetired(status, body):
		// another provider of the model may still serve it
		return true
	case status >= 400 && provider.EdgeBlocked(body):
		// the vendor's firewall blocked this address (Alibaba Cloud's 405
		// in front of zcode.z.ai): another provider goes another way
		return true
	case restrictedSaid(status, body):
		// magpie's own restricted-account hint (ZCode's 405 code 3012,
		// WorkBuddy's 11140) on any 4xx: the account is restricted, so
		// another provider in the group can still serve the request
		// (#7774); riskRefused keeps sibling accounts of the same
		// provider out
		return true
	case imageSizeLimitRefused(status, body):
		// An upstream image-size cap is specific to this member: a sibling
		// may accept the same image without resting this one.
		return true
	case status >= 400 && status < 500 && failure(status, raw) == failCredit:
		// out of credit, as failure reads it, whatever the status: another
		// account may have a balance. SuperMagic's 400 "您的可用积分已不足…
		// 通过「充值」通道补充积分" read as credit, but no word of
		// quotaWords' is in it, so a group never asked the account with
		// 6,467 points and the empty one was never rested (#4095,
		// mycf_711)
		return true
	case status >= 400 && status < 500 && claudeOffWords.Match(body):
		// the account turned off (its organization disabled, on hold):
		// nothing about the request, which another member may serve. A
		// 400, it ended the group at the disabled account (Ramon317317)
		return true
	case status >= 400 && status < 500 && refusedWords.Match(body):
		// the vendor turning the agent's prompt away, at whatever 4xx it
		// picks: the AutoClaw plugin's 406 (plugins#1094) as much as
		// WorkBuddy's 400. Another member may take the same prompt
		return true
	case status == 400, status == 422:
		return quotaWords.Match(body) || unservedWords.Match(body) || refusedWords.Match(body) || shapeWords.Match(body) || unsaidWords.Match(body) || regionWords.Match(body) || picture.ZhipuRefusal.Match(body) || wrongEndpoint(status, body) ||
			// a relay's own word that the provider behind it turned the
			// request away (#4632): another member may answer
			codex.UpstreamFailedWords.Match(body) ||
			// a model's demand for an earlier turn's reasoning (EDwinpzy):
			// another member's model may not make it
			reasoningBackRefused(body)
	}
	return false
}

// legalRefused says a failure is HTTP 451, Unavailable For Legal Reasons,
// with no word of the region it came from (regionRefused reads those):
// the vendor turning the request's content away. It names no account
// fault, and no vendor's body is needed for it: StepFun's
// censorship_blocked (#5089) is one, and a 451 that says nothing at all
// is another, which ended a group at its first member with the same
// account answering the request a word changed (Winnie7572 on X). It is
// a refusal of the request: the group's next member is asked, and nobody
// rests (holdWriter.settle, restAfter).
func legalRefused(status int, body []byte) bool {
	return status == http.StatusUnavailableForLegalReasons && !regionRefused(status, wordsOf(body))
}

// legalNote is a 451's refusal note: its reason, and the vendor's words,
// or the status's own when it said none.
func legalNote(body []byte) string {
	said := strings.TrimSpace(provider.APIError(body, http.StatusText(http.StatusUnavailableForLegalReasons)))
	if len(said) > 1000 {
		said = said[:1000] + "…"
	}
	return refusedNote("451") + " — " + said
}
