package gateway

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/media/imagegen"
	"github.com/yetone/magpie/internal/gateway/toolschema"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// unsaidMargin is how far past a model's window a request's estimate
// must go to be taken as too long for it: estimate counts a token as four
// bytes, which most text runs under (Devin counted 173,954 tokens of one
// estimated at 151,851), so one past it by a fifth hardly fits.
const unsaidMargin = 1.2

// lengthMargin is how far into a model's window a request must be for a
// refusal that speaks of length, without naming what is long, to be taken
// as too long for it (#4420, MYCF711): a group member answered 400
// "内容太长了，请精简输入或开启新对话" at ~730K on a model it declares at
// 1M, its own ceiling lower than the window it declares, so the request
// never came near unsaidMargin. What the vendor's message says decides:
// length words (lengthWords) and nothing of a limit of another kind; the
// request's size only rules out the other things such words are said of,
// a field or a picture, which a request under half the window more likely
// is. tooLongRe's wordings are the fallback that holds at any size.
const lengthMargin = 0.5

// lengthWords say the request is too long, or to make it shorter or start
// over, without naming what overflowed.
var lengthWords = lazyre.New(`(?i)太长|过长|超长|精简|缩短|删减|(开启|新建|开始|重新开启)(一个)?新的?(对话|会话|聊天)|too (long|large|big)|shorten|reduce (the )?(length|size)|start a new (conversation|chat|session)`)

// partWords name a part of the request whose length isn't the
// conversation's: a picture, a file, the reply, a field, a name.
var partWords = lazyre.New(`(?i)图片|图像|文件|附件|输出|回复|名称|字段|参数|标题|image|picture|file|attachment|output|max_tokens|max_completion|completion|title|description`)

// saysLength says a request error's message speaks of the request's length
// and of nothing else: not a pace, a quota, a part of the request.
func saysLength(status int, body []byte) bool {
	if status != 400 && status != 422 {
		return false
	}
	said := imagegen.VendorMessage(body)
	return lengthWords.MatchString(said) && !partWords.MatchString(said) && !failwords.Pace.MatchString(said)
}

// Copilot's bare "invalid request body" also describes invalid images and
// tool schemas. Treat it as an overflow once the estimate reaches the full
// model window so malformed input below the window keeps the vendor error.
const copilotGeminiMargin = 1.0

// copilotGeminiBare says a failure is Copilot's bare 400 "invalid request
// body" for one of its Gemini models (copilotGeminiMargin), as Copilot
// wrote it or with the provider's name before it, as the gateway hands it
// on ("Copilot: invalid request body").
func copilotGeminiBare(p provider.Provider, model string, status int, body []byte) bool {
	if status != 400 || p.Account == nil || p.Account.Agent != "copilot" || !toolschema.GeminiNamed(model) {
		return false
	}
	said := strings.ToLower(strings.TrimSpace(imagegen.VendorMessage(body)))
	if head, ok := strings.CutSuffix(said, ": invalid request body"); ok {
		return !strings.Contains(head, ":")
	}
	return said == "invalid request body"
}

// tooLongUnsaid says a failure that doesn't say why was the request being too
// long for the model, as a few vendors put it (unsaidOverflows): Devin's
// 502 "capacity issues", WorkBuddy's 400 "Invalid request parameters",
// Qoder's 400 "Error in upstream response" — each for a conversation well
// past the model's window, and answered at a size it holds (b3ab3e42e) —
// and Factory's 413 "Request Entity Too Large" for one whose text alone is
// past it (#711). Retried, or asked of another account of the model, it
// fails the same, and the agent, told it as a vendor's error, never
// compacts. The message it is told instead says the prompt is too long.
// Not for a rate limit, an account's trouble, a model it doesn't serve, a
// region it doesn't serve, or one already saying it overflowed.
//
// Every other provider's failure reaches the agent as the vendor said it,
// its status, code and body, however long the request: a custom
// Responses relay's plain 502, and the 400 or 413 any relay, OpenAI or
// Anthropic may give for something else entirely, aren't magpie's to
// read as an overflow (#5486, NEKO-CwC: ne9ko9's relay had a 502 at 385K
// told to Codex as more than gpt-6-astra's 272K, and Codex ended the
// turn). One exception is a request error whose own words say the
// request is too long (saysLength), from any vendor: the vendor named
// the cause, and lengthMargin of the window rules out the other things
// such words are said of. The other is Copilot's bare 400 "invalid
// request body" for a Gemini model, past copilotGeminiMargin of its
// window (copilotGeminiBare). Nor is a failure that is no answer at all
// (transportFailed): a dial or read that timed out, a connection reset, a
// stream cut short, each in magpie's own words. held is the most the
// model was seen to answer for this provider (Server.heldOf), and the
// window is never less than it, nor than the most the provider's list
// says the model may be asked for (windowMost).
func tooLongUnsaid(p provider.Provider, model string, tokens, held, status int, body []byte) (string, bool) {
	return tooLongUnsaidOf(p, model, func() int { return tokens }, held, status, body)
}

// tooLongUnsaidOf counts the request only after the error and model window
// make an overflow possible. A negative count means the request couldn't
// be parsed.
func tooLongUnsaidOf(p provider.Provider, model string, tokens func() int, held, status int, body []byte) (string, bool) {
	unsaid := unsaidOverflows(p, status)
	if !unsaid && status != 400 && status != 422 {
		return "", false
	}
	raw := body
	// the words are matched decoded, too (#1669)
	body = failwords.Of(body)
	if transportFailed(raw) || transportFailed(body) {
		return "", false
	}
	length := saysLength(status, raw)
	bare := copilotGeminiBare(p, model, status, raw)
	if !unsaid && !length && !bare {
		return "", false
	}
	if overflowed(status, body) || failure(status, body) != failOther || failwords.Quota.Match(body) ||
		failwords.Unserved.Match(body) || refusedWords.Match(body) || provider.EdgeBlocked(body) || regionRefused(status, body) || zdrRefused(status, body) {
		return "", false
	}
	window := windowOf(p, model)
	if window <= 0 {
		return "", false
	}
	window = max(window, windowMost(p, model), held)
	margin := unsaidMargin
	switch {
	case length:
		margin = lengthMargin
	case bare && !unsaid:
		margin = copilotGeminiMargin
	}
	est := tokens()
	if est < 0 || float64(est) < float64(window)*margin {
		return "", false
	}
	msg := fmt.Sprintf("prompt is too long: about %d tokens, more than %s's context window of %d", est, model, window)
	if est < window {
		msg = fmt.Sprintf("prompt is too long: about %d tokens, more than %s takes here, though its context window is %d", est, model, window)
	}
	said := strings.TrimSpace(imagegen.VendorMessage(body))
	if len(said) > 200 {
		said = said[:200] + "…"
	}
	// the vendor's words, unless they'd read as a limit of another kind
	if full := fmt.Sprintf("%s (%s answered %d: %s)", msg, p.Name, status, said); said != "" && failwords.TooLong(400, full) {
		return full, true
	}
	return fmt.Sprintf("%s (%s answered %d)", msg, p.Name, status), true
}

// unsaidStatus are the statuses a vendor was seen to answer a request
// past its model's window with, saying nothing of length, by the id of
// the plugin that serves it now (each is retired as a built-in, so only
// its plugin serves it): Devin's 502 "We are currently experiencing
// capacity issues" for about 300K tokens on swe-1.7-lightning (202,752),
// Qoder's 400 "Error in upstream response" for 1.8M on qmodel (1M) and
// WorkBuddy's 400 "Invalid request parameters" on glm-5.1, each answered
// at a size it holds (b3ab3e42e, v0.1.735), and Factory's 413 for a
// request whose text alone is past the window (#711, v0.1.808). Keyed by
// the plugin, never by the provider's id, which a user's own provider
// may share.
var unsaidStatus = map[string][]int{
	"devin":        {500, 502, 503, 504},
	"qoder":        {400, 413, 422},
	"qoder-cn":     {400, 413, 422},
	"workbuddy":    {400, 413, 422},
	"workbuddy-ai": {400, 413, 422},
	"factory":      {413},
}

// unsaidOverflows says p's vendor answers a request past its model's
// window with status, saying nothing of length (unsaidStatus).
func unsaidOverflows(p provider.Provider, status int) bool {
	return slices.Contains(unsaidStatus[p.PluginProvider()], status)
}

// transportWords are a failure that never reached a vendor's answer, as Go,
// Bun or Windows say it, or magpie's own words for a reply that broke off:
// a request that met one may well fit, and is asked again. Bun 1.4.4 says
// EPROTO for a TLS stream mangled under it, which 1.4.3 said as ECONNRESET
// (recordWords).
var transportWords = lazyre.New(`(?i)dial (tcp|udp)|connectex|wsarecv|wsasend|i/o timeout|TLS handshake timeout|context deadline exceeded|Client\.Timeout|timeout awaiting response headers|connection (was )?(reset|refused|aborted|closed)|forcibly closed|broken pipe|unexpected EOF|no such host|network is unreachable|no route to host|server closed idle connection|Unable to connect|ConnectionRefused|ConnectionClosed|FailedToOpenSocket|ETIMEDOUT|ECONNRESET|ECONNREFUSED|ECONNABORTED|ENOTFOUND|EAI_AGAIN|ENETUNREACH|EHOSTUNREACH|EPIPE|EPROTO`)

// transportFailed says an error body is a transport failure rather than a
// vendor's answer (transportWords), or one magpie made of a reply that
// broke off or said nothing.
func transportFailed(body []byte) bool {
	return transportWords.Match(body) || bytes.Contains(body, []byte(errEndedShort.Error())) ||
		fastjson.BodyHas(body, didNotStream) || magpieSaid(string(body))
}

// noteHeld keeps n as the most prompt tokens the provider's model has
// answered, when it is more than the most kept: a model that answered a
// prompt of n holds one of n, whatever its window is said to be (ne9ko9
// on Discord: gpt-6-astra, said at 272K, answered 454K and 474K).
func (s *Server) noteHeld(id, model string, n int) {
	if n <= 0 {
		return
	}
	key := id + "\x00" + model
	for {
		cur, ok := s.held.Load(key)
		if !ok {
			if _, loaded := s.held.LoadOrStore(key, n); !loaded {
				return
			}
			continue
		}
		if cur.(int) >= n || s.held.CompareAndSwap(key, cur, n) {
			return
		}
	}
}

// heldOf is the most prompt tokens the provider's model has answered since
// magpie started (noteHeld), 0 when none.
func (s *Server) heldOf(id, model string) int {
	if v, ok := s.held.Load(id + "\x00" + model); ok {
		return v.(int)
	}
	return 0
}

// windowMost is the most the provider's list says its model may be asked
// for (Entry.MaxContext), 0 when it says none: a Codex entry's
// max_context_window of 872K above a 272K context_window, which Codex is
// handed and may work a conversation up to.
func windowMost(p provider.Provider, model string) int {
	cat := provider.Served()
	for i := range cat {
		e := &cat[i]
		if e.Group == "" && e.Provider.ID == p.ID && (e.Model == model || e.ID == model) {
			return e.MaxContext
		}
	}
	return 0
}

// windowOf is the tokens a provider's model takes, where known: the
// user's for the model, else its catalog entry's (Provider.WindowOf, where
// the one set for all the provider's models is no larger than the model's
// own, #2112), else the one set for all of them.
func windowOf(p provider.Provider, model string) int {
	return windowIn(provider.Served, p, model)
}

// windowIn is windowOf with the catalog read from served, for a caller
// that weighs several models to read it once.
func windowIn(served func() []provider.Entry, p provider.Provider, model string) int {
	if n := p.Contexts[model]; n > 0 {
		return n
	}
	cat := served()
	for i := range cat {
		e := &cat[i]
		if e.Group == "" && e.Provider.ID == p.ID && (e.Model == model || e.ID == model) && e.Context > 0 {
			return e.Context
		}
	}
	return settings.Shared().CappedOwn(p.ContextOf(model))
}

// roomIn is the most tokens a provider's model takes before it refuses a
// request as too long, which roomy and holds weigh a request by:
// windowIn's, and for a ChatGPT account the max_context_window its list
// gives above that (Entry.MaxContext), unless the user set a window for
// the model themselves. Codex holds a conversation to context_window
// (gpt-6.2-sol's 500K) unless its model_context_window is raised, up to
// max_context_window (872K; codex-rs models-manager's
// with_config_overrides), and the backend takes a request that long
// (kdajenks on X: a Pro and a Plus account were passed over for a
// request past 500K, "longer than its 500K window", which either takes).
// Every other provider's is windowIn's: a Copilot model's MaxContext is
// a long tier priced above its window.
func roomIn(served func() []provider.Entry, p provider.Provider, model string) int {
	w := windowIn(served, p, model)
	if p.Account == nil || p.Account.Agent != "codex" || p.Contexts[model] > 0 {
		return w
	}
	cat := served()
	for i := range cat {
		e := &cat[i]
		if e.Group == "" && e.Provider.ID == p.ID && (e.Model == model || e.ID == model) {
			if e.WindowSet {
				return w
			}
			return max(w, e.MaxContext)
		}
	}
	return w
}

// withRoom is, of the candidates left, those another member than c's may
// answer a request of about tokens that c's model found too long: not an
// account of c's model at c's provider, which holds it no better, nor one
// whose window it is known to be past.
func withRoom(left []candidate, c candidate, tokens int) []candidate {
	var out []candidate
	for _, x := range left {
		if x.p.ID == c.p.ID && x.model == c.model {
			continue
		}
		if !holds(x, tokens) {
			continue
		}
		out = append(out, x)
	}
	return out
}

// holds is whether c's model may hold a request of about tokens: its
// window isn't known, or the most it takes (roomIn) is larger.
func holds(c candidate, tokens int) bool {
	w := roomIn(sync.OnceValue(provider.Served), c.p, c.model)
	return w <= 0 || tokens < w
}

// roomy leaves out, before any is asked, the candidates whose model is
// known to take less than the request (dgqyushen on Discord: OpenCode
// Zen's free DeepSeek V4.1 Flash, 200K, first in a group with a 1M
// subscription of it second). Asked, such a member only refuses it, a
// request spent against its limits, and a refusal that doesn't say why,
// for a request short of tooLongUnsaid's margin past the window, reached
// the agent as the vendor's error while the next member had room. The
// request's size is estimate's, which mostly counts low (four bytes a
// token), so a member is passed over only when the request is past its
// window by that count; one nearer may still be refused and falls over
// (withRoom). A model whose window isn't known is kept, a
// request that doesn't parse leaves every one, and so does one no
// candidate holds: the first is asked, and the agent told it overflowed,
// to compact.
//
// Those left out are handed back (small, their rows in smallW when the
// order has one each, with Window set to the window: the trace lists
// them as left out, so the Routing page keeps their rows and says why,
// #3749), kept for the last resort: when every candidate
// with room is out of its allowance, a fallback too small is asked all
// the same (Kai on Discord: both Claude accounts at their limit until
// the next day, the Claude provider's Fallback a Codex model of 272K
// under a longer conversation, left out without a word, and Claude Code
// handed the 429). Its overflow tells the agent to compact, after which
// the fallback holds it; the 429 told it only to wait for hours.
func roomy(cs []candidate, pl planned, from provider.Protocol, body []byte) (out []candidate, _ planned, small []candidate, smallW []Weighed) {
	if len(cs) < 2 {
		return cs, pl, nil, nil
	}
	served := sync.OnceValue(provider.Served) // the catalog, read once
	least, windows := 0, map[string]int{}
	key := func(c candidate) string { return c.p.ID + "\x00" + c.model }
	for _, c := range cs {
		if _, ok := windows[key(c)]; ok {
			continue
		}
		w := roomIn(served, c.p, c.model)
		windows[key(c)] = w
		if w > 0 && (least == 0 || w < least) {
			least = w
		}
	}
	// one model has nothing to choose between, and a body shorter than
	// the least window can't estimate past it: neither is parsed
	if len(windows) < 2 || least == 0 || len(body)/4 < least {
		return cs, pl, nil, nil
	}
	f := parsedOf(from, body, false, true)
	if !f.ok {
		return cs, pl, nil, nil
	}
	tokens := f.tokens
	var order []Weighed
	parallel := len(pl.order) == len(cs)
	for i, c := range cs {
		if w := windows[key(c)]; w > 0 && tokens >= w {
			small = append(small, c)
			if parallel {
				x := pl.order[i]
				x.Window = w
				smallW = append(smallW, x)
			}
			continue
		}
		out = append(out, c)
		if parallel {
			order = append(order, pl.order[i])
		}
	}
	if len(out) == 0 || len(out) == len(cs) {
		return cs, pl, nil, nil
	}
	if parallel {
		pl.order = order
	}
	return out, pl, small, smallW
}
