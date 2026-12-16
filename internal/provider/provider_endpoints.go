package provider

import (
	"cmp"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/yetone/magpie/internal/provider/opencode"
)

// baseOf is the URL saved for one of the editor's Base URL APIs (BaseAPI),
// "" for an API it doesn't know.
func (p Provider) baseOf(api string) string {
	switch api {
	case "chat":
		return p.Chat
	case "responses":
		return p.Responses
	case "anthropic":
		return p.Anthropic
	case "gemini":
		return p.Gemini
	case "decide":
		return p.Decide
	}
	return ""
}

// Base returns the base URL for a protocol, or "" when the vendor lacks it.
// A provider of the user's own is asked at its base however the URL was
// given, saved (normalize) or only typed in the editor and asked unsaved
// (a Test, a Detect, a list): an endpoint pasted whole is cut to its base
// (openAIBase, anthropicBase), so every request, probe and list that joins
// its path to Base asks it once.
func (p Provider) Base(proto Protocol) string {
	switch proto {
	case Chat:
		// Vertex AI's partner models, on Google's OpenAI-compatible chat
		// completions at the project (VertexPartner)
		if p.IsVertex() {
			if b := p.vertexBase(); b != "" && !p.VertexExpress() {
				return b + "/endpoints/openapi"
			}
			return ""
		}
		if p.Account != nil {
			return p.Chat
		}
		return openAIBase(p.Chat)
	case Responses:
		if p.Account != nil {
			return p.Responses
		}
		// Mistral's, for a Studio key alone (mistral_responses.go)
		if p.mistralResponsesHeld() {
			return ""
		}
		return openAIBase(p.Responses)
	case Anthropic:
		// Vertex AI's Claude models, on Anthropic's Messages API at the
		// project, each at a path of its own (VertexClaudeRequest)
		if p.IsVertex() {
			if p.VertexExpress() {
				return "" // express mode serves Gemini alone
			}
			return p.vertexBase()
		}
		if p.Account != nil {
			return p.Anthropic
		}
		return anthropicBase(p.Anthropic)
	case CodeAssist:
		if p.Account != nil {
			return p.Account.codeAssist
		}
	case Gemini:
		// Factory's Gemini models are generateContent at /api/llm/g, not
		// Code Assist; Vertex AI's at the user's project (VertexPath)
		if p.FactoryGemini() {
			return factoryAPI + "/api/llm/g/v1"
		}
		if p.IsVertex() {
			return p.vertexBase()
		}
		return GeminiAsked(p.Gemini)
	}
	return ""
}

// speaksLooked counts Speaks' looks, for a test.
var speaksLooked atomic.Int64

// Speaks lists the protocols the vendor serves natively, preferred first.
func (p Provider) Speaks() []Protocol {
	speaksLooked.Add(1)
	return slices.Collect(p.speaking)
}

// speaking is Speaks one protocol at a time, for a look that wants only
// the first (Host): a list built for it was 8 MB of what twenty polls of
// the Providers page allocated with real accounts.
func (p Provider) speaking(yield func(Protocol) bool) {
	// a Google sign-in speaks Code Assist, and only that
	if p.Account != nil && p.Account.codeAssist != "" && !p.IsPlugin() {
		yield(CodeAssist)
		return
	}
	for _, pr := range Protocols {
		if p.Base(pr) != "" && !yield(pr) {
			return
		}
	}
	// a plugin's Gemini models, beside what else it serves
	if p.IsPlugin() && p.Account.codeAssist != "" && !yield(CodeAssist) {
		return
	}
	// Factory's Gemini models, on generateContent. A model droid didn't
	// list stays on the other three (factoryAPIs); this is not one of them.
	// A custom provider's Gemini API comes after the others it has.
	// Vertex AI's Gemini models, on generateContent at its project, after
	// the chat completions its partner models are served on and the
	// Messages API its Claude models are (ListedAPIs gives each model its
	// one).
	if p.IsVertex() {
		if p.vertexBase() != "" {
			yield(Gemini)
		}
	} else if p.FactoryGemini() || p.Gemini != "" {
		yield(Gemini)
	}
}

// FactoryGemini is Factory's sign-in, whose Gemini models are asked on its
// own generate route (…/generate, the model in the body), not at
// models/{model}:streamGenerateContent as Google's Gemini API asks them.
func (p Provider) FactoryGemini() bool { return p.ID == "factory" && p.Account != nil }

// ResponsesFirst: an OpenAI model on OpenAI's API, Copilot's, PipeLLM's or Bedrock's,
// which is best asked on the Responses API though Chat serves it too; and
// every model where only the Responses API tells what the vendor's cache
// answered (ResponsesTellsCache).
func (p Provider) ResponsesFirst(model string) bool {
	if p.ResponsesTellsCache() {
		return true
	}
	if p.Responses != "" && p.IsBedrock() {
		return bedrockGPT(model)
	}
	// Azure OpenAI's deployments are named as the user likes; one named
	// for its model (gpt-5-codex, o4-mini) is taken for it
	if p.Responses == "" || (p.ID != "copilot" && HostOf(p.Responses) != "api.openai.com" && HostOf(p.Responses) != "api.pipellm.ai" && !p.IsAzure()) {
		return false
	}
	return openAIModel(model)
}

// ResponsesTellsCache is a provider whose Responses API says how much of
// the prompt its cache answered (input_tokens_details.cached_tokens) and
// what the model reasoned, while its Chat API, served by the same cache,
// says neither: ModelScope's API-Inference, by its preset or its host
// (#1578, sparrowbits: Claude Desktop, translated to Chat, read 0 of 34.9M
// tokens from cache; Codex on Responses, 94%). A translated request goes
// there on Responses, and an agent that asks each model on one API is
// wired to it. Other vendors with both URLs keep Chat: their Chat reports
// its cache (Groq, Volcengine Ark), their Claude-format requests go to
// their Anthropic URL as they are, or nothing is known of their Responses
// API (a relay the user added).
func (p Provider) ResponsesTellsCache() bool {
	if p.Responses == "" || p.Chat == "" {
		return false
	}
	return p.Preset == "modelscope" || HostOf(p.Responses) == "api-inference.modelscope.cn"
}

// MessagesFirst: a Claude model where the provider has Anthropic's Messages
// API, which is best asked there though its Chat or Responses API serves
// it too — a relay that serves both drops cache_control on Chat, so every
// turn was billed uncached (#997; ReturnTrue on Discord: 0% cache hits
// until the relay's OpenAI URL was left empty), and thinking with it.
func (p Provider) MessagesFirst(model string) bool {
	return p.Anthropic != "" && claudeModel(model)
}

// OnMessages: a Claude model MessagesFirst asks on Messages whatever API
// the client spoke, not only when the client's isn't served — unless the
// user set the API it is asked on, or the vendor's list names the APIs it
// serves it on (Copilot's Claude on Chat and Messages), where a request is
// relayed on the client's own API as before.
func (p Provider) OnMessages(model string) bool {
	if !p.MessagesFirst(model) {
		return false
	}
	if _, ok := p.ModelAPI(model); ok {
		return false
	}
	return p.ListedAPIs(model) == nil
}

// claudeModel is whether model is one of Anthropic's Claude models by its
// name, after any vendor prefix (anthropic/claude-sonnet-4.5) or as
// Bedrock names it.
func claudeModel(model string) bool {
	m := strings.ToLower(model[strings.LastIndex(model, "/")+1:])
	return strings.HasPrefix(m, "claude") || bedrockClaude(m)
}

// ClaudeModel is claudeModel for another package: whether model, after any
// vendor prefix, is one of Anthropic's Claude models by its name.
func ClaudeModel(model string) bool { return claudeModel(model) }

// openAIModel is whether model is one of OpenAI's own by its name: a GPT,
// a Codex or an o-series model, after any vendor prefix.
func openAIModel(model string) bool {
	m := strings.ToLower(model[strings.LastIndex(model, "/")+1:])
	return strings.HasPrefix(m, "gpt-") || strings.HasPrefix(m, "codex") ||
		len(m) > 1 && m[0] == 'o' && m[1] >= '0' && m[1] <= '9'
}

// Native is the API model is best asked on at this provider: one it serves
// the model on itself, so a request on it is relayed as it is rather than
// translated — Responses for a ChatGPT sign-in, or an OpenAI model on
// OpenAI's API or Copilot's; Anthropic's Messages for a Claude model
// where that is served; the API a custom provider's Base URL was given as
// (BaseAPI); Chat where that is served. "" when every
// request is translated anyway: a sign-in served through its agent's own
// API (Claude Code's binary, Cursor, Devin, Code Assist).
func (p Provider) Native(model string) Protocol {
	if p.Account != nil {
		switch p.Account.Agent {
		case "claude", "cursor", "devin":
			return ""
		}
	}
	apis := p.APIs(model)
	var out []Protocol
	for _, pr := range p.Speaks() {
		if slices.Contains(Protocols, pr) && (apis == nil || slices.Contains(apis, pr)) {
			out = append(out, pr)
		}
	}
	if len(out) == 0 {
		return ""
	}
	// a remote magpie's own best API for it (magpie_prefers): its list
	// names every API the model goes on as it is in the order its provider
	// speaks them, Chat first, so a GPT its OpenAI key or ChatGPT sign-in
	// serves best on Responses, and a routing group whose members are,
	// was asked on Chat here — where OpenAI turns away the max effort
	// Responses takes (OoopsHh on X: Pi's openai/* and auto/* on
	// openai-completions, codex/* alone on openai-responses)
	if pr := p.RemotePrefers(model); pr != "" && slices.Contains(out, pr) {
		return pr
	}
	if p.ResponsesFirst(model) && slices.Contains(out, Responses) {
		return Responses
	}
	if p.MessagesFirst(model) && slices.Contains(out, Anthropic) {
		return Anthropic
	}
	// the API the user gave a custom provider's Base URL as, where it
	// serves the model: a relay whose Chat URL was found beside it (Detect
	// sets every API that answers) is still the Responses one they picked
	// (nb5p on Discord: dsh, Pi and droid asked its GPTs on Chat)
	if pr := Protocol(p.BaseAPI); pr != "" && slices.Contains(out, pr) {
		return pr
	}
	return out[0]
}

// Host is the vendor's API host, for display.
func (p Provider) Host() string {
	if p.Account != nil && p.Account.moved {
		return p.Account.wasHost // not plugin://<id>
	}
	for pr := range p.speaking {
		if h, ok := p.baseHost(pr); ok {
			return h
		}
	}
	if p.Decide != "" {
		return HostOf(p.Decide)
	}
	return ""
}

// baseHost is HostOf(Base(pr)), and whether Base(pr) is set, without
// building the base: a Gemini base is asked at GeminiAsked, which parses
// the saved URL and may add /v1beta, five allocations a look (#6479).
// Neither the version nor the trimming changes the host, so the saved
// URL's host is the asked one's.
func (p Provider) baseHost(pr Protocol) (string, bool) {
	if pr == Gemini && !p.FactoryGemini() && !p.IsVertex() {
		// a URL with its scheme and a host: what GeminiAsked trims or adds
		// is after the host; anything else is left to Base
		u := strings.TrimSpace(p.Gemini)
		if i := strings.Index(u, "://"); i > 0 && len(u) > i+3 && u[i+3] != '/' {
			return HostOf(u), true
		}
	}
	if u := p.Base(pr); u != "" {
		return HostOf(u), true
	}
	return "", false
}

// Where is what the provider's calls go to, as usage keeps it: the API's
// host, and for a subscription who is signed in there too. The id alone
// can't tell: it can be given to another vendor or account later.
func (p Provider) Where() string {
	h := p.Host()
	if p.Account != nil && p.Account.User != "" {
		if h == "" {
			return p.Account.User
		}
		return h + " as " + p.Account.User
	}
	return h
}

// IsOpenCode reports whether the provider is OpenCode's gateway (Zen or Go),
// which routes and caches by conversation and turns away requests that do
// not name one in x-opencode-session.
func (p Provider) IsOpenCode() bool { return openCodeAt(p.Host()) }

// openCodeAt is OpenCodeURL for a host as Host gives it, its port and
// any user aside, read without parsing a URL: the providers' page asks
// IsOpenCode for each model, and url.Parse there was 7 MB of what twenty
// window polls allocated.
func openCodeAt(h string) bool {
	if i := strings.LastIndexByte(h, '@'); i >= 0 {
		h = h[i+1:]
	}
	if strings.HasPrefix(h, "[") {
		return false // an IPv6 address
	}
	if i := strings.IndexByte(h, ':'); i >= 0 {
		h = h[:i]
	}
	return opencode.Host(h)
}

// IsBedrock reports whether the provider is Amazon Bedrock: its runtime
// (bedrock-runtime.{region}.amazonaws.com) or its Mantle endpoint
// (bedrock-mantle.{region}.api.aws), made from either's preset or at
// either's host. The two take the same Bedrock API key and share what
// Bedrock asks of a request: x-api-key alone on Messages, its own names
// for Anthropic's betas, no metadata.user_id, max_completion_tokens on
// chat completions, Claude on Messages and OpenAI's GPT models on
// Responses first. What only the runtime does (no list of models) is the
// preset's; what only Mantle does is IsBedrockMantle's.
func (p Provider) IsBedrock() bool {
	if p.Preset == "bedrock" || p.IsBedrockMantle() {
		return true
	}
	h := p.Host()
	return strings.HasPrefix(h, "bedrock-runtime.") && strings.HasSuffix(h, ".amazonaws.com")
}

// IsBedrockMantle reports whether the provider is Amazon Bedrock's Mantle
// endpoint (@marktoown on X): made from its preset, or added by its
// address at bedrock-mantle.{region}.api.aws.
func (p Provider) IsBedrockMantle() bool {
	return p.Preset == "bedrock-mantle" || mantleHost(p.Host())
}

// mantleHost is a host of Bedrock's Mantle endpoint.
func mantleHost(h string) bool {
	return strings.HasPrefix(h, "bedrock-mantle.") && strings.HasSuffix(h, ".api.aws")
}

// mantleOpenAI is a model Mantle serves on its OpenAI APIs under
// /openai/v1 rather than /v1, as the model's card says: OpenAI's closed
// GPT models (GPT-6 Sol, GPT-5.5) and xAI's Grok. gpt-oss, Gemma and the
// other open models are at /v1. Asked at the other one, Mantle answers
// "model `x` isn't supported on this route".
func mantleOpenAI(model string) bool {
	return bedrockGPT(model) || strings.HasPrefix(strings.ToLower(model), "xai.")
}

// MantleBase is the base a request for model goes to on Mantle's chat
// completions or Responses API, given a Mantle provider's base for it
// (IsBedrockMantle): one ending /v1 or /openai/v1 goes at whichever of the
// two serves the model, or at the other when other is set (the model was
// refused at the first, so the gateway learned its prefix). A base ending
// otherwise, one the user typed, is given back as it is.
func MantleBase(base, model string, other bool) string {
	root, ok := strings.CutSuffix(strings.TrimRight(strings.TrimSpace(base), "/"), "/v1")
	if !ok {
		return base
	}
	root = strings.TrimSuffix(root, "/openai")
	if mantleOpenAI(model) != other {
		return root + "/openai/v1"
	}
	return root + "/v1"
}

// mantleEndpoints fills in the APIs of Bedrock's Mantle endpoint a
// provider added by its address was saved without: chat completions and
// Responses at /v1, Messages at /anthropic, as the preset gives them. A
// chat or Responses URL given at /openai/v1 is moved to /v1, where Mantle
// lists its models (/openai/v1/models is 404); the gateway still asks each
// model at the prefix that serves it (MantleBase). Any other URL the user
// gave an API keeps it.
func (p *Provider) mantleEndpoints() {
	if p.Preset != "" && p.Preset != "bedrock-mantle" {
		return
	}
	root := ""
	for _, b := range []string{p.Chat, p.Responses, p.Anthropic} {
		if u, err := url.Parse(strings.TrimSpace(b)); err == nil && u.Scheme != "" && mantleHost(strings.ToLower(u.Hostname())) {
			root = u.Scheme + "://" + u.Host
			break
		}
	}
	if root == "" {
		return
	}
	for _, b := range []*string{&p.Chat, &p.Responses} {
		if strings.TrimRight(strings.TrimSpace(*b), "/") == root+"/openai/v1" {
			*b = root + "/v1"
		}
	}
	p.Chat = cmp.Or(p.Chat, root+"/v1")
	p.Responses = cmp.Or(p.Responses, p.Chat)
	p.Anthropic = cmp.Or(p.Anthropic, root+"/anthropic")
}

// bedrockClaude is a Bedrock id of a Claude model: a model id
// (anthropic.claude-opus-4-8) or an inference profile's
// (apac.anthropic.claude-opus-5-5).
func bedrockClaude(model string) bool {
	return strings.Contains(strings.ToLower(model), "anthropic.claude")
}

// bedrockGPT is a Bedrock id of one of OpenAI's closed GPT models
// (global.openai.gpt-6-luna), which its runtime serves on the Responses
// API as well as chat completions, and with function tools and reasoning
// on Responses alone (#176: "Function tools with reasoning_effort are not
// supported for global.openai.gpt-6-luna in /v1/chat/completions"). Not
// gpt-oss, which the runtime serves on chat completions alone.
func bedrockGPT(model string) bool {
	m := strings.ToLower(model)
	return strings.Contains(m, "openai.gpt-") && !strings.Contains(m, "gpt-oss")
}

// HostOf pulls the host out of a URL, for display.
func HostOf(u string) string {
	u = strings.TrimSpace(u)
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	if i := strings.IndexAny(u, "/?#"); i >= 0 {
		u = u[:i]
	}
	return strings.ToLower(u)
}

// UpstreamOrigin is the scheme://host[:port] every endpoint p is sent to shares,
// for a middleware's onProvider to tell where a try goes whatever the
// provider is called (#8519). It carries no userinfo, path, query or
// fragment, so nothing a URL can hold a secret in. It is "" when p's
// protocols go to different hosts (the try's protocol isn't chosen yet
// when onProvider runs), for a plugin, whose transport is its own, and
// when a base isn't an http(s) URL.
func (p Provider) UpstreamOrigin() string {
	if p.IsPlugin() {
		return ""
	}
	origin := ""
	for pr := range p.speaking {
		o := urlOrigin(p.Base(pr))
		if o == "" || origin != "" && o != origin {
			return ""
		}
		origin = o
	}
	return origin
}

// urlOrigin is u's lower-cased scheme://host[:port], an IPv6 host in
// brackets; "" when u isn't an http(s) URL with a host.
func urlOrigin(u string) string {
	v, err := url.Parse(strings.TrimSpace(u))
	if err != nil || v.Hostname() == "" {
		return ""
	}
	scheme := strings.ToLower(v.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(v.Hostname())
	if port := v.Port(); port != "" {
		return scheme + "://" + net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host
}
