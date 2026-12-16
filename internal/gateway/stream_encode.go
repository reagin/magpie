package gateway

import (
	"slices"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/sseio"
	"github.com/yetone/magpie/internal/gateway/toolschema"
	"github.com/yetone/magpie/internal/gateway/wire"
	"github.com/yetone/magpie/internal/provider"
)

type streamEncoder interface {
	event(ir.Event)
	finish()
	// keepalive tells the client the reply goes on, as its protocol does
	// with no answer to give: one its idle timeout counts (#436)
	keepalive()
}

// keepaliveGap is how long a translated reply's client may hear nothing
// while its provider is heard from (a keepalive, an event that has nothing
// for the client) before it is sent a keepalive of its own.
var keepaliveGap = time.Second

// keepaliveEvery is how often a relayed reply that has gone quiet is kept
// alive, and keepaliveLongest how long it is kept so with no event: a
// reply stuck longer is left for the client's own idle timeout to end.
var keepaliveEvery, keepaliveLongest = 15 * time.Second, 5 * time.Minute

// translatedQuietLongest is how long a translated reply's upstream may
// say nothing at all, its stream open, while magpie keeps the client
// alive every keepaliveEvery (keepThroughSilence), and a reply passed
// through or held is kept so too (keepQuiet). A reply that comes in
// one burst at its end (claude-opus-5-5 at effort max, a relay that
// buffers) is silent for its whole generation, which runs past 10
// minutes, longer than the 10 minutes magpie gives a vendor for its
// headers (upstreamHeaderWait); a dead connection ends sooner by itself
// (HTTP2Health, TCP keepalive). Past it the client's own idle timeout
// ends the wait: Claude Code's, 300s after its last ping counted.
var translatedQuietLongest = 30 * time.Minute

// pingEvery is the least time between two of Anthropic's ping events
// magpie sends one client; a keepalive due sooner is a comment. Claude
// Code (2.1.311) starts its 300s stream watchdog again on a ping only
// for 30 in a row (Gcr): pings a second apart, as magpie sent them
// while an upstream sent its own keepalives, spend those in 30s, and the
// watchdog ends the reply 300s later. One a minute lasts
// translatedQuietLongest,
// and the comments between keep the bytes going for a proxy and for
// Claude Code's byte watchdog.
var pingEvery = time.Minute

// keepThroughSilence keeps a translated reply's client alive while its
// upstream, its 200 and stream begun, says nothing at all: keep is
// called every every (keepaliveEvery, read by the caller on its
// request's own goroutine, since this one can outlive it), until stop, while the upstream was last
// heard (heard, at each event or comment it sends) less than
// translatedQuietLongest ago. keep is called holding lock, which the
// caller holds around everything else it writes to the client. Before,
// such a reply sent its client nothing until the upstream spoke, and
// Claude Code's watchdog ended it (youyo.p on Discord).
func keepThroughSilence(every time.Duration, lock sync.Locker, keep func()) (heard, stop func()) {
	var mu sync.Mutex
	last := time.Now()
	done, over := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				mu.Lock()
				quiet := time.Since(last)
				mu.Unlock()
				if quiet >= translatedQuietLongest {
					continue
				}
				lock.Lock()
				keep()
				lock.Unlock()
			}
		}
	}()
	heard = func() {
		mu.Lock()
		last = time.Now()
		mu.Unlock()
	}
	stop = func() {
		close(done)
		<-over
	}
	return heard, stop
}

// relayEvents hands see each of events until they end or see says stop,
// keeping the client of sw alive while none comes (keepaliveEvery, for up
// to keepaliveLongest since the last).
func relayEvents(events <-chan ir.Event, sw *sseio.Writer, enc streamEncoder, see func(ir.Event) bool) {
	tick := time.NewTicker(keepaliveEvery)
	defer tick.Stop()
	last := time.Now()
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return
			}
			last = time.Now()
			if !see(ev) {
				return
			}
		case <-tick.C:
			if time.Since(last) < keepaliveLongest && sw.Quiet() >= keepaliveEvery/2 {
				enc.keepalive()
			}
		}
	}
}

func encoder(proto provider.Protocol, w *sseio.Writer, r *Request, usage ...*ir.Usage) streamEncoder {
	enc := makeEncoder(proto, w, r)
	if len(usage) > 0 && usage[0] != nil {
		enc = &usageEncoder{streamEncoder: enc, usage: usage[0]}
	}
	// a model's whole floats in a call's arguments reach the client as
	// integers (toolschema/grok_whole.go, #1431, #3152), outside usageEncoder,
	// which reads its encoder's reply id
	enc = &wholeEncoder{streamEncoder: enc, named: r.Namespaced}
	if len(r.Free) > 0 {
		// a Gemini model's objects of any fields, which it was asked for
		// as JSON text, read back (toolschema/gemini_free.go, #7363); past
		// crEncoder, which drops what would keep the text from parsing
		enc = &freeEncoder{streamEncoder: enc, req: r}
	}
	if r.CR {
		enc = &crEncoder{streamEncoder: enc}
	}
	if r.wantsJSON() {
		// a fenced JSON answer reaches a structured-output client as the
		// JSON it asked for (format_fence.go)
		enc = &fenceEncoder{streamEncoder: enc}
	}
	// a call naming no function reaches no client, nor any encoder
	// beneath (nameless_calls.go, #7565)
	return &namelessEncoder{streamEncoder: enc}
}

func makeEncoder(proto provider.Protocol, w *sseio.Writer, r *Request) streamEncoder {
	model := r.Model
	switch proto {
	case provider.Chat:
		return &chatEncoder{w: w, model: model}
	case provider.Responses:
		return &responsesEncoder{w: w, model: model, named: r.Namespaced}
	case provider.Gemini:
		return &geminiEncoder{w: w, model: model}
	}
	return &anthropicEncoder{w: w, model: model, req: r}
}

func render(proto provider.Protocol, res ir.Result, r *Request) []byte {
	model := r.Model
	// a model's whole floats in a call's arguments reach the client as
	// integers (toolschema/grok_whole.go, #1431, #3152)
	res = toolschema.WholeResult(res, r.Namespaced)
	// a call naming no function reaches no client (nameless_calls.go, #7565)
	res = namelessResult(res)
	if r.CR {
		res = crResult(res)
	}
	res = toolschema.FreeResult(res, r.Free)
	res = unfencedResult(res, r)
	switch proto {
	case provider.Chat:
		return wire.RenderChat(res, model)
	case provider.Responses:
		return renderResponses(res, model, r.Namespaced)
	case provider.Gemini:
		if r.hideThoughts {
			res.Parts = slices.DeleteFunc(slices.Clone(res.Parts), func(p ir.Part) bool { return p.Kind == ir.Thinking })
		}
		return wire.RenderGemini(res, model)
	}
	return renderAnthropic(res, model)
}
