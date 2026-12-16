package gateway

import (
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/gateway/sseio"
	"github.com/yetone/magpie/internal/provider"
)

// unansweredWhy is the error of a bridged reply that ended with neither
// its stop nor an error: nothing said, or its words cut short.
func unansweredWhy(said string) string {
	if said == "" {
		return "it ended without an answer"
	}
	return errEndedShort.Error()
}

// resetsOn tells restAfter, beside a refusal, when the limit that
// refused it renews (resetsHeader, never sent on to the client): Claude
// Code's own words for it ("resets Nov 25 at 10am (Asia/Shanghai)") are
// not read, and an account out for its week rested a quarter of an hour.
func resetsOn(w http.ResponseWriter, t time.Time) {
	if t.IsZero() {
		return
	}
	w.Header().Set(resetsHeader, strconv.FormatInt(t.Unix(), 10))
}

// bridgeFailed is the status and words a client is answered with when an
// agent's run ended in an error before any answer: the status the agent
// got, else a guess from the words, else 502.
//
// Claude Code says "Prompt is too long" with no status when its own check
// turned the conversation away before asking Anthropic (#2162). That is a
// conversation that no longer fits, not an upstream fault: as a 502 a
// client such as pi neither compacts nor shows why. It is a 400, as
// Anthropic's own too-long answer is, and says whose check it was and
// what lowers it. Claude Code holds a subscription to 200K once Anthropic
// has said the account needs extra usage for long context, whatever the
// model's window.
func bridgeFailed(name, msg string, status int) (int, string) {
	switch {
	case status >= 400:
		return status, msg
	case strings.Contains(msg, claude.TUIErrLead):
		// magpie's own TUI refusal/startup error: words quoted from the
		// screen (e.g. a resume dialog's "5-hour usage limit") must not
		// turn it into a 429 quota error or 403/400 refusal
		return 502, msg
	case failwords.QuotaSaid(msg):
		return 429, msg
	case name == "Claude Code" && failwords.ClaudeOff.MatchString(msg):
		// the account on hold, as Claude Code says it with no status of
		// the API's (account_on_hold): a 502 rested it a minute and asked
		// it again; the account's own refusal, read as restricted
		// (failwords.ClaudeAccountOff)
		return http.StatusForbidden, msg
	case claude.UnpastedSaid(name, msg):
		// the same message fails the same way on every account and on
		// every try: a 502 was asked again and again (ok123now on X)
		return 400, msg
	case name == "Claude Code" && failwords.TooLong(400, msg):
		return 400, msg + " (Claude Code's own check, before Anthropic was asked: it holds a conversation to its own limit for the account, " +
			"200K once Anthropic has said the account needs extra usage for long context. " +
			"Compact the conversation, or turn on extra usage for the Claude account.)"
	}
	return 502, msg
}

// thirdPartyRefused is msg, the words a Claude Code run's failure is
// answered with, with what happened and what to do said after it when
// Anthropic refused the turn as a third-party app's (#4503). The bare
// 400 said "keep going" and nothing of why a client's turn was refused
// while plain ones were served. An interactive-mode turn refused with
// nothing of its reply said is asked again as claude -p before it gets
// here (claude.RedoAsPrint); one that gets here had begun its reply, and the
// next turns of its agent's prompt run as -p (tuiRefused). The refusal
// is about the request, the same on every account, so it stays a 400
// that no account rests for and the next isn't asked
// (TestClaudeTUIRefusalIsNoAccountsFault). The words avoid quotaWords',
// which would read it as an account out of quota.
func thirdPartyRefused(name string, req *Request, code int, msg string) string {
	if !claude.ThirdPartySaid(name, code, msg) {
		return msg
	}
	if !req.interactive {
		log.Printf("claude: Anthropic refused a claude -p turn on %s as a third-party app's (#4503)", req.Model)
		return msg + " (magpie: Anthropic counted this turn, run as claude -p, as a third-party app's and answered nothing. " +
			"Asking again may draw from the Claude account's extra usage, so magpie doesn't ask again on its own.)"
	}
	log.Printf("claude: Anthropic refused an interactive-mode turn on %s as a third-party app's, its reply begun (#4503)", req.Model)
	return msg + " (magpie: Anthropic counted this turn as a third-party app's once its reply had begun. " +
		"It ran in Claude Code's interactive mode with your agent's own system prompt, which Anthropic can refuse there. " +
		"magpie runs this agent's next turns as claude -p, which is served such prompts: ask again.)"
}

// keepBridgeHeard hands on a run's events, and a KAlive whenever the run
// has said nothing for keepaliveEvery, from claude.BridgeHeardAfter on, for up
// to translatedQuietLongest of silence: a run whose Claude Code is still
// working is heard from, as a translated provider's keepalives are. The
// interactive mode tells a message only once it is written whole, and a
// long conversation's first reply, at effort high on claude-opus-5-5,
// took 385 to 527s (#5043). Its client heard the held stream's comments
// for keepaliveLongest (keepQuiet), then nothing, and Claude Code 2.1.316
// ended the request at 599s ("Streaming idle timeout (byte-level): no
// bytes for 300000ms"); comments for as long as it waited would not do
// either, since it ends a stream with no event for 600s from its headers
// ("no chunks received for 300s"). Every new try then started a Claude
// Code that wrote the whole conversation to the cache again (#3808).
// What this buys is bounded: Claude Code 2.1.316 makes a ping of its own
// of every 10s with bytes and counts 30 pings in a row, so a stream that
// sends only pings and comments is ended 600s after its last other
// event. The reply's start goes out when the hold lets it (holdLead,
// ~4 minutes in), and the run then has until ~14 minutes, where it had
// 599s.
// The run's end closes events, and with them what this hands on; quit
// ends it when relay is done with them.
func keepBridgeHeard(events <-chan ir.Event, quit <-chan struct{}) <-chan ir.Event {
	out := make(chan ir.Event)
	go func() {
		defer close(out)
		tick := time.NewTicker(keepaliveEvery)
		defer tick.Stop()
		began := time.Now()
		last := began
		started := false // the reply has its start, the run's or this one's
		send := func(ev ir.Event) bool {
			select {
			case <-quit:
				return false
			case out <- ev:
				return true
			}
		}
		for {
			select {
			case <-quit:
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				last = time.Now()
				started = started || ev.Kind == ir.KStart
				if !send(ev) {
					return
				}
			case <-tick.C:
				quiet := time.Since(last)
				if time.Since(began) < claude.BridgeHeardAfter || quiet < keepaliveEvery || quiet >= translatedQuietLongest {
					continue
				}
				// the reply begins, with none of it, for the client's
				// keepalive to be its protocol's own event: an Anthropic
				// ping before message_start breaks the SDKs (keepalive);
				// the run's own start that comes later adds its usage
				if !started {
					started = true
					if !send(ir.Event{Kind: ir.KStart}) {
						return
					}
				}
				if !send(ir.Event{Kind: ir.KAlive}) {
					return
				}
			}
		}
	}()
	return out
}

// relay answers the client with a reply's events: abort is called when
// there is no answer to give, ended when one was given, before its last
// event goes out.
func relay(w http.ResponseWriter, r *http.Request, from provider.Protocol, name string, req *Request, events <-chan ir.Event, usage *ir.Usage,
	abort, begin func(), ended func(said, stop string, ok bool)) (int, string) {
	return relayFailing(w, r, from, name, req, events, usage, func(int, string) { abort() }, begin, ended)
}

// relayFailing is relay with abort told the status and words the client
// is answered with (bridgeFailed).
func relayFailing(w http.ResponseWriter, r *http.Request, from provider.Protocol, name string, req *Request, events <-chan ir.Event, usage *ir.Usage,
	abort func(code int, msg string), begin func(), ended func(said, stop string, ok bool)) (int, string) {
	stream := req.Stream
	if stream {
		// an error before any of the answer — out of quota, rate limited —
		// is a status, not a stream, so another account can take over
		// — unless the provider is heard from first with nothing of the
		// answer yet, queued or thinking (KAlive): the client is then
		// sent the reply's start and kept alive while it waits, as a
		// translated stream's is, or Codex hangs up at its idle timeout
		// with only comments heard (#2316). A card the client's protocol
		// has no place for (a web_fetch's to a Chat or Responses client,
		// a search's to a Chat one) is none of the answer either: it went
		// as a 200 its client was shown nothing of, and a 429 after it
		// as an error inside that stream (#9586, ManTouMT)
		var head []ir.Event
		alive := false
		for ev := range events {
			if ev.Kind == ir.KAlive {
				alive = true
				break
			}
			head = append(head, ev)
			if ev.Kind != ir.KStart && ev.Kind != ir.KUsage && shownTo(from, ev) {
				break
			}
		}
		if n := len(head); !alive && (n == 0 || head[n-1].Kind == ir.KError) {
			msg := name + " ended without an answer"
			code := 502
			if n > 0 {
				code, msg = bridgeFailed(name, head[n-1].Text, head[n-1].Status)
				resetsOn(w, head[n-1].Resets)
			}
			abort(code, msg)
			// what Anthropic said the reply's start used, the conversation
			// written to the account's cache, is the failed try's, kept
			// with its row when the request goes on to another (serve)
			for _, ev := range head {
				if ev.Kind == ir.KStart || ev.Kind == ir.KUsage {
					usage.Add(ev.Usage)
				}
			}
			if n > 0 {
				// nothing of the reply was said, nor has reached the client
				if redoable(r, name, req, code, msg) {
					return claude.RedoAsPrint, msg
				}
				usage.Add(ir.Usage{ErrType: head[n-1].Code, RequestID: head[n-1].RequestID})
				msg = thirdPartyRefused(name, req, code, msg)
			}
			return writeError(w, from, code, name+": "+msg), msg
		}
		if begin != nil {
			begin()
		}
		sw := sseio.NewWriter(w)
		enc := encoder(from, sw, req, usage)
		var failed, said, stop string
		see := func(ev ir.Event) {
			switch ev.Kind {
			case ir.KAlive:
				if sw.Quiet() >= keepaliveGap {
					enc.keepalive()
				}
				return
			case ir.KError:
				failed = ev.Text
				// A keepalive may already have sent the 200. Carry the
				// retryable status in the error's text as streamError does.
				ev.Text = saysPassing(ev.Status, ev.Text)
			case ir.KStart, ir.KUsage:
				usage.Add(ev.Usage)
				usage.Add(ir.Usage{Served: ev.Model, RequestID: ev.RequestID})
			case ir.KText:
				said += ev.Text
			case ir.KStop:
				stop = ev.Stop
			}
			enc.event(ev)
		}
		for _, ev := range head {
			see(ev)
		}
		if alive {
			see(ir.Event{Kind: ir.KAlive})
		}
		// a client waiting on a reply that goes on is kept from its idle
		// timeout while none of it comes (#436)
		relayEvents(events, sw, enc, func(ev ir.Event) bool {
			see(ev)
			return true
		})
		// a reply that ended with neither its stop nor an error was cut
		// short, or never said: finished, it went as the turn's end, the
		// client taking nothing, or part of the answer, for the answer
		if failed == "" && stop == "" && r.Context().Err() == nil {
			see(ir.Event{Kind: ir.KError, Text: name + ": " + unansweredWhy(said), Status: http.StatusBadGateway})
		}
		// before the reply's last event, which the agent may answer at once
		ended(said, stop, failed == "" && r.Context().Err() == nil)
		// an error event already ended the reply in the client's protocol
		if failed == "" {
			enc.finish()
		}
		return 200, failed
	}
	var col ir.Collector
	var said, stop string
	for ev := range events {
		switch ev.Kind {
		case ir.KText:
			said += ev.Text
		case ir.KStop:
			stop = ev.Stop
		}
		col.Add(ev)
	}
	if col.Err == "" && stop == "" && r.Context().Err() == nil {
		// as in a stream: an answer of nothing, the reply's segment
		// closed with nothing said, went as a 200 with content null and
		// no usage (steven_4422)
		col.Err, col.ErrStatus = unansweredWhy(said), http.StatusBadGateway
	}
	if col.Err != "" {
		// a status, as in a stream, so another account can take over;
		// what the reply's start used is the failed try's. Words said
		// before the failure are no answer either: handed whole, they
		// went as a 200, the turn's end, and the agent took a reply cut
		// short for a finished one (#4822); nothing has reached the
		// client yet, so it is told the failure, as a translated reply
		// cut short is (errEndedShort)
		code, msg := bridgeFailed(name, col.Err, col.ErrStatus)
		resetsOn(w, col.ErrResets)
		abort(code, msg)
		usage.Add(col.Result.Usage)
		if len(col.Result.Parts) == 0 && redoable(r, name, req, code, msg) {
			return claude.RedoAsPrint, msg
		}
		usage.Add(ir.Usage{ErrType: col.ErrCode})
		msg = thirdPartyRefused(name, req, code, msg)
		return writeError(w, from, code, name+": "+msg), msg
	}
	ended(said, stop, col.Err == "" && r.Context().Err() == nil)
	if begin != nil {
		begin()
	}
	res := col.Finish()
	usage.Add(res.Usage)
	usage.Add(ir.Usage{Served: res.Model})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	_, _ = w.Write(renderUsage(from, res, req, usage))
	return 200, col.Err
}
