package gateway

import (
	"encoding/json"
	"slices"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/toolschema"
)

// Request is a call to a model as the gateway serves it: what the client
// asked (ir.Request), and what the gateway learns and decides of it on the
// way, which no API carries.
type Request struct {
	ir.Request

	// clientCache is non-nil only for a request read with its client's
	// marks: the Claude bridge's explicit opt-in, and a Messages ask
	// translated to an Anthropic upstream (parseTranslated, #4571).
	clientCache *claude.ClientCache

	// asSent holds the Anthropic-only request shapes that a Messages
	// rebuild can keep through the IR.
	asSent          bool
	systemAsSent    json.RawMessage
	systemSaid      string
	placeholder     json.RawMessage
	placeholderAt   int
	advisorAt       int
	advisorDeferred bool

	// cacheTTL is how long a Claude bridge run started for the request
	// keeps its prompt cache (claudeRunTTL), which the marks magpie adds
	// follow (runMark); "" is an hour
	cacheTTL string

	// askedTTL is the longest TTL the request's own cache marks ask for
	// (askedCacheTTL), "" for one that marks nothing or came in another API
	askedTTL string

	// bareTTL: askedTTL is five minutes only by marks that name no ttl
	// (bareMarksNoPick)
	bareTTL bool

	// pickedTTL is the cache lifetime the user of the computer the
	// request's Claude Code runs on picked, "default" for none, "" when
	// unknown (claudeTTLOf)
	pickedTTL string

	// leanPrompt has the Claude bridge give the caller's instructions as
	// the run's system prompt, in place of Claude Code's (ClaudeLeanPrompt).
	leanPrompt bool

	// appendPrompt: the Claude bridge gives the caller's instructions
	// after Claude Code's own system prompt (appendsPrompt), set as the
	// run starts.
	appendPrompt bool

	// envElsewhere: the caller's instructions name a working directory the
	// Claude bridge's run is not in (a client on another computer, or in
	// Windows with Claude Code in WSL), so the run's own prompt describes
	// another machine than the one the tools run on (claude.EnvElsewhereNote).
	envElsewhere bool

	// envInTurns: that working directory is named in a message (Claude
	// Code's environment as a {role: "system"} message, or as a
	// <system-reminder> in the user's turn), not in the caller's
	// instructions (claude.EnvTurnsNote).
	envInTurns bool

	// envDir: that working directory, as the caller names it.
	envDir string

	// envUnknown: the caller is on another computer (remoteCaller) and its
	// instructions name no working directory, so the run's own prompt
	// describes a machine no tool runs on, and nothing says which does
	// (claude.EnvUnknownNote).
	envUnknown bool

	// remoteCaller: the request came from another computer (not local).
	remoteCaller bool

	// instructionsKept is set on a request whose read kept the client's
	// instruction roles in its messages (readResponsesFor, #2532): a
	// Responses client's own system and developer items, which a relay
	// may be checking them by. A translated request's system message
	// (Claude Code's environment, envInTurns) has no such standing:
	// buildResponses folds it into the instructions, as the Chat and
	// Anthropic builds do (#4632).
	instructionsKept bool

	// branch, for the Claude bridge, is the session of the run whose
	// reply made the calls this request answers after another request
	// did: its run branches off it there (subscriptionBridge.branch).
	branch *claude.SavedSession

	// runTold, for the Claude bridge, sets what a run started for this
	// request is told (its tools, magpie's search and answer tools)
	// before its agent starts, so the first call it reads is named by them
	runTold func(*subscriptionRun)

	// told, for the Claude bridge's interactive mode, is a run's being
	// told the conversation whole, not given it as a transcript
	// (replaySession), as after Claude Code couldn't go on from one
	told bool

	// replayed: the run started was given the conversation as a
	// transcript (replaySession)
	replayed bool

	// interactive, for the Claude bridge, is that the run answering this
	// request is Claude Code's interactive mode, not claude -p: what a
	// refusal it ends in is told with (thirdPartyRefused, #4503)
	interactive bool

	// tuiRefused, for the Claude bridge, is a request whose agent's
	// system prompt Anthropic refused in the interactive mode as a
	// third-party app's (#4503): its run is claude -p, which is served
	// such prompts, with the interactive mode on all the same
	// (thirdPartyPrint)
	tuiRefused bool

	// unpasted, for the Claude bridge, is a request whose message Claude
	// Code's interactive mode didn't take, or one with images on a
	// machine where it didn't take an image (ok123now on X): its run is
	// claude -p, with the interactive mode on all the same
	unpasted bool

	// hourMarks has the cache marks magpie adds on Anthropic's Messages
	// (anthropicBody) last an hour: a Responses client's (Codex's), whose
	// turns are often more than five minutes apart and whose own vendor
	// keeps a thread's prompt cached an hour (chatGPTCold). Off when the
	// client asked prompt_cache_retention "in_memory", or the upstream
	// turned the ttl away (hourMarksRefused).
	hourMarks bool

	// videoOff is set on a request built for a model known not to take
	// video (videoInput): a video of an earlier turn is told of in words
	// (ir.AttachmentText) where it would go as a video block (video_input.go)
	videoOff bool

	// audioOn is set on a request built for a plugin's model known to
	// take audio (takesAudio): a sound given inline goes to it as an audio
	// block on Messages. Anthropic's own API has none, and a vendor or
	// relay speaking Messages may turn one away, so to any other it is
	// told of in words. On Responses it is set for a Codex account's model
	// that takes audio, which is sent the sound as Codex sends one
	// (codex_audio.go).
	audioOn bool

	// signer, on a request built for chat completions, is the provider
	// it goes to: a tool call's Gemini signature that provider gave goes
	// back to it in extra_content, whatever its host (buildChat)
	signer string

	// draws asks the model for images beside text: a drawing asked on
	// Gemini's API of a model not named for images (drawCodeAssist).
	draws bool

	// hideThoughts marks a Gemini client that didn't ask includeThoughts:
	// its whole reply goes without thought parts, as Google's does
	// (render). A stream still carries them: the loop guard reads a
	// stream as the client is sent it, and would miss a loop it isn't sent.
	hideThoughts bool

	// strictSaid has a Chat request's tools say strict as each is set,
	// false included, as OpenCode's own do: Zen's free tier
	// (zenFreeTools).
	strictSaid bool

	// openCodeOut, when not 0, has a Chat request's body go as OpenCode
	// 2.4.4 sends it (openCodeChatBody), with this max_completion_tokens
	// when the client named none: Zen's free tier and Go's free models
	// (zenPrompt).
	openCodeOut int

	// subagent: the request is from a subagent the agent started, as
	// Claude Code (x-claude-code-agent-id) and Codex (collab_spawn) tell
	// it, for a rule's subagent condition. Other agents don't say.
	subagent bool

	// systemParts: each block of the system prompt as the client sent it
	// (Anthropic's system blocks, a system or developer message, Responses'
	// instructions), before magpie adds to or joins them, for a rule's
	// system condition (SucroseMoE on X). systemRaw holds the ones still
	// as JSON (a string or text blocks), read only when a rule asks
	// (systemTexts): a Claude Code system prompt is tens of KB.
	systemParts []string

	systemRaw []json.RawMessage

	// googleRefused is a Gemini-looking Chat route (geminiCompat) whose
	// backend said it takes no google field (wire.GoogleFieldsRefused: Poe
	// behind OmniRoute, #7821): its tool calls go without
	// extra_content.google (#7935).
	googleRefused bool

	// Free is, for a Gemini model, each tool's free objects and untyped
	// values, by its name: sent as JSON text, they reach the client read
	// back with their original value kind (toolschema/gemini_free.go, #7363,
	// #9073). nil once the reply comes from Gemini's own API or Code Assist,
	// which are sent the schema whole.
	Free map[string][]toolschema.FreeArgPath
}

// systemTexts is each block of the system prompt as the client sent it
// (systemParts, systemRaw).
func (r *Request) systemTexts() []string {
	out := slices.Clone(r.systemParts)
	for _, raw := range r.systemRaw {
		var s string
		if fastjson.Decode(raw, &s) == nil {
			if s != "" {
				out = append(out, s)
			}
			continue
		}
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if fastjson.Decode(raw, &blocks) == nil {
			for _, b := range blocks {
				if b.Text != "" && (b.Type == "text" || b.Type == "input_text") {
					out = append(out, b.Text)
				}
			}
		}
	}
	return out
}

// lastUserTexts is each text of the request's last user message as the
// client sent it, the agent's reminders and all; none when that message
// holds only tool results.
func lastUserTexts(r *Request) []string {
	for i := len(r.Messages) - 1; i >= 0; i-- {
		if r.Messages[i].Role != "user" {
			continue
		}
		var out []string
		for _, p := range r.Messages[i].Parts {
			if p.Kind == ir.Text && p.Text != "" {
				out = append(out, p.Text)
			}
		}
		return out
	}
	return nil
}
