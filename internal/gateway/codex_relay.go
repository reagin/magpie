package gateway

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/codex"
	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

// withoutUnreadable is body without what OpenAI's refusal msg says it
// can't read: the item it names, what another account sealed
// (withoutSeals: a web search's too, #3887), or a member of Codex's
// passthrough it doesn't know.
func withoutUnreadable(body, msg []byte) ([]byte, bool) {
	if f, ok := refusedPassthrough(msg); ok {
		// a member of Codex's passthrough the backend doesn't know yet
		// (passthrough_refused.go)
		return withoutPassthrough(body, f)
	}
	if codex.AgentMessageRefused.Match(failwords.Of(msg)) {
		// the ChatGPT backend doesn't run MultiAgentV2 for this model and
		// turns its agent_message items away: each plain one is asked again
		// as the user's turn (codex.WithoutAgentMessages)
		return codex.WithoutAgentMessages(body)
	}
	if !foreignReasoning.Match(msg) && !fastjson.BodyHas(bytes.ToLower(msg), "not found") {
		return nil, false
	}
	if m := codex.UnreadableItem.FindSubmatch(msg); m != nil {
		if b, ok := codex.WithoutItem(body, string(m[1])); ok {
			return b, true
		}
	}
	if foreignReasoning.Match(msg) {
		return withoutSeals(body)
	}
	return nil, false
}

// codexSaidNothing is what Codex is told of a failure OpenAI answered a
// turn or a compaction with that it can't show: an empty body, which
// Codex shows as "unexpected status 502 Bad Gateway: Unknown error"
// (#409, outrageous_piglet on Discord: a compaction), or a web page in
// place of an API error, which it shows as markup. ok is false for an
// error Codex reads as it came.
func codexSaidNothing(rest, model, who string, res *http.Response, msg []byte) (string, bool) {
	t := bytes.TrimSpace(msg)
	page := len(t) > 0 && (htmlStart.Match(t) || strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "text/html"))
	if len(t) > 0 && !page {
		return "", false
	}
	if rest == "/responses" && len(t) == 0 && who == "OpenAI" {
		return codex.FailedEmpty(model, res.Status), true
	}
	what := "this turn"
	if rest == "/responses/compact" {
		what = "this compaction"
	}
	said := " and said nothing more"
	if page {
		said = " with a web page in place of an API error"
		if title := provider.PageTitle(msg); title != "" {
			said += " (“" + title + "”)"
		}
	}
	return who + " answered " + what + " for " + model + " " + res.Status + said +
		". " + model + " is one of Codex's own models, which goes to OpenAI, not to a provider in magpie; try again later, " +
		"or pick one of magpie's models in Codex (provider/model, or set it in magpie's Agents view)", true
}

// codexStreamCut says when a relayed stream was cut mid-reply: an SSE reply
// whose bytes stopped with no failure said and no last event reached, its
// client still there to hear of it. Left alone the reply just ends: Codex
// read a bare EOF, "stream disconnected before completion", and the row
// recorded a clean 200 with nothing of why — every reply the ChatGPT
// backend cut about two minutes in said nothing else for days (#3377).
// The text carries how long the stream had gone, so a cut's fixed shape
// shows in the log.
func codexStreamCut(res *http.Response, sniff *usageSniffer, began time.Time, ctx context.Context) string {
	if res.StatusCode >= 400 || !sniff.sse || sniff.failed != "" || sniff.whole() || ctx.Err() != nil {
		return ""
	}
	return "OpenAI closed the stream " + time.Since(began).Round(time.Second).String() + " into the reply, " +
		"before its last event: response.completed never came, and the usage with it. " +
		"The reply is lost, and asking again sends the turn whole"
}

// codexEndedEarly is the app.log line of a relayed Codex stream that
// ended before its last event, "" for one that came whole or failed with
// a status: which side ended it, and how. Codex says only what its HTTP
// client says of a connection that broke under a reply, "error decoding
// response body" (reqwest's words for any failed read of a body), so the
// log tells a reply OpenAI broke off (its read's error, or a clean end
// before response.completed) from a client that went away or couldn't be
// written to (wjh66 on Discord: "reconnecting 5/5", then that error, and
// nothing in app.log).
func codexEndedEarly(res *http.Response, sniff *usageSniffer, model, agent string, began time.Time, passed int64, readErr, writeErr error, ctx context.Context) string {
	if res == nil || sniff == nil || res.StatusCode >= 400 {
		return ""
	}
	if sniff.sse && sniff.whole() {
		return ""
	}
	// a body not a stream's has no last event to miss: only a read or a
	// write that failed, or a client gone, ended it early
	if !sniff.sse && readErr == nil && writeErr == nil && ctx.Err() == nil {
		return ""
	}
	agent = cmp.Or(agent, "the client")
	upstream := "OpenAI ended the stream"
	if readErr != nil {
		upstream = "reading OpenAI's stream failed (" + readErr.Error() + ")"
	}
	var client string
	switch {
	case writeErr != nil:
		client = "writing to " + agent + " failed (" + writeErr.Error() + ")"
	case ctx.Err() != nil:
		client = agent + " went away (" + context.Cause(ctx).Error() + ")"
	case sniff.failed != "":
		client = agent + " was passed OpenAI's failure"
	default:
		client = agent + " was told it as response.failed"
	}
	before := "before its last event"
	if !sniff.sse {
		before = "before its end"
	}
	return fmt.Sprintf("gateway: codex: the reply of %s ended %s in, %s, %d bytes passed on: %s; %s",
		cmp.Or(model, "(no model)"), time.Since(began).Round(time.Millisecond), before, passed, upstream, client)
}

// routeOf is the id of the route a Codex relay opened, so the call it
// records is the one the Routing page's "Request and response" opens (#2481);
// 0 for a compaction, which opens none.
func routeOf(tr *Route) int64 {
	if tr == nil {
		return 0
	}
	return tr.ID
}

// callKind is what an agent made a call for when it isn't a turn of the
// conversation, as Codex names it in x-openai-subagent: "guardian" (auto
// review of an approval), "review", "compact", "memory_consolidation",
// "thread_title", "collab_spawn"… A turn Codex sends on Luna Reserve, once
// the plan's own allowance is used up, is "luna_reserve". A call Codex
// makes on a hidden thread of its own goes without x-openai-subagent: its
// x-codex-turn-metadata names the thread's source instead — "thread_title"
// for the title of a new chat (#314), "guardian_review". A web search
// magpie runs for a model that can't search is "web_search", and an advisor
// call magpie runs for Claude Code's advisor tool "advisor". DSH marks its
// compaction with x-deepseek-harness-compact: "compact" too.
func callKind(h http.Header) string {
	v := strings.TrimSpace(h.Get("x-openai-subagent"))
	if v == "" && h.Get("x-openai-memgen-request") != "" {
		v = "memgen"
	}
	if v == "" {
		v = codex.ThreadSource(h.Get("x-codex-turn-metadata"))
	}
	if v == "" && dshCompacts(h) {
		v = KindCompact // DSH's compaction of its context
	}
	if v == "" && h.Get("User-Agent") == SearchAgent {
		v = "web_search"
	}
	if v == "" && h.Get("User-Agent") == VisionAgent {
		v = "vision"
	}
	if v == "" && h.Get("User-Agent") == RouterAgent {
		v = "routing" // a group's classifier, asked before the turn (#1839)
	}
	if v == "" && h.Get("User-Agent") == AdvisorAgent {
		v = usage.KindAdvisor // Claude Code's advisor, run by magpie (advise)
	}
	if v == "" && h.Get("User-Agent") == ReviewAgent {
		v = usage.KindGroupReview
	}
	if v == "" && h.Get("x-openai-codex-luna-reserve") != "" {
		v = "luna_reserve"
	}
	if len(v) > 40 {
		v = v[:40]
	}
	return v
}

func copyHeaders(dst, src http.Header) {
	for k, vs := range src {
		// what a proxy in front of magpie says of the caller isn't the
		// ChatGPT backend's (proxyIdentity)
		if !codex.HopHeader(k) && !proxyIdentity(k) && http.CanonicalHeaderKey(k) != "Host" && http.CanonicalHeaderKey(k) != AccountHeader {
			dst[k] = vs
		}
	}
}
