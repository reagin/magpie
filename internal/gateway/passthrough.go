package gateway

import (
	"io"
	"net/http"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/toolschema"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

// passthrough relays a request the provider understands as-is, with the
// model name swapped for the provider's own. The token counts the reply
// carries are read on the way past into u. done is false, with nothing
// written, when the provider serves the model on another of its endpoints
// but not this one.
func (s *Server) passthrough(w http.ResponseWriter, r *http.Request, p provider.Provider, proto provider.Protocol, model string, body []byte, u *ir.Usage) (status int, msg string, done bool) {
	t := &passTurn{s: s, w: w, r: r, p: p, proto: proto, model: model, body: body, u: u}
	if a := asSentFor(t.r.Context(), p, proto); a != nil {
		// a plugin that wants the agent's request as it came
		// (plugin_as_sent.go)
		return s.relayAsSent(t.w, t.r, p, proto, model, a, u)
	}
	t.nameModel()
	if t.relModel != nil {
		defer t.relModel()
	}
	t.shapeAsk()
	// a model that wants its reasoning text back (#388, #1104)
	t.replay = proto == provider.Responses && (wire.ReplaysReasoning(model, p.VendorHost()) || wire.ReplaysReasoning(t.upstream, p.VendorHost()))
	switch proto {
	case provider.Responses:
		t.responsesBody()
	case provider.Chat:
		t.chatBody()
	case provider.Gemini:
		t.geminiBody()
	case provider.Anthropic:
		t.anthropicBody()
	}
	if t.relThink != nil {
		defer t.relThink()
	}
	t.fitEffort()
	t.choosePath()
	t.dropRefused()
	t.deltaInput()
	if t.send() {
		return t.status, t.msg, t.done
	}
	if t.res.StatusCode >= 400 && p.PassesErrors() {
		// the user leaves its errors to the client (errors=pass): the
		// vendor's error goes as it came, and nothing is asked again in
		// another shape. Above, magpie only took back its own: a
		// signature it gave, the previous response it named
		defer t.res.Body.Close()
		u.RequestID = requestID(t.res.Header)
		status, msg := passError(t.w, p, proto, proto, t.res, u)
		return status, msg, true
	}
	if t.retryFormat() {
		return t.status, t.msg, t.done
	}
	if t.retryFields() {
		return t.status, t.msg, t.done
	}
	if t.retryEffort() {
		return t.status, t.msg, t.done
	}
	defer t.res.Body.Close()
	if t.vendorError() {
		return t.status, t.msg, t.done
	}
	if t.remote != nil && t.res.Header.Get(KeptTurnHeader) != "" {
		// the other magpie kept the turn: what it answered is kept here
		// once relayed, for the next turn's delta (remote_delta.go)
		var kept func()
		t.res.Body, kept = t.remote.tee(t.res.Body, t.res.Header.Get("Content-Type"))
		defer kept()
	}
	t.startReply()
	defer func() { u.Add(t.sniff.usage().AdvisedAs(t.advisor)) }()
	t.filters()
	bufp := passBufs.Get().(*[]byte)
	defer putPassBuf(bufp)
	t.buf = *bufp
	if t.stream() {
		return t.status, t.msg, t.done
	}
	t.drain()
	if t.endReply() {
		return t.status, t.msg, t.done
	}
	return t.res.StatusCode, t.sniff.failed, true
}

// passTurn is one request passthrough relays: what it was given, and what
// each step works out for the steps after it.
type passTurn struct {
	// what passthrough was given
	s     *Server
	w     http.ResponseWriter
	r     *http.Request
	p     provider.Provider
	proto provider.Protocol
	model string
	body  []byte
	u     *ir.Usage

	// what it returns, once a step ends it (answer)
	status int
	msg    string
	done   bool

	// set by nameModel

	// the reply limit the client named, read before the body is rewritten:
	// a reply cut at its length that said nothing is a void to fail at
	// once, unless it was asked for little (#2972)
	capped int

	upstream string
	cuts     modelCuts
	relModel func()
	billed   bool

	// set by shapeAsk
	wholeMessages bool
	byTrigger     bool

	// a client that asked for one body, of an account that only streams:
	// asked streamed, the stream read here (gathered)
	gather *gathered

	// set by passthrough
	replay bool

	// set by responsesBody
	searchAsSent  bool // a client's tool search sent as it came (searchesAsSent)
	searchInPlace bool // and as a function, what it found in additional_tools
	searchFn      bool // Codex's tool search sent as a function

	// set by geminiBody
	geminiWhole bool // a Gemini client's generateContent

	// set by anthropicBody
	toolSeen map[string]bool // the call ids the client holds (tool_use_ids.go)
	advisor  string          // magpie's id of the advisor model asked for
	relThink func()          // lets go of what the body's thinking rewrite holds

	// set by choosePath
	path string

	// set by dropRefused
	turnAfter       bool
	dropImage       bool
	preDeepSeek     []byte
	deepseekSwapped bool

	// a Grok subscription is given Codex's namespaced functions flat
	// (grokBody), and Zed's plugin likewise (ZedBody); a call to one goes
	// back under its namespace (#404). Any vendor asked as Codex sends it
	// has its namespaced calls read by Codex: one without the empty
	// encrypted_function_args list reads as sealed (#3183). OpenAI's own
	// API and a ChatGPT account answer the mark themselves, and their
	// replies go back as they came.
	named map[string]ir.NamespacedTool

	// a ChatGPT account is given a declared tool whose name its backend
	// refuses under another; a call to it goes back by the agent's
	// (provider/codex/names.go)
	renamed map[string]string

	// set by deltaInput
	asSent    []byte
	sentWhole []byte
	delta     bool
	remote    *remoteTurn

	// set by send
	res *http.Response
	err error

	// set by startReply
	rd        io.Reader
	sse       bool
	client    http.ResponseWriter
	wholeHold bool
	f         http.Flusher
	sniff     *usageSniffer

	// set by filters
	tidy *chatTidy

	// calls a model wrote into its text are made calls (textcalls)
	written interface {
		Write([]byte) []byte
		Flush() []byte
	}

	// a reply that came whole: JSON, or one under text/plain or no type
	// that eventStream found isn't a stream
	whole *chatWhole

	sigs   *sigTidy
	search *searchTidy
	spaces *nsTidy

	// a reasoning item another vendor wrote with its text in it, in a reply
	// relayed as it came, made into one magpie could have (#2855): the
	// client stores what it is handed and replays it where OpenAI's rules
	// hold, on magpie or off it
	made *reasoningTidy

	// a model's 2500.0 in a call's arguments, which Codex turns away
	// (toolschema/grok_whole.go, #1431, #3152: Grok's models and muse-spark alike)
	ints *toolschema.IntTidy

	// a glm-5.3-flash* replica's CR stitched into a call's argument
	// fragments goes (tool_args_cr.go, #4256); any other model's reply
	// goes as it came
	crArgs *crTidy

	// a Gemini model's objects of any fields, asked for as JSON text, read
	// back in its calls (toolschema/gemini_free.go, #7363); after crArgs,
	// which drops what would keep the text from parsing
	free *toolschema.FreeTidy

	// a message the upstream gave no phase gets one, as OpenAI's own
	// models' do (phase.go, #2437), and its output_text parts the
	// annotations list the AI SDK requires (output_text_shape.go); it
	// goes last, as it holds events back
	phases *phaseTidy

	// each item keeps the id it was added with (itemids.go): Copilot gives
	// it another in every event
	ids *idTidy

	// a thinking block with no signature, which a Messages client may read
	// as required (Grok Build), gets an empty one, as Anthropic's own
	// blocks start (thinking_signature.go)
	thinkSigs *sigFieldTidy

	// and a tool_use id the client has seen again is salted, so Claude
	// Code's Set of the session keeps both (#4910, tool_use_ids.go)
	toolIDs *toolUseIDs

	// anything the backend says outside the Responses event enum (the
	// account's codex.* events, response.metadata, keepalive), which only
	// Codex has a name for (responses_enum.go); any other client gets the
	// reply without it
	enumTidy *responsesEnumTidy

	out func(b []byte) []byte

	// set by passthrough
	buf []byte

	// set by stream
	write    func(b []byte) (int, error)
	heldBody []byte

	// a Chat stream's tail, from the read whose chunk says why the reply
	// ended while nothing has been said in it: whether that end is a void
	// to fail at once (#2972) is told when the stream is over, and the
	// end itself goes out only then. And a Chat reply asked whole, held
	// for the same verdict.
	heldTail []byte

	// pending is the line the upstream has begun but not ended: a stream
	// read stops there on a failure, and what of it went out already is
	// data the client's SSE parser dies on — a half event's JSON doesn't
	// parse — so the error event appended after it is never reached
	// (#2580: a stream Z.ai reset mid-line reached pi as "malformed
	// server-sent event JSON"). Only lines that ended go out as they
	// come; the half line waits for its rest, unheld puts it out when
	// the reply ends whole, and dropHalf throws it away when the failure
	// is appended, for no client can read it and the error is what there
	// is left to say
	pending []byte

	unheld   func()
	dropHalf func()
	apart    func() []byte
	holdTail bool
	rerr     error
}

// answer keeps what passthrough returns, for a step that ends the relay,
// and reports true.
func (t *passTurn) answer(status int, msg string, done bool) bool {
	t.status, t.msg, t.done = status, msg, done
	return true
}
