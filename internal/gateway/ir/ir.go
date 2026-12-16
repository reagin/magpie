package ir

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unsafe"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// The APIs are close cousins; everything below is the shape they have
// in common. A request is parsed into it, and a reply is produced from it.

// Kind is what a part of a message holds.
type Kind string

const (
	Text       Kind = "text"
	Image      Kind = "image"
	File       Kind = "file"
	ToolCall   Kind = "tool_call"
	ToolResult Kind = "tool_result"
	Thinking   Kind = "thinking"
	// ServerBlock is an opaque Anthropic deferred-tool block.
	ServerBlock Kind = "server_block"
	Search      Kind = "web_search" // a web search run for the model: its query and hits
	// Advice is Claude Code's advisor run by magpie for the model
	// (advisor_serve.go): ID the call's, Text the advice, or Name an
	// error_code and nothing in Text
	Advice Kind = "advisor"
	// Fetch is a page magpie's web_fetch read for the model in a Claude
	// subscription's search turn (search_fetch_card.go): Text the call's
	// input as JSON (the URL, and the offset and max_chars of a piece),
	// Hits the page read (its title, the URL it was read
	// from, the start of its text in Cited), or Name an error_code
	Fetch Kind = "web_fetch"
)

// Part is one block of a message.
type Part struct {
	Kind Kind
	Text string // text, thinking, or a tool result's output

	// image or file
	MediaType string
	Data      string // base64
	URL       string
	// Detail is an image's detail as the client asked for it (low, high,
	// auto, or Responses' original), which a Chat or Responses upstream
	// is given back (chatDetail, responsesDetail)
	Detail string

	// tool_call
	ID   string
	Name string
	Args json.RawMessage // a JSON object

	// opens is on the first part of a user message of its own that
	// mergeTurns joined after tool results (a Responses client's next
	// message after a turn's function_call_output items), so turnIn reads
	// it as the message it was
	Opens bool

	// tool_result
	CallID     string
	IsError    bool
	Images     []Part         // the images the tool returned beside its text
	Standalone map[string]any // native Responses notification with no call ID
	// Audio is the recordings the tool returned (a Chat tool message's
	// input_audio parts), as File parts with an audio/* type: a Gemini
	// upstream is given them inline after the response, as its images;
	// every other upstream is told of them in the result's text, which
	// toolOutput already ends with a note for each
	Audio []Part
	// Loads are the tools a tool's result loads, by name: Claude Code's
	// ToolSearch answers with tool_reference blocks naming the deferred
	// tools it found (#2660)
	Loads []string

	// thinking: its signature (Anthropic's, or a Gemini thought's). On a
	// tool call, and on text, Gemini's thoughtSignature: a tool call's
	// comes only from Google, as gemini_signature.go carries it, and
	// text's only from a Gemini API (#1445)
	Signature string
	// SignedBy is the API that signed a thinking Part (SealAnthropic for
	// Claude's), empty when it isn't known: only Claude's signature goes
	// to a Responses client, in its reasoning item's encrypted_content
	// (claudeseal)
	SignedBy string
	// thinking an upstream sealed, as its API wrote it: Anthropic's
	// redacted_thinking block, a Responses reasoning item with its id,
	// summary and encrypted_content. Only that API's builder, encoder and
	// renderer write it, byte for byte; to any other it is reasoning with
	// no text, or Text's (#1445). SealedBy is the API (SealAnthropic,
	// SealResponses).
	Sealed   json.RawMessage
	SealedBy string

	// web_search: Text is the query
	Hits []Hit

	Cache string // opted-in Claude bridge breakpoint TTL; empty for none

	// block reports the part came from one content block of the client's
	// own: a client-marks prompt ends a rendered block there even when the
	// client put no mark on it, or an earlier round's marked boundary is
	// merged away and its cache write is found no more (#3835)
	Block bool
}

// The APIs a Part's Sealed reasoning is in.
const (
	SealAnthropic = "anthropic"
	SealResponses = "responses"
	// SealDeferred carries a deferred-tool block or a ToolSearch result.
	SealDeferred = "deferred"
)

// sealedBy reports whether p is reasoning api sealed.
func (p Part) IsSealedBy(api string) bool {
	return p.Kind == Thinking && p.SealedBy == api && len(p.Sealed) > 0
}

// Hit is a page a web search found.
type Hit struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	// PageAge is how old the search said the page is, "" when it didn't
	PageAge string `json:"page_age,omitempty"`
	// Cited is what the search said of the page (a search API's snippet,
	// the text a searcher's own citation quotes), which a citation of it
	// quotes (citesOf); "" when it said nothing of it alone
	Cited string `json:"cited_text,omitempty"`
}

// AttachmentText is the fallback when a protocol cannot carry a Gemini file.
// Inline data has no URL to show and must not be relabeled as an image.
func AttachmentText(p Part) string {
	if p.URL != "" {
		return "[attachment " + p.MediaType + ": " + p.URL + "]"
	}
	return "[attachment " + p.MediaType + "]"
}

// Message is one turn.
type Message struct {
	Role  string // user | assistant; system | developer on Responses-to-Responses
	Parts []Part
}

// JoinSplitCalls joins an assistant message onto the assistant message
// before it when that one made tool calls: Anthropic's Messages takes
// consecutive assistant messages as one turn, and an agent can send a
// turn's parallel tool_use blocks split over two of them, answered by one
// user message (#1275). A builder that closes a turn's calls at the next
// assistant message would otherwise answer the first calls as interrupted
// and lose their real results. ms is left as it is.
func JoinSplitCalls(ms []Message) []Message {
	out := make([]Message, 0, len(ms))
	for _, m := range ms {
		if n := len(out); n > 0 && m.Role == "assistant" && out[n-1].Role == "assistant" && hasCalls(out[n-1].Parts) {
			out[n-1].Parts = append(out[n-1].Parts, m.Parts...)
			continue
		}
		out = append(out, Message{Role: m.Role, Parts: append([]Part(nil), m.Parts...)})
	}
	return out
}

// hasCalls reports whether parts hold a tool call.
func hasCalls(parts []Part) bool {
	for _, p := range parts {
		if p.Kind == ToolCall {
			return true
		}
	}
	return false
}

// Tool is a function the model may call.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage // JSON schema of the arguments
	Strict      bool            // the client asked for its arguments held to the schema
	// Deferred is a tool the client marked defer_loading: Claude Code's
	// tools that ToolSearch loads, offered from where they were loaded
	// (Part.Loads), not from the start (#2660)
	Deferred bool
	Cache    string // client's cache breakpoint TTL on an Anthropic tool
}

// Request is what a call to a model asks, whichever API it arrived in:
// the model, the conversation, the tools and the options the client set.
type Request struct {
	Model      string
	System     string
	Messages   []Message
	Tools      []Tool
	ToolChoice string // "" | auto | none | required | name:<tool>
	MaxTokens  int
	Temp       *float64
	TopP       *float64
	Stop       []string
	Stream     bool
	Effort     string // low | medium | high | xhigh | max, when the client asked
	Thinking   bool   // the client asked for visible reasoning

	// ThinkOff is the client turning reasoning off: effort "none" (which
	// Effort reads as low, for vendors with no way to turn it off) or an
	// Anthropic request with thinking disabled.
	ThinkOff bool

	// OutputEffort is an Anthropic request's output_config.effort sent
	// beside no thinking, or thinking off: how much the model spends on
	// its whole reply, which a Claude that takes it reads with or without
	// thinking (wire.ClaudeTakesEffort). It doesn't ask the model to
	// reason, so it is not Effort, which would turn thinking on, and it
	// goes on to a Claude that takes it alone.
	OutputEffort string

	Parallel  *bool // parallel tool calls allowed
	WebSearch bool  // the client offered its provider's own web search

	// WebSearchScoped is set when the client's web_search tool named
	// allowed_domains or blocked_domains (search_deepseek.go).
	WebSearchScoped bool

	// GoogleTools are Gemini's own tools other than googleSearch (which
	// is WebSearch) that the client offered, each one tool object as
	// Google spells it — {"urlContext":{}}, {"codeExecution":{}},
	// {"googleMaps":{}} — for an upstream that speaks Gemini, inside
	// Code Assist's envelope too (buildCodeAssistSent). A Gemini client's
	// tools, or the same objects in a Chat request's tools. Left out, a
	// client's URL context and code execution were dropped on every
	// translated route (daoche_wuzui on X). No other API runs them.
	GoogleTools []json.RawMessage

	// Advisor is the model of Claude Code's advisor that magpie runs
	// itself (advisor_serve.go), "" when it doesn't: its calls and results
	// in the conversation are ToolCall and ToolResult parts then
	Advisor string

	// WebAccess is the external_web_access of the client's web_search
	// tool, as it sent it: Codex's web_search mode (false for "cached",
	// true for "live"), which magpie's own search for a model that can't
	// is made in (withWebAccess, #5018)
	WebAccess json.RawMessage

	Fast bool // the client asked for priority processing: service_tier priority (Codex's Fast mode)

	// Ultrafast is Codex's Ultrafast (service_tier "ultrafast"), which a
	// ChatGPT account on a plan with it offers on its models; Fast is set
	// with it, so where there is no Ultrafast the request goes fast
	Ultrafast bool

	// Tier is the service_tier the client sent, as it sent it. It goes on
	// as it is to a provider the user added by its address (OwnTier):
	// a relay of theirs may serve Fast and Ultrafast where magpie can't
	// tell (hsiangron on X: both were left out)
	Tier string

	// OwnTier is set for such a provider (forward_translated.go, as each attempt is
	// built); one that turns the field away is asked again without it
	// (optionalFields)
	OwnTier bool

	// OwnEffort is set when Effort is magpie's own ask, not the client's:
	// auto mode's classifier asked to reason least of a model whose levels
	// aren't known (fitAutoModeClassifier). An upstream that turns it away
	// is asked at low, or without it, as it would have been
	// (ownEffortRefused)
	OwnEffort bool

	// CacheKey is the client's prompt_cache_key (Codex sends its thread's
	// id), which OpenAI, and relays in front of it, route a conversation by
	// to where its prompt is cached.
	CacheKey string

	// Include is a Responses client's include, the extra output it asked
	// for (Codex's reasoning.encrypted_content), which a Responses upstream
	// is asked for too: a relay may refuse a request without it (#315).
	Include []string

	// ClientMetadata and Text are a Responses client's client_metadata
	// (Codex's installation and session ids, which a relay may check, #374)
	// and text (its verbosity), which go on as they were sent when the
	// request is built again for a Responses upstream; no other API takes
	// them. text's format is read into Format.
	ClientMetadata json.RawMessage

	Text json.RawMessage

	// AccessPrograms is a client's access_programs, the program a request
	// asks the model under (OpenAI's Daybreak: {"cyber":"daybreak_blue"}),
	// which Codex CLI sends the ChatGPT backend on every turn it picked one
	// for (codex-rs's ResponsesApiRequest.access_programs). It goes on as it
	// was sent, null and all, when the request is built again for a
	// Responses upstream, whose answer to a value it doesn't take
	// (invalid_access_program) is the client's to read; no other API takes
	// it (magpie-releases#18). Only OpenAI's upstreams are sent it
	// (keepsAccessPrograms, #3172).
	AccessPrograms json.RawMessage

	// Metadata is an Anthropic client's metadata (Claude Code's user_id),
	// which goes on as it was sent when the request is built again for an
	// Anthropic upstream: a relay that serves only Claude Code turns a
	// request without it away (#359).
	Metadata json.RawMessage

	// ImageConfig is a Gemini client's generationConfig.imageConfig, the
	// size and shape it asks an image model to draw at (imageSize,
	// aspectRatio, and Vertex AI's fields beside them), which goes on as
	// it was sent when the request is built again for an upstream that
	// speaks Gemini, inside Code Assist's envelope too
	// (buildCodeAssistSent). Left out, the picture came back at the
	// model's default size (#3820). No other API is known to take it.
	ImageConfig json.RawMessage

	// GenConfig holds a Gemini client's generationConfig keys magpie
	// doesn't read or write itself — topK, seed, the penalties, responseModalities, mediaResolution, speechConfig,
	// responseFormat — which go on as they were sent when the request is
	// built again for an upstream that speaks Gemini's own API (the Gemini
	// one and Vertex AI, geminiRequest): left out, everything else the
	// client asked was dropped (#3937). Code Assist's and Antigravity's
	// envelope has no documented spelling of them, so they are not passed
	// there.
	GenConfig map[string]json.RawMessage

	// Safeguards are the caller's safety context, opaque to the gateway.
	Safeguards json.RawMessage

	SafeguardBeta string

	// Format is the shape the client asked the answer in (structured
	// output: format.go), nil for plain text. Text, a Responses client's,
	// holds it no more: it is asked for again in the upstream's own words.
	Format *Format

	// FormatTold is set when Format was told in the system prompt instead
	// (inSystem): the client still wants the answer as JSON.
	FormatTold bool

	// GeminiCompat is the upstream being Gemini's OpenAI-compatible API
	// (AI Studio's, or a proxy in front of it on this machine or the LAN),
	// which gives the model's thoughts only when asked in thinking_config.
	GeminiCompat bool

	// OffLevel is the level such an API is asked to think at when the
	// client turned reasoning off: Gemini 3 can't stop thinking, and thinks
	// least at minimal, or at its lowest level where it has no minimal or
	// turned minimal away (geminiLevels). "" is minimal.
	OffLevel string

	// Resume is set on a request built to go on with a reply the client
	// already has part of (continuation.go): its last message is that
	// part, an assistant message the model goes on from, not a turn
	// answered.
	Resume bool

	// LastIsTurn is set on a request from a client whose API reads a
	// conversation ending with the assistant's message as a turn already
	// said, to answer after (OpenAI's Chat and Responses), not one to go
	// on from (Anthropic's prefill): to a model that takes no prefill it
	// is asked with a user turn after it (prefill.go).
	LastIsTurn bool

	// Namespaced are the tools a Responses client offered inside a
	// namespace, by the flat name the model is offered them under.
	Namespaced map[string]NamespacedTool

	// LoadedInPlace has a Responses upstream that takes an additional_tools
	// item (loadsInPlace) given a deferred tool a result loaded in such an
	// item right after that result, not in the top-level tools: the tools
	// and the conversation sent before stay as they were, so its prompt
	// cache does (#2660). Every other upstream gets them in tools.
	LoadedInPlace bool

	// CR is set when the model asked is one of the glm-5.3-flash* routes
	// whose replicas stitch CR into a call's arguments (#4256): the
	// arguments reach the client with the stitched CR dropped
	// (tool_args_cr.go).
	CR bool
}

// NamespacedTool is a tool as a Responses client knows it: by its namespace and its
// name in it (Codex's collaboration.spawn_agent). Search is Codex's own
// tool search, offered to the model as a function and handed back as the
// tool_search_call Codex runs. Custom is a custom (freeform) tool, offered
// as a function taking its input, its call handed back as the
// custom_tool_call Codex runs.
type NamespacedTool struct {
	Namespace, Name string
	Search, Custom  bool
}

// EventKind is what a streamed event carries.
type EventKind int

const (
	KStart     EventKind = iota // MsgID, Model, Usage (input side)
	KText                       // Text
	KThink                      // Text (reasoning)
	KSig                        // Text (thinking signature), Name the API that signed it if known
	KToolStart                  // ID, Name
	KToolArgs                   // Text (partial JSON of the arguments)
	KStop                       // Stop
	KUsage                      // Usage
	KError                      // Text
	KSearch                     // Text (the query), Hits: a web search run for the model
	KImage                      // Name (media type), Text (base64): an image the model made
	// KThinkStart: a new block of reasoning begins (Anthropic's thinking
	// block, a Responses reasoning item, ID its id): what follows is not
	// the one before's, even with nothing between them
	KThinkStart
	// KSealed: Text is reasoning the upstream sealed, whole as its API
	// wrote it, Name that API (Part.Sealed): Anthropic's redacted_thinking
	// block, a Responses reasoning item as it was done
	KSealed
	// KTextSig: Text is Gemini's thoughtSignature on the text before it
	KTextSig
	// KAlive: nothing of the reply, only that its provider is still heard
	// from (a keepalive, an event with nothing for the client) after
	// keepaliveGap of nothing else: a reply read in rounds (searchReply)
	// keeps its client alive with it as a translated stream does (#2316)
	KAlive
	// KAdvice: Claude Code's advisor run by magpie (advisor_serve.go), ID
	// the call's, Text the advice, or Code its error_code
	KAdvice
	// KFetch: a page magpie's web_fetch read for the model
	// (search_fetch_card.go), Text the call's input as JSON (the URL, and
	// the offset and max_chars of a piece), Hits the page read,
	// or Code its error_code
	KFetch
)

// Event is one thing a streaming reply said.
type Event struct {
	Kind   EventKind
	Status int // upstream HTTP status for KError, when known
	Text   string
	ID     string
	Name   string
	MsgID  string
	Model  string
	Stop   string // stop | length | tool | filter
	// AnthropicStop is the Messages stop_reason before normalization, for
	// reasons with no distinct Stop value; StopSequence is its stop word.
	AnthropicStop string
	StopSequence  *string
	// Code: for KError, the source error or safety-filter code (rate_limit,
	// server_error, bio_policy, content_filter…); RequestID: the vendor's id for the
	// request the event is of, when it is known by then
	Code             string
	RequestID        string
	Usage            Usage
	Hits             []Hit
	SafeguardResults json.RawMessage
	// StopDetails: Anthropic's stop_details, what its classifier said of
	// a refusal (#1768), carried to the client as it came
	StopDetails json.RawMessage
	// Estimated: the vendor's estimated_tokens on an empty thinking_delta,
	// its live progress beat during a long think (#5390); nil when the
	// delta carried none
	Estimated *int

	// Wait: for KError, how long the vendor said to wait before asking
	// again, when it said; sent on as Retry-After
	Wait time.Duration
	// Resets: for KError, when the limit that refused the request renews,
	// as Anthropic told Claude Code (its rate_limit_event's resetsAt);
	// the account rests till then (resetsHeader)
	Resets time.Time
	// Said: for KError, the vendor's own error as {"error":{…}}, when it
	// said the request itself is at fault; its code and param go to a
	// client answered whole (writeVendorError)
	Said json.RawMessage
	// VendorCode: for KError, the upstream's own code for an error that
	// is no refusal (server_is_overloaded, rate_limit_exceeded,
	// insufficient_quota), for the client's error to say as the vendor
	// said it (streamErrorCode, #9421). Code stays a refusal's: a translated
	// reply with a Code is not continued, nor booked by its Status
	VendorCode string
}

// Usage counts tokens.
type Usage struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	CacheRead  int `json:"cache_read"`
	CacheWrite int `json:"cache_write"`
	// CacheWrite1h is how many of the CacheWrite tokens were written to
	// be kept for an hour, which Anthropic bills at 2× input where a
	// 5-minute write is 1.25×, when its usage says so (cache_creation's
	// ephemeral_1h_input_tokens)
	CacheWrite1h int `json:"cache_write_1h,omitempty"`
	// cacheCreationReported distinguishes a reported zero or pure-5m split
	// from usage that did not report TTLs. It is wire evidence, not a counter.
	CacheCreationReported bool `json:"-"`
	// cacheCreationHasCounts describes the parsed update's own split.
	// It is never accumulated from earlier usage.
	CacheCreationHasCounts bool `json:"-"`
	// cacheUnknown: the reply said its vendor counts no cache tokens
	// (a plugin's magpie_cache_unknown), so a CacheRead of 0 is not a miss
	CacheUnknown bool `json:"-"`
	// searches: the web searches the reply says its model ran with its
	// provider's own tool (searchTally, Claude Code's WebSearch), for the
	// request log's Web search rows and Anthropic's server_tool_use
	// (#5448, #9584)
	Searches int `json:"-"`
	// restart: the usage of a request that goes on with a reply another
	// began (after): its prompt counts are the reply's from now on, a
	// zero too, as what the earlier one counted is the reply's Deferred
	Restart bool `json:"-"`

	Reasoning int `json:"reasoning"`
	// ReasoningContext is the context named by a Responses reply. "-" means
	// the reasoning object omitted the context and "" means no object.
	ReasoningContext string `json:"-"`
	// Served: the model the vendor's reply says answered, when it named
	// one — which may not be the one it was asked for
	Served string `json:"served,omitempty"`
	// Upstream: the provider an aggregator says answered behind it
	// (OpenRouter's "provider": DeepInfra, Novita …), when it says one
	Upstream string `json:"upstream,omitempty"`
	// Counted: the model the reply's usage says the request was counted
	// against (a usage.quota.model, as WorkBuddy's), which may name
	// another than Served: deepseek-v4.1-flash-economy for a reply whose
	// chunks say deepseek-v4.1-flash. Told in the request's details only
	Counted string `json:"counted,omitempty"`
	// RequestID: the id the vendor gave the request, from its reply's
	// headers (Claude Code's own for a subscription); ErrType: what a
	// failed request's error body called the error
	RequestID string `json:"request_id,omitempty"`
	// ResponseID is the final client response ID, independent of request headers.
	ResponseID string `json:"response_id,omitempty"`
	ErrType    string `json:"err_type,omitempty"`
	// Stop is why the upstream said its reply ended, in its own words
	// (stop_reason, finish_reason, a Responses status): "" when it said
	// none, as a stream that just stops does (upstreamStop)
	Stop string `json:"stop,omitempty"`
	// Tier is the service tier the reply says it ran at (upstreamTier),
	// "" when it says none
	Tier string `json:"tier,omitempty"`
	// Deferred is what the reply counted of earlier requests of its
	// conversation or turn, which their own replies couldn't (cUsage's
	// MagpieDeferred, Usage.after): billed with this one and told apart as
	// magpie_deferred (billable, never context, #9584), never added to its
	// prompt
	Deferred *Usage `json:"deferred,omitempty"`
	// Estimated is how much of the counts above is a plugin's estimate
	// rather than its vendor's count (cUsage's MagpieEstimated,
	// plugins#1615; aUsage's Estimated, its cache too, plugins#1917):
	// told to the client, never booked (real, billed)
	Estimated *Usage `json:"estimated,omitempty"`
	// Credits is what the reply said the request cost in its plan's own
	// credits, nil when it said none: WorkBuddy's usage.credit, the
	// figure its app shows on each reply as "Credits Consumed" (#2512)
	Credits *float64 `json:"credits,omitempty"`
	// advised is what the reply says its server-side advisor's calls cost
	// (Anthropic's usage.iterations, advisor_message entries): billed at
	// the advisor model's rates and never in the counts above, so each is
	// a usage row of its own (advisorRows, #6977). A pointer, so Usage is
	// still compared as a value; nil when the reply listed no iterations.
	Advised *AdvisedUse `json:"-"`
}

// AdvisedUse is the advisor calls one reply reported, in the order its
// iterations listed them.
type AdvisedUse struct {
	// model is magpie's id of the advisor model the request named, which
	// its rows are priced by; "" until the route names it (advisedAs)
	Model string
	Calls []AdvisorCall
}

// AdvisorCall is one advisor_message iteration: the model the vendor
// says ran it and its own token counts.
type AdvisorCall struct {
	Served string
	Use    Usage
}

// AdvisedAs is u with its advisor calls named by magpie's id of the
// advisor model the request asked for: the iterations name the vendor's.
func (u Usage) AdvisedAs(model string) Usage {
	if u.Advised != nil && model != "" {
		a := *u.Advised
		a.Model = model
		u.Advised = &a
	}
	return u
}

// billed is what the request is billed for: its own count, and what it
// counted of earlier ones (Deferred).
// cacheNotCounted is whether the vendor counted no cache for this usage:
// it said so (cacheUnknown) and no try of it reported a cache token. The
// Routing page and the ledger leave such a prompt out of a hit rate (#3464).
func (u Usage) CacheNotCounted() bool {
	return u.CacheUnknown && u.CacheRead+u.CacheWrite == 0
}

func (u Usage) Billed() Usage {
	u = u.Real()
	if d := u.Deferred; d != nil {
		u.Input += d.Input
		u.Output += d.Output
		u.CacheRead += d.CacheRead
		u.CacheWrite += d.CacheWrite
		u.CacheWrite1h += d.CacheWrite1h
		u.Reasoning += d.Reasoning
		u.Deferred = nil
	}
	return u
}

// Real is u without what a plugin said it estimated (Estimated): only the
// counts its vendor gave, which are what magpie books. The client was told
// u as it was.
func (u Usage) Real() Usage {
	if e := u.Estimated; e != nil {
		u.Input = max(u.Input-e.Input, 0)
		u.Output = max(u.Output-e.Output, 0)
		// a window told as read or written (aUsage's Estimated)
		u.CacheRead = max(u.CacheRead-e.CacheRead, 0)
		u.CacheWrite = max(u.CacheWrite-e.CacheWrite, 0)
		u.CacheWrite1h = min(u.CacheWrite1h, u.CacheWrite)
		u.Estimated = nil
	}
	return u
}

// Prompt is every token the prompt came to, as OpenAI's and Gemini's
// counts have it: Anthropic's leaves out what was read from its cache and
// what was written to it.
func (u Usage) Prompt() int {
	return u.Input + u.CacheRead + u.CacheWrite
}

// PromptCount is a stream's prompt as one count, for a wire whose prompt
// count takes in what was read from the cache and written to it (Chat's
// prompt_tokens, Gemini's promptTokenCount), when its chunks count it
// more than once. A chunk naming the prompt but not its cache, after one
// that named both, left Input the whole prompt beside the cache read
// still held from before: the whole reply's usage (Usage.add keeps each
// field's last non-zero) told the cache twice, and a Responses client's
// input_tokens was the prompt and the cache together, its hit rate under
// half (cyberestro on X). So the prompt, the cache read and the cache
// write are each the last the reply named, and Input is what they leave.
type PromptCount struct{ prompt, read, write int }

// Fit is u, a chunk's usage whose whole prompt is prompt (0 if the chunk
// didn't count it), with its prompt counts as the reply's so far.
func (p *PromptCount) Fit(u Usage, prompt int) Usage {
	if prompt > 0 {
		p.prompt = prompt
	}
	if u.CacheRead > 0 {
		p.read = u.CacheRead
	}
	if u.CacheWrite > 0 {
		p.write = u.CacheWrite
	}
	u.Input = max(p.prompt-p.read-p.write, 0)
	u.CacheRead, u.CacheWrite = p.read, p.write
	return u
}

func (u *Usage) Add(v Usage) {
	if v.Restart {
		u.Input, u.CacheRead, u.CacheWrite, u.CacheWrite1h = v.Input, v.CacheRead, v.CacheWrite, v.CacheWrite1h
	}
	if v.Input > 0 {
		u.Input = v.Input
	}
	if v.Output > 0 {
		u.Output = v.Output
	}
	if v.CacheRead > 0 {
		u.CacheRead = v.CacheRead
	}
	if v.CacheWrite > 0 {
		u.CacheWrite = v.CacheWrite
	}
	if v.CacheWrite1h > 0 {
		u.CacheWrite1h = v.CacheWrite1h
	}
	u.CacheCreationReported = u.CacheCreationReported || v.CacheCreationReported
	u.CacheUnknown = u.CacheUnknown || v.CacheUnknown
	u.Searches = max(u.Searches, v.Searches)
	if v.Reasoning > 0 {
		u.Reasoning = v.Reasoning
	}
	if v.ReasoningContext != "" {
		u.ReasoningContext = v.ReasoningContext
	}
	if v.Served != "" {
		u.Served = v.Served
	}
	if v.Upstream != "" {
		u.Upstream = v.Upstream
	}
	if v.Counted != "" {
		u.Counted = v.Counted
	}
	if v.Tier != "" {
		u.Tier = v.Tier
	}
	if v.RequestID != "" {
		u.RequestID = v.RequestID
	}
	if v.ResponseID != "" {
		u.ResponseID = v.ResponseID
	}
	if v.ErrType != "" {
		u.ErrType = v.ErrType
	}
	if v.Stop != "" {
		u.Stop = v.Stop
	}
	if v.Deferred != nil {
		u.Deferred = v.Deferred
	}
	if v.Estimated != nil {
		u.Estimated = v.Estimated
	}
	if v.Credits != nil {
		u.Credits = v.Credits
	}
	// a stream's message_delta lists every iteration so far, the earlier
	// ones again: the latest list stands for the reply's
	if v.Advised != nil {
		u.Advised = v.Advised
	}
}

// Result is a whole reply, for non-streaming clients.
type Result struct {
	ID               string
	Model            string
	Parts            []Part
	Stop             string
	AnthropicStop    string
	StopSequence     *string
	Usage            Usage
	SafeguardResults json.RawMessage
	StopDetails      json.RawMessage
}

// Collector assembles a Result from events. Encoders use the same logic to
// know what the reply contained so far.
type Collector struct {
	Result Result
	args   strings.Builder // arguments of the open tool call
	// text is what the part at textAt-1 has had added to its text since,
	// written into the part by flush: adding each delta to the part's
	// string copied the whole reply so far every time
	text   strings.Builder
	textAt int
	// fresh: a KThinkStart said the next reasoning is a block of its own
	fresh bool
	Err   string
	// the error's status and kind, as its event gave them
	ErrStatus int
	ErrCode   string
	ErrSaid   json.RawMessage
	ErrVendor string // the vendor's own code (Event.VendorCode)
	ErrResets time.Time
}

func (c *Collector) last(k Kind) *Part {
	if n := len(c.Result.Parts); n > 0 && c.Result.Parts[n-1].Kind == k {
		return &c.Result.Parts[n-1]
	}
	return nil
}

// open is the reasoning the next of it goes on: the last part, when it is
// reasoning not sealed whole, and no new block has begun since.
func (c *Collector) open() *Part {
	if c.fresh {
		return nil
	}
	if p := c.last(Thinking); p != nil && len(p.Sealed) == 0 {
		return p
	}
	return nil
}

// grow adds s to the text of the part at i, the last one.
func (c *Collector) grow(i int, s string) {
	if c.textAt != i+1 {
		c.flush()
		c.text.WriteString(c.Result.Parts[i].Text)
		c.textAt = i + 1
	}
	c.text.WriteString(s)
}

// flush writes the text grow gathered into its part.
func (c *Collector) flush() {
	if c.textAt > 0 {
		c.Result.Parts[c.textAt-1].Text = c.text.String()
		c.text = strings.Builder{}
		c.textAt = 0
	}
}

func (c *Collector) closeTool() {
	if p := c.last(ToolCall); p != nil && p.Args == nil {
		s := strings.TrimSpace(c.args.String())
		if s == "" {
			s = "{}"
		}
		p.Args = json.RawMessage(s)
		c.args.Reset()
	}
}

func (c *Collector) Add(ev Event) {
	if len(ev.SafeguardResults) > 0 {
		c.Result.SafeguardResults = ev.SafeguardResults
	}
	if len(ev.StopDetails) > 0 {
		c.Result.StopDetails = ev.StopDetails
	}
	switch ev.Kind {
	case KStart:
		c.Result.ID, c.Result.Model = ev.MsgID, ev.Model
		c.Result.Usage.Add(ev.Usage)
	case KText:
		if p := c.last(Text); p != nil {
			c.grow(len(c.Result.Parts)-1, ev.Text)
		} else {
			c.closeTool()
			c.Result.Parts = append(c.Result.Parts, Part{Kind: Text, Text: ev.Text})
		}
	case KThinkStart:
		c.fresh = true
		return
	case KThink:
		if p := c.open(); p != nil {
			c.grow(len(c.Result.Parts)-1, ev.Text)
		} else {
			c.closeTool()
			c.Result.Parts = append(c.Result.Parts, Part{Kind: Thinking, Text: ev.Text})
		}
	case KSig:
		// a block signed with no text in it (Claude's thinking when its
		// display is omitted) is a block all the same (#1445)
		if p := c.open(); p != nil {
			p.Signature += ev.Text
			if ev.Name != "" {
				p.SignedBy = ev.Name
			}
		} else if c.fresh {
			c.closeTool()
			c.Result.Parts = append(c.Result.Parts, Part{Kind: Thinking, Signature: ev.Text, SignedBy: ev.Name})
		}
	case KSealed:
		// a Responses item's summary came before it as reasoning of its
		// own: the item is that reasoning, sealed
		if p := c.open(); p != nil && ev.Name == SealResponses && p.Signature == "" {
			p.Sealed, p.SealedBy = json.RawMessage(ev.Text), ev.Name
		} else {
			c.closeTool()
			c.Result.Parts = append(c.Result.Parts, Part{Kind: Thinking, Sealed: json.RawMessage(ev.Text), SealedBy: ev.Name})
		}
	case KTextSig:
		if p := c.last(Text); p != nil && p.Signature == "" {
			p.Signature = ev.Text
		} else {
			c.closeTool()
			c.Result.Parts = append(c.Result.Parts, Part{Kind: Text, Signature: ev.Text})
		}
	case KToolStart:
		c.closeTool()
		c.Result.Parts = append(c.Result.Parts, Part{Kind: ToolCall, ID: ev.ID, Name: ev.Name})
	case KToolArgs:
		c.args.WriteString(ev.Text)
	case KStop:
		c.closeTool()
		c.Result.Stop = ev.Stop
		c.Result.AnthropicStop, c.Result.StopSequence = ev.AnthropicStop, ev.StopSequence
	case KUsage:
		c.Result.Usage.Add(ev.Usage)
		c.Result.Usage.Add(Usage{RequestID: ev.RequestID})
		if ev.Model != "" {
			c.Result.Model = ev.Model // another model went on with the reply
		}
	case KError:
		c.Err, c.ErrStatus, c.ErrCode, c.ErrSaid, c.ErrResets = ev.Text, ev.Status, ev.Code, ev.Said, ev.Resets
		c.ErrVendor = ev.VendorCode
	case KSearch:
		c.closeTool()
		c.Result.Parts = append(c.Result.Parts, Part{Kind: Search, Text: ev.Text, Hits: ev.Hits})
	case KImage:
		c.closeTool()
		c.Result.Parts = append(c.Result.Parts, Part{Kind: Image, MediaType: ev.Name, Data: ev.Text})
	case KAdvice:
		c.closeTool()
		c.Result.Parts = append(c.Result.Parts, Part{Kind: Advice, ID: ev.ID, Text: ev.Text, Name: ev.Code})
	case KFetch:
		c.closeTool()
		c.Result.Parts = append(c.Result.Parts, Part{Kind: Fetch, Text: ev.Text, Hits: ev.Hits, Name: ev.Code})
	}
	switch ev.Kind {
	case KStart, KUsage, KError, KAlive:
	default:
		// what began has had its first content, or something else came
		c.fresh = false
	}
}

func (c *Collector) Finish() Result {
	c.flush()
	c.closeTool()
	// a reply of tool calls ended "stop" (a relay's end_turn beside its
	// tool_use blocks, 蓝猫 on Discord) is the client's to run the calls
	// of: told it stopped, an agent ends its turn there
	if c.Result.Stop == "" || c.Result.Stop == "stop" {
		c.Result.Stop = "stop"
		for _, p := range c.Result.Parts {
			if p.Kind == ToolCall {
				c.Result.Stop = "tool"
			}
		}
	}
	return c.Result
}

// SaidAnything reports whether a reply has more than thinking: text, a
// call, a search or an image. A turn that only thought and then failed is
// the failure, not an answer with nothing in it.
func SaidAnything(parts []Part) bool {
	for _, p := range parts {
		if p.Kind != Thinking {
			return true
		}
	}
	return false
}

// SaidSomething is SaidAnything with text that says nothing (spaces,
// newlines) left out: a reply of a lone space that then failed in its
// stream is the failure, told as one and asked again, as a streamed one
// is, not a finished answer of a space.
func SaidSomething(parts []Part) bool {
	for _, p := range parts {
		if p.Kind == Thinking || p.Kind == Text && strings.TrimSpace(p.Text) == "" {
			continue
		}
		return true
	}
	return false
}

// ArgsOf is a tool call's arguments as a JSON object, never empty.
func ArgsOf(p Part) json.RawMessage {
	if len(p.Args) == 0 || strings.TrimSpace(string(p.Args)) == "" {
		return json.RawMessage("{}")
	}
	return p.Args
}

// ArgsString is the same as a string, for the APIs that want one.
func ArgsString(p Part) string { return string(ArgsOf(p)) }

// ParseArgs turns the string form of arguments into an object; a string
// that is not JSON is wrapped so nothing is lost.
func ParseArgs(s string) json.RawMessage {
	s = strings.TrimSpace(s)
	if s == "" {
		return json.RawMessage("{}")
	}
	// checked where it lies: []byte(s) for json.Valid was a second copy
	// of every call's arguments on every request a Chat client sent
	if strings.HasPrefix(s, "{") && fastjson.Check(unsafe.Slice(unsafe.StringData(s), len(s))) {
		return json.RawMessage(s)
	}
	b, _ := json.Marshal(map[string]string{"input": s})
	return b
}

// JoinedText joins the text parts of a message.
func JoinedText(parts []Part) string {
	var b strings.Builder
	for _, p := range parts {
		if p.Kind == Text {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// EffortOf normalises the reasoning effort names the APIs use.
func EffortOf(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "minimal", "none":
		return "low"
	case "low", "medium", "high", "xhigh", "max":
		return strings.ToLower(s)
	case "ultra": // Codex's max, with its own agents to hand work to
		return "max"
	case "persistent":
		return "persistent"
	}
	// a vendor's own word for a level (Trae's light, extra_high), which
	// an agent sends for a model listing it; fitted back to the model's
	// own word on the way out (FitEffort)
	if l, ok := catalog.EffortAliases[strings.ToLower(strings.TrimSpace(s))]; ok {
		return l
	}
	return ""
}

// EffortRank orders the reasoning levels agents and vendors name.
var EffortRank = catalog.EffortRank

// ByStrength is efforts weakest first, in EffortRank's order; a level it
// doesn't know keeps its place among the others of its kind, after them.
func ByStrength(efforts []string) []string {
	rank := func(e string) int {
		if i := slices.Index(EffortRank, e); i >= 0 {
			return i
		}
		return len(EffortRank)
	}
	out := slices.Clone(efforts)
	slices.SortStableFunc(out, func(a, b string) int { return rank(a) - rank(b) })
	return out
}

// FitEffort is the level of the model's own nearest the one asked for — a
// tie goes up — or the one asked for when the model's aren't known. Codex
// asks "medium" of a model it was given no levels for, and an agent's
// setting can outlive the model it was picked for; GLM-5.3 takes low, high
// and max only.
//
// Codex's ultra is no API's level, whatever a list says (ChatGPT's lists
// it for Codex's picker; magpie offers it on Copilot's gpt-6.1-sol, #656):
// it is sent as max, or the nearest the model has below it.
func FitEffort(want string, levels []string) string {
	if want == "persistent" {
		if slices.Contains(levels, want) {
			return want
		}
		want = "max"
	}
	if want == "ultra" {
		want = "max"
		levels = slices.DeleteFunc(slices.Clone(levels), func(l string) bool { return l == "ultra" })
	}
	return catalog.NearestEffort(want, levels)
}

// ResponsesEffort reads the Responses API's spelling for Persistent.
func ResponsesEffort(s string) string {
	if strings.EqualFold(strings.TrimSpace(s), "disabled") {
		return "persistent"
	}
	return EffortOf(s)
}

// BudgetOf is the Anthropic thinking budget for an effort level.
func BudgetOf(effort string) int {
	switch effort {
	case "low":
		return 4096
	case "medium":
		return 10000
	case "high":
		return 24000
	case "xhigh", "max", "persistent":
		return 32000
	}
	return 10000
}

// ThinkingBudget is the Anthropic thinking budget the gateway reads an
// effort level as, for an agent's config that has to name one (ZCode's).
func ThinkingBudget(effort string) int { return BudgetOf(EffortOf(effort)) }

// EffortOfBudget goes the other way, for Anthropic clients asking others.
func EffortOfBudget(n int) string {
	switch {
	case n <= 0:
		return ""
	case n <= 4096:
		return "low"
	case n <= 12000:
		return "medium"
	case n <= 24000:
		return "high"
	}
	return "xhigh"
}

// CarryUpdate keeps this message's known 1h writes when a partial split
// reports only 5m counts, then adds usage from earlier messages
// (after).
func (u Usage) CarryUpdate(this, before Usage) Usage {
	if u.CacheWrite1h == 0 && u.CacheCreationHasCounts {
		u.CacheWrite1h = this.CacheWrite1h
	}
	return u.After(before, true)
}

// After is u, the usage of the request answering now, as told the
// client of a reply that earlier requests began (before): another try,
// the message after Claude Code's own tool call, a search round. What
// they wrote out was streamed to the client as it came, so their output
// and reasoning are added to this one's. Their prompt (input, cache
// reads and writes) is billed as the reply's Deferred and told apart in
// usage.magpie_deferred (billable, never context, #9584), never folded
// into its own prompt: a client reads the last reply's prompt back as
// how full its conversation is, and each later request re-sent what the
// earlier one had, so a reply told the sum read twice its size and
// Claude Code compacted early (sleepy_shibe on Discord; WorkBuddy,
// #5115). update is whether u only updates what the client was told (a
// message_delta), so only the counts it has are added to.
func (u Usage) After(before Usage, update bool) Usage {
	b := before.Billed()
	u = u.Plus(Usage{Output: b.Output, Reasoning: b.Reasoning}, update)
	if b.Input+b.CacheRead+b.CacheWrite+b.CacheWrite1h == 0 {
		return u
	}
	d := Usage{Input: b.Input, CacheRead: b.CacheRead, CacheWrite: b.CacheWrite, CacheWrite1h: b.CacheWrite1h}
	if own := u.Deferred; own != nil {
		d.Input += own.Input
		d.Output += own.Output
		d.CacheRead += own.CacheRead
		d.CacheWrite += own.CacheWrite
		d.CacheWrite1h += own.CacheWrite1h
		d.Reasoning += own.Reasoning
	}
	u.Deferred = &d
	return u
}

// Plus adds v's counts to u's; only to those u has, when it only updates
// what the client was told.
func (u Usage) Plus(v Usage, only bool) Usage {
	if only && u.CacheWrite > 0 && !u.CacheCreationHasCounts && u.CacheWrite1h == 0 {
		u.CacheCreationReported = false
	}
	for _, f := range []struct{ a, b *int }{{&u.Input, &v.Input}, {&u.Output, &v.Output}, {&u.CacheRead, &v.CacheRead}, {&u.Reasoning, &v.Reasoning}} {
		if *f.a > 0 || !only {
			*f.a += *f.b
		}
	}
	writes := u.CacheWrite > 0
	if writes || !only {
		u.CacheWrite += v.CacheWrite
	}
	if u.CacheWrite1h > 0 || u.CacheCreationHasCounts || !only {
		u.CacheWrite1h += v.CacheWrite1h
	}
	if !only {
		u.CacheCreationReported = u.CacheCreationReported || v.CacheCreationReported
	}
	return u
}

// Format is the shape a client asked the answer to come in (structured
// output), read from whichever API it spoke: Responses' text.format,
// Chat's response_format, Anthropic's output_config.format, Gemini's
// generationConfig.responseMimeType with its schema. Each API it is built
// for again asks for it in its own words; one that can't is told it in
// the system prompt (inSystem).
type Format struct {
	// Type is "json_schema" (Schema holds the schema the answer fits) or
	// "json_object" (any JSON object).
	Type string
	// Name and Description are json_schema's, as OpenAI's APIs take them;
	// Name is "response" where the client's API has none.
	Name, Description string
	Schema            json.RawMessage
	// Strict is the client's strict, nil when it said none.
	Strict *bool
	// told is a JSON object the system prompt already asks for in words:
	// a schema's (asObject) or a Gemini client's any JSON value
	// (parseGemini), which inSystem doesn't say again.
	Told bool
}

// AnswerSchema is the JSON schema the answer has to fit, nil when there is none
// (no format, or any JSON object).
func (f *Format) AnswerSchema() json.RawMessage {
	if f == nil || f.Type != "json_schema" {
		return nil
	}
	return f.Schema
}

// Responses is the format as Responses' text.format says it.
func (f *Format) Responses() map[string]any {
	if f.Type != "json_schema" {
		return map[string]any{"type": "json_object"}
	}
	out := map[string]any{"type": "json_schema", "name": f.Name, "schema": f.Schema}
	if f.Description != "" {
		out["description"] = f.Description
	}
	if f.Strict != nil {
		out["strict"] = *f.Strict
	}
	return out
}

// Chat is the format as Chat's response_format says it.
func (f *Format) Chat() map[string]any {
	if f.Type != "json_schema" {
		return map[string]any{"type": "json_object"}
	}
	js := map[string]any{"name": f.Name, "schema": f.Schema}
	if f.Description != "" {
		js["description"] = f.Description
	}
	if f.Strict != nil {
		js["strict"] = *f.Strict
	}
	return map[string]any{"type": "json_schema", "json_schema": js}
}

// Instruction is the format said in words, for a model whose API can't be
// asked for it: Anthropic's Messages for any JSON object (its
// output_config.format takes a schema only), a bridge to a vendor's own
// API, or an upstream that turned the field away (formatRefused).
func (f *Format) Instruction() string {
	if s := f.AnswerSchema(); len(s) > 0 {
		return "Respond with a single JSON value and nothing else, matching this JSON schema:\n" + string(s) + "."
	}
	return "Respond with a single JSON object and nothing else."
}
