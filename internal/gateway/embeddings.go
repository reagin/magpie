package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/gateway/media/embedding"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/usage"
)

// retrieveTimeout bounds an embeddings or rerank call: a vendor answers
// one in seconds, a long batch in a minute or two.
const retrieveTimeout = 3 * time.Minute

// retrieve serves the retrieval APIs (#765): POST /v1/embeddings in
// OpenAI's shape and POST /v1/rerank in the shape Cohere, Jina and Voyage
// share. Neither is a chat, so neither is translated: the body goes to the
// model's provider at its OpenAI-style base + path as the agent sent it,
// the model id the provider's own, and the vendor's answer comes back as
// it said it. The call is recorded and its tokens counted like a turn's.
func (s *Server) retrieve(path, operation string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, admitted := s.requestBody(w, r, provider.Chat)
		if !admitted {
			return
		}
		start := time.Now()
		var req map[string]json.RawMessage
		if json.Unmarshal(body, &req) != nil || req == nil {
			writeError(w, provider.Chat, 400, "the body isn't a JSON object")
			return
		}
		var asked string
		json.Unmarshal(req["model"], &asked)
		if asked == "" {
			writeError(w, provider.Chat, 400, "name the model: \"model\" is a magpie model id, as /v1/models lists them")
			return
		}
		s.serveRetrieval(w, r, path, operation, start, asked, &jsonRetrieval{req: req, embeds: path == "/embeddings"})
	}
}

// retrieval is a retrieval request as read: what goes to a vendor for each
// model it may be asked of.
type retrieval interface {
	// mask masks what goes to the vendors, and gives the writer that puts
	// the masked values back in their answer, what it swapped, and the
	// text it sent
	mask(ctx context.Context, w http.ResponseWriter) (http.ResponseWriter, func(), maskHits, string, error)
	// forModel is the body and its Content-Type for the provider's own id
	// of the model
	forModel(model string) ([]byte, string, error)
	// answerType is the Content-Type the vendor's answer goes back with,
	// given the one it came with
	answerType(got string) string
}

// refusingRetrieval is a retrieval request only some providers can be
// sent: refuses is why p can't, "" when it can (decisionRequest).
type refusingRetrieval interface {
	refuses(p provider.Provider) string
}

// countedRetrieval is a retrieval request whose answer's usage is read
// its own way, cached tokens apart (decisionRequest).
type countedRetrieval interface {
	counted(b []byte) ir.Usage
}

// jsonRetrieval is an embeddings or rerank body: a JSON object. embeds
// is an embeddings one, which Vertex AI's Gemini embedding models are
// asked in their own shape (media/embedding).
type jsonRetrieval struct {
	req    map[string]json.RawMessage
	embeds bool
}

func (j *jsonRetrieval) mask(ctx context.Context, w http.ResponseWriter) (http.ResponseWriter, func(), maskHits, string, error) {
	// masked once, as the settings say: a document a reranker gives back
	// has its secrets again
	all, _ := json.Marshal(j.req)
	w, all, done, hits, err := redactedHits(ctx, w, all)
	json.Unmarshal(all, &j.req)
	return w, done, hits, string(all), err
}

// answerType is JSON, whatever a vendor labels it.
func (j *jsonRetrieval) answerType(string) string { return "application/json" }

// nativeAt is an embeddings body in p's vendor's own shape, where it has
// one (embedding.At); a rerank or decision body is always asked as it came.
func (j *jsonRetrieval) nativeAt(_ media.Transport, p provider.Provider, model string) (*media.Ask, string) {
	if !j.embeds {
		return nil, ""
	}
	return embedding.At(j.req, p, model)
}

func (j *jsonRetrieval) forModel(model string) ([]byte, string, error) {
	j.req["model"], _ = json.Marshal(model)
	out, err := json.Marshal(j.req)
	return out, "application/json", err
}

// serveRetrieval routes a retrieval request for the model asked to its
// provider, or over a group's members, and passes the answer back.
func (s *Server) serveRetrieval(w http.ResponseWriter, r *http.Request, path, operation string, start time.Time, asked string, req retrieval) {
	rt := &retrievalTurn{s: s, w: w, r: r, path: path, operation: operation, start: start, asked: asked, req: req}
	if rt.plan() {
		return
	}
	// unless every try is on this machine or the local network, set
	// to go unmasked (provider.SkipsRedaction)
	if slices.ContainsFunc(rt.tries, func(c candidate) bool { return !c.unmasked() }) {
		var done func()
		var err error
		var hits maskHits
		var sent string
		rt.w, done, hits, sent, err = req.mask(rt.r.Context(), rt.w)
		defer done()
		if err != nil { // fails closed
			rt.call.Status, rt.call.Error = maskStatus(err), err.Error()
			rt.side.end(rt.tries[0].p, rt.tries[0].model, rt.call.Status, err, ir.Usage{}, "", nil)
			writeError(rt.w, provider.Chat, rt.call.Status, err.Error())
			s.record(rt.call)
			return
		}
		what := "embeddings"
		switch req.(type) {
		case *audioForm, *speechRequest:
			what = "audio"
		case *decisionRequest:
			what = "decisions"
		}
		// the record names the try that had it last, not the first
		// planned (noteMaskedUntil)
		masked, noted := noteMaskedUntil(rt.r, what, hits, sent, rt.side.id(), rt.tries[0].p.ID, asked)
		noteRulesAlone(rt.r, hits)
		rt.side.masked(masked)
		defer func() { noted(rt.call.Provider, rt.went) }()
	}
	if rt.tryEach() {
		return
	}
}

// retrievalTurn is one retrieval request serveRetrieval answers: what it
// was given, the call it logs, and the tries planned for it.
type retrievalTurn struct {
	// what serveRetrieval was given
	s         *Server
	w         http.ResponseWriter
	r         *http.Request
	path      string
	operation string
	start     time.Time
	asked     string
	req       retrieval

	// set by plan
	call  Call
	kind  string
	tries []candidate
	went  string
	side  *sideRoute

	// set by tryEach
	skipped   []string
	attempted bool
}

// plan resolves the model asked, or its group's members, refusing one
// that is off, unknown, paused or not the key's, lists the tries in order
// and starts the request's route for the Routing page.
func (rt *retrievalTurn) plan() bool {
	s, operation, start, asked := rt.s, rt.operation, rt.start, rt.asked
	who := callerOf(rt.r)
	rt.call = Call{Time: start, From: provider.Chat, Agent: who.agent, Via: who.via, Model: asked, headers: headerLogOf(rt.r.Context())}
	usage.Saw(agentOf(rt.r))
	// a model the user disabled (#1867), or a group of them all
	if msg, off := idOff(asked); off {
		msg = toldOff(rt.r, asked, msg)
		rt.call.Status, rt.call.Error = 403, msg
		writeError(rt.w, provider.Chat, 403, msg)
		s.record(rt.call)
		return true
	}
	rt.kind = retrievalKind(operation)
	p, model, ok := resolveRetrievalModel(asked, rt.kind)
	if _, _, isGroup := mediaMembers(asked, rt.kind); ok && !isGroup {
		if msg, off := modelOff(p, model, asked); off {
			msg = toldOff(rt.r, asked, msg)
			rt.call.Status, rt.call.Error = 403, msg
			writeError(rt.w, provider.Chat, 403, msg)
			s.record(rt.call)
			return true
		}
	}
	if !ok {
		msg := unknownModel(rt.r, asked, "")
		if off, isOff := provider.SwitchedOff(asked); isOff && nameTold(rt.r, asked) {
			msg = switchedOff(off, asked)
		}
		rt.call.Status, rt.call.Error = 404, msg
		writeError(rt.w, provider.Chat, 404, msg)
		s.record(rt.call)
		return true
	}
	g, ms, isGroup := mediaMembers(asked, rt.kind)
	if isGroup {
		rt.r = heldByGroup(rt.r, g) // held to the group's accounts, if it is
	}
	keyWho, keyHeld := keyHolds(rt.r)
	if isGroup && !groupGiven(rt.r, keyWho, keyHeld, g, ms) || keyHeld && !isGroup && !modelAllowed(keyWho, p, model) {
		st, msg := keyModelRefusal(rt.w, keyWho, asked)
		rt.call.Status, rt.call.Error = st, msg
		writeError(rt.w, provider.Chat, st, msg)
		s.record(rt.call)
		return true
	}
	if isGroup {
		// a model a pause rule holds for now is left out, as for a chat
		var paused []provider.Paused
		if ms, paused = provider.PausedOut(g.Live(), ms, ruleAgentOf(rt.r), "", ruleClock()); len(ms) == 0 && len(paused) > 0 {
			msg := pausedError(asked, paused)
			rt.call.Status, rt.call.Error = 503, msg
			writeError(rt.w, provider.Chat, 503, msg)
			s.record(rt.call)
			return true
		} else if len(paused) > 0 {
			p, model = ms[0].Provider, ms[0].Model // not the paused one, when planning finds none
		}
	}
	rt.call.To = provider.Chat
	// a routing group's members are tried as its routing orders them,
	// each account or key of theirs too (#773), the next asked when one
	// fails: a member that serves no such API (404), one out of quota
	// (429) or one whose vendor fails; a model is asked on its own
	rt.tries = []candidate{{p: p, model: model}}
	if isGroup {
		cs, pl := s.planGroup(keyRouted(access.Caller(rt.r.Context()), g.Live()), ms, provider.Chat)
		if len(cs) > 0 {
			rt.tries = cs
		} else if slices.ContainsFunc(pl.left, func(w Weighed) bool { return w.HeldBy != "" }) {
			// every account a group in it may use is none it has
			msg := groupsHeldError(asked, pl.left)
			rt.call.Status, rt.call.Error = 403, msg
			writeError(rt.w, provider.Chat, 403, msg)
			s.record(rt.call)
			return true
		}
	} else {
		// a model of one provider goes over its keys or accounts as a
		// chat does, never on one whose own list of models leaves it
		// out (#1657)
		cs, code, msg := s.onKeys(rt.r, p, model, asked)
		if code != 0 {
			rt.call.Status, rt.call.Error = code, msg
			writeError(rt.w, provider.Chat, code, msg)
			s.record(rt.call)
			return true
		}
		rt.tries = cs
	}
	// a group's members the key may not go to through it are left out
	// (groupKeeps): those a spent limit of the key's counts
	if keyHeld && isGroup {
		keeps := groupKeeps(keyWho, g, ms)
		rt.tries = slices.DeleteFunc(rt.tries, func(c candidate) bool { return !keeps[c.p.ID+"/"+c.model] })
		if len(rt.tries) == 0 {
			st, msg := keyGroupRefusal(rt.w, keyWho, asked, ms)
			rt.call.Status, rt.call.Error = st, msg
			writeError(rt.w, provider.Chat, st, msg)
			s.record(rt.call)
			return true
		}
	}
	// the accounts or keys the calling key may not use are left out of
	// the tries too (#905): a group's members through it no less
	if keyWho, held := accountHolds(rt.r); held {
		rt.tries = slices.DeleteFunc(rt.tries, func(c candidate) bool { return !accountAllowed(keyWho, c) })
		if len(rt.tries) == 0 {
			msg := keyAccountsError(keyWho, asked)
			rt.call.Status, rt.call.Error = 403, msg
			writeError(rt.w, provider.Chat, 403, msg)
			s.record(rt.call)
			return true
		}
	}
	rt.tries = probeOne(rt.tries) // of those resting, only the one back soonest (#1799)
	rt.went = asked               // the model the last try asked for
	// the Routing page lists it as it does a chat, each account, key or
	// member asked a try of its one route (sideRoute)
	var grp *GroupRef
	if isGroup {
		grp = groupRef(g, ms)
	}
	rt.side = s.beginSide(rt.r, start, asked, rt.tries[0].p.ID, grp)
	return false
}

// tryEach asks each try in turn until one answers or the last fails: in
// the vendor's own shape where it has one, through the provider's lane,
// an audio or SSE answer passed on as it comes, with the call and its
// usage recorded.
func (rt *retrievalTurn) tryEach() bool {
	s, path, operation, start := rt.s, rt.path, rt.operation, rt.start
	asked, req := rt.asked, rt.req
	kind, side := rt.kind, rt.side
	for i, c := range rt.tries {
		last := i == len(rt.tries)-1
		rt.call.Provider, rt.went = c.p.ID, c.model
		base := strings.TrimRight(c.p.OpenAIBase(), "/")
		tried := side.try(c)
		msg := ""
		// asked in the vendor's own shape where it has no OpenAI-style one
		// (Gemini's speech, media/speech)
		var nat *media.Ask
		if nr, ok := req.(nativeRetrieval); ok {
			nat, msg = nr.nativeAt(s.media(), c.p, c.model)
		}
		if msg == "" && nat == nil {
			proto := c.p.KeyProtocol
			if !embeddingProtocolRestricted(proto) {
				proto = c.noURL // the planner's compatibility fallback can retain the original endpoint
			}
			if kind == catalog.ServesEmbedding && embeddingProtocolRestricted(proto) {
				msg = fmt.Sprintf("%s's key is restricted to the %s protocol and cannot serve OpenAI-style embeddings", c.p.Name, proto)
			} else if base == "" {
				msg = fmt.Sprintf("%s has no OpenAI-style API for %s", c.p.Name, path)
			} else if rr, ok := req.(refusingRetrieval); ok {
				msg = rr.refuses(c.p) // never sent, so never a 404 of the vendor's
			}
		}
		if msg != "" {
			tried(400, errors.New(msg))
			if !last {
				rt.skipped = append(rt.skipped, c.label()+": "+msg)
				continue
			}
			rt.call.Status, rt.call.Error, rt.call.Millis = 400, msg, time.Since(start).Milliseconds()
			rt.call.Fallback = strings.Join(rt.skipped, "; ")
			side.end(c.p, c.model, 400, errors.New(msg), ir.Usage{}, "", nil)
			writeError(rt.w, provider.Chat, 400, msg)
			s.record(rt.call)
			return true
		}
		var out []byte
		var ctype string
		var err error
		if nat != nil {
			out, ctype = nat.Body, cmp.Or(nat.ContentType, "application/json")
		} else {
			out, ctype, err = req.forModel(c.model)
		}
		if err != nil {
			tried(400, err)
			side.end(c.p, c.model, 400, err, ir.Usage{}, "", nil)
			rt.call.Status, rt.call.Error, rt.call.Millis = 400, err.Error(), time.Since(start).Milliseconds()
			writeError(rt.w, provider.Chat, 400, err.Error())
			s.record(rt.call)
			return true
		}
		ctx, cancel := context.WithTimeout(rt.r.Context(), retrieveTimeout)
		// the headers the user gave the model
		ctx = provider.WithModel(ctx, c.p.ID, c.model)
		// asked by its id: a retrieval body never carries an upstream name
		ctx = provider.WithSentName(ctx, c.p.ID, c.model)
		// the headers of the vendor's reply passed on (#4145)
		var heard heardHeaders
		ctx = withReplySink(ctx, c.p.ID, heard.put)
		var b []byte
		var got string
		var code int
		var res *http.Response // a streamed answer, not read yet
		var natIn, natOut int
		var release func()
		if c.p.NoQueue {
			if limit := c.p.LaneLimit(); limit > 0 {
				release, _, err = s.lanes.take(ctx, c.who(), limit, noLaneQueue, 0, nil)
				if errors.Is(err, errQueueFull) {
					code, err = http.StatusTooManyRequests, errors.New(laneMessage(c, err, 0))
				} else if err != nil {
					code = http.StatusRequestTimeout
				}
			}
		}
		rejected := err != nil
		rt.attempted = rt.attempted || !rejected
		stream, streams := req.(streamedRetrieval)
		switch {
		case rejected: // no upstream attempt
		case streams && stream.streams() && nat == nil:
			res, b, got, code, err = s.retrieveOpen(ctx, c.p, provider.Chat, base+path, ctype, "", out)
		case nat != nil:
			// whole, then put in the client's shape
			if nat.Exchange != nil {
				b, code, err = nat.Exchange(s.metered(c.p.Via(ctx), c.p, ""), &http.Client{Transport: s.client.Transport, CheckRedirect: provider.KeepsCredentials})
			} else {
				b, got, code, err = s.retrieveSigned(ctx, c.p, nat.Proto, nat.URL, ctype, "application/json", out, nat.Sign)
			}
			if err == nil {
				if b, got, natIn, natOut, err = nat.Answer(ctx, b); err != nil {
					code, err = 502, fmt.Errorf("%s: %v", provider.HostOf(nat.URL), err)
				}
			}
		default:
			b, got, code, err = s.retrieveAs(ctx, c.p, provider.Chat, base+path, ctype, out)
		}
		if res == nil {
			cancel()
			if release != nil {
				release()
			}
		} else {
			defer cancel() // once the answer is copied
			if release != nil {
				defer release()
			}
		}
		tried(code, err)
		rt.call.Millis = time.Since(start).Milliseconds()
		if err != nil && !last && rt.r.Context().Err() == nil {
			rt.skipped = append(rt.skipped, c.label()+": "+err.Error())
			continue
		}
		rt.call.Status = code
		in, outTokens := retrievedTokens(b), answeredTokens(b)
		if nat != nil {
			in, outTokens = natIn, natOut
		}
		var cached ir.Usage // the cache's share, when the answer tells it
		if cr, ok := req.(countedRetrieval); ok && res == nil && err == nil {
			cached = cr.counted(b)
			in, outTokens = cached.Input, cached.Output
		}
		if res != nil {
			// passed on as it comes: audio, or SSE, is never held whole
			heard.into(rt.w.Header())
			rt.w.Header().Set("Content-Type", req.answerType(got))
			rt.w.WriteHeader(code)
			var cut error
			// the event with its usage stands for the answer in its
			// billing (mediaUse)
			b, in, outTokens, cut = copyAnswer(rt.w, res.Body)
			res.Body.Close()
			rt.call.Millis = time.Since(start).Milliseconds()
			if cut != nil {
				rt.call.Error = "the answer was cut off: " + cut.Error()
			}
		}
		rt.call.Usage.Input, rt.call.Usage.Output = in, outTokens
		rt.call.Usage.CacheRead, rt.call.Usage.CacheWrite = cached.CacheRead, cached.CacheWrite
		rt.call.Fallback = strings.Join(rt.skipped, "; ")
		providerKeyID, providerKeyName := "", ""
		if c.p.Account == nil && c.p.Key != "" {
			providerKeyID, providerKeyName = provider.KeyID(c.p.Key), c.p.KeyName
		}
		var cost *float64
		endpoint := ""
		measured, mediaCall := req.(mediaRetrieval)
		if mediaCall {
			endpoint = retrievalEndpoint(rt.r.URL.Path, nat)
		}
		if mediaCall && err == nil && rt.call.Error == "" && code >= 200 && code < 300 {
			sent := c.model
			mediaIn, mediaOut := in, outTokens
			if nat != nil {
				sent = cmp.Or(nat.SentModel, sent)
				if operation == "speech" && nat.Proto != provider.Gemini {
					// DashScope reports characters in the native input counter.
					mediaIn, mediaOut = 0, 0
				}
			}
			var use catalog.MediaUse
			if _, transcription := req.(*audioForm); transcription && nat != nil {
				if seconds := nat.TranscriptionSeconds; seconds != nil && *seconds >= 0 {
					use.Set("audio.input:second", *seconds)
				}
			} else {
				use = measured.mediaUse(b, mediaIn, mediaOut)
			}
			cost = mediaCost(c.p, c.model, sent, provider.EndpointCalled(endpoint), start, use)
		}
		side.end(c.p, c.model, code, err, ir.Usage{Input: in, Output: outTokens, CacheRead: cached.CacheRead, CacheWrite: cached.CacheWrite}, endpoint, cost)
		if err != nil {
			rt.call.Error = err.Error()
		}
		appendUsage(rt.r, usage.Record{RouteID: side.id(), Operation: operation, Time: start, Agent: rt.call.Agent, Via: rt.call.Via, Provider: c.p.ID, Host: c.p.Where(), Model: c.model, Requested: asked, ProviderKeyID: providerKeyID, ProviderKeyName: providerKeyName, ProviderAccount: accountOf(c.p),
			Input: in, Output: outTokens, CacheRead: cached.CacheRead, CacheWrite: cached.CacheWrite, OwnCost: cost, Millis: rt.call.Millis, Status: code, Error: rt.call.Error, Endpoint: endpoint, Session: sessionOf(rt.r.Header), Rejected: !rt.attempted})
		if err != nil {
			s.record(rt.call)
			msg := err.Error()
			if len(rt.skipped) > 0 {
				msg += " (tried first: " + rt.call.Fallback + ")"
			}
			heard.into(rt.w.Header())
			if rejected && code == http.StatusTooManyRequests {
				rt.w.Header().Set("Retry-After", "1")
			}
			writeError(rt.w, provider.Chat, code, msg)
			return true
		}
		s.record(rt.call)
		if res != nil {
			return true
		}
		heard.into(rt.w.Header())
		rt.w.Header().Set("Content-Type", req.answerType(got))
		rt.w.WriteHeader(code)
		rt.w.Write(b)
		return true
	}
	return false
}

// embeddingKeyAllows checks whether an eligible key retains the OpenAI
// endpoint for an embedding model. It uses the same per-model key list
// as routing and leaves native Vertex embeddings to their own API.
func embeddingKeyAllows(p provider.Provider, who access.Identity) func(string) bool {
	if p.Key == "" || p.Account != nil || p.IsVertex() {
		return nil
	}
	if !embeddingProtocolRestricted(p.KeyProtocol) && !slices.ContainsFunc(p.Keys, func(k provider.KeyAccount) bool {
		return k.Key != "" && !k.Off && embeddingProtocolRestricted(k.Protocol)
	}) {
		return nil
	}
	return func(model string) bool {
		keys, _, _, _ := p.KeysFor(model, nil)
		return slices.ContainsFunc(keys, func(k provider.KeyOn) bool {
			return !embeddingProtocolRestricted(k.Protocol) && who.AllowsAccount(p.ID, provider.KeyID(k.Key)) &&
				strings.TrimRight(p.WithKey(k.KeyAccount).OpenAIBase(), "/") != ""
		})
	}
}

func embeddingProtocolRestricted(proto provider.Protocol) bool {
	return proto != "" && proto != provider.Chat
}

// resolveRetrievalModel also finds a preset plan's embedding or rerank
// model, of kind's, by its bare id. Such models stay out of agents'
// chat-model lists, so the general resolver does not otherwise see them
// there.
func resolveRetrievalModel(id, kind string) (provider.Provider, string, bool) {
	if p, model, ok := mediaGroupFirst(id, kind); ok {
		return p, model, true
	}
	if p, model, ok := provider.Resolve(id); ok {
		return p, model, true
	}
	if strings.Contains(id, "/") {
		return provider.Provider{}, "", false
	}
	for _, p := range provider.All() {
		if !p.On() || p.DecideOnly() {
			continue
		}
		for _, m := range p.PlanRetrieval(kind) {
			if m.ID == id {
				return p, id, true
			}
		}
	}
	return provider.Provider{}, "", false
}

// retrieveAs is retrieveFrom with a body of its own Content-Type, a
// multipart form's with its boundary, signed as a request of proto's; it
// also gives the answer's.
func (s *Server) retrieveAs(ctx context.Context, p provider.Provider, proto provider.Protocol, url, ctype string, body []byte) ([]byte, string, int, error) {
	accept := ""
	if ctype == "application/json" {
		accept = "application/json"
	}
	return s.retrieveSigned(ctx, p, proto, url, ctype, accept, body, nil)
}

// retrieveSigned is retrieveAs with an explicit Accept and an optional
// signer in place of p.Sign (a media.Ask's).
func (s *Server) retrieveSigned(ctx context.Context, p provider.Provider, proto provider.Protocol, url, ctype, accept string, body []byte, sign func(http.Header)) ([]byte, string, int, error) {
	res, b, got, code, err := s.retrieveOpenSigned(ctx, p, proto, url, ctype, accept, body, sign)
	if res == nil {
		return b, got, code, err
	}
	defer res.Body.Close()
	b, err = io.ReadAll(io.LimitReader(res.Body, 256<<20))
	if err != nil {
		return nil, "", 502, err
	}
	return b, got, code, nil
}

// retrieveOpen posts body as retrieveAs does, with an Accept of its own
// (none when empty). A success's answer is left unread in res, for the
// caller to read and close; a failure's is read into b, res nil.
func (s *Server) retrieveOpen(ctx context.Context, p provider.Provider, proto provider.Protocol, url, ctype, accept string, body []byte) (*http.Response, []byte, string, int, error) {
	return s.retrieveOpenSigned(ctx, p, proto, url, ctype, accept, body, nil)
}

func (s *Server) retrieveOpenSigned(ctx context.Context, p provider.Provider, proto provider.Protocol, url, ctype, accept string, body []byte, sign func(http.Header)) (*http.Response, []byte, string, int, error) {
	ctx = s.metered(p.Via(ctx), p, "") // counted against its MaxRPM (rpm.go)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, nil, "", 500, err
	}
	req.Header.Set("Content-Type", ctype)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	// magpie's, or the agent's own where the provider passes it on (#1851)
	stampUA(ctx, p, req.Header)
	if p.IsRemoteMagpie() {
		req.Header.Set("User-Agent", "magpie/"+Version)
		passOnCaller(ctx, req)
		passOnUA(req, callerUA(ctx))
		if err := passOnHold(ctx, req, p); err != nil {
			return nil, nil, "", http.StatusForbidden, err
		}
	}
	if sign != nil {
		sign(req.Header)
	} else if err := p.Sign(ctx, req, proto, body); err != nil {
		return nil, nil, "", 502, err
	}
	res, err := p.Do(s.client, req)
	if err == nil && sign == nil && proto == provider.Gemini {
		// a relay's Gemini API that takes the key as a Bearer token alone
		// (provider/gemini_relay.go, #9764)
		res, err = provider.RetryGeminiBearer(p, req, res, func(q *http.Request) (*http.Response, error) { return p.Do(s.client, q) })
	}
	heardReply(ctx, p, res)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, "", 504, fmt.Errorf("%s didn't answer in %s", p.Name, retrieveTimeout)
		}
		return nil, nil, "", 502, err
	}
	got := res.Header.Get("Content-Type")
	if res.StatusCode < 300 {
		return res, nil, got, res.StatusCode, nil
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 256<<20))
	if err != nil {
		return nil, nil, "", 502, err
	}
	hint := ""
	if res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusMethodNotAllowed {
		hint = " — " + p.Name + " may not serve this API"
	}
	return nil, b, got, res.StatusCode, fmt.Errorf("%s: %d %s%s%s", provider.HostOf(url), res.StatusCode, http.StatusText(res.StatusCode), errorSaid(b), hint)
}

// retrievedTokens is what an answer says it counted: OpenAI's
// prompt_tokens, Jina's and Voyage's total_tokens, or Cohere's billed
// input tokens.
func retrievedTokens(b []byte) int {
	var a struct {
		Usage struct {
			Prompt int `json:"prompt_tokens"`
			Input  int `json:"input_tokens"`
			Total  int `json:"total_tokens"`
		} `json:"usage"`
		Meta struct {
			Billed struct {
				Input int `json:"input_tokens"`
			} `json:"billed_units"`
		} `json:"meta"`
	}
	if json.Unmarshal(b, &a) != nil {
		return 0
	}
	for _, n := range []int{a.Usage.Prompt, a.Usage.Input, a.Usage.Total, a.Meta.Billed.Input} {
		if n > 0 {
			return n
		}
	}
	return 0
}

// nativeRetrieval is a retrieval some providers are asked in their own
// API's shape rather than OpenAI's: Gemini's text-to-speech, which Google
// serves on generateContent alone (Pedram on Discord: a Vertex AI TTS
// model added by hand was sent to …/audio/speech, which Google has not).
type nativeRetrieval interface {
	// nativeAt is how p is asked for model in its own shape: nil when p
	// takes the OpenAI shape, or why it can't be asked at all ("" when it
	// can)
	nativeAt(tr media.Transport, p provider.Provider, model string) (*media.Ask, string)
}
