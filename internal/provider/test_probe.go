package provider

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/probelog"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/opencode"
)

// unreached is the hosts one test run couldn't connect to, with why
// (host:port → string): its other requests there fail at once with the
// same words instead of each waiting out its own connectWait. An answer
// that is slow, or a model that doesn't answer, is the model's and is
// never put here.
type unreached struct{ sync.Map }

type unreachedKey struct{}

func withUnreached(ctx context.Context) context.Context {
	if ctx.Value(unreachedKey{}) != nil {
		return ctx
	}
	return context.WithValue(ctx, unreachedKey{}, &unreached{})
}

// errNoConnect is the cause a probe's request is ended with when its
// connection wasn't had in connectWait.
var errNoConnect = errors.New("no connection")

// hostOnly reports whether err says the host can't be reached at all,
// whatever is asked of it: its name doesn't resolve, nothing takes the
// connection, the connection wasn't had in connectWait, or its
// certificate isn't trusted.
func hostOnly(err error) bool {
	var dns *net.DNSError
	var op *net.OpError
	var cert *tls.CertificateVerificationError
	return errors.Is(err, errNoConnect) || errors.As(err, &dns) || errors.As(err, &cert) || errors.As(err, &op) && op.Op == "dial"
}

// hostPort is u's host with its port, the scheme's when none is written.
func hostPort(u *url.URL) string {
	if u.Port() != "" {
		return u.Host
	}
	if u.Scheme == "http" {
		return net.JoinHostPort(u.Hostname(), "80")
	}
	return net.JoinHostPort(u.Hostname(), "443")
}

// connecting is ctx ended with errNoConnect when no connection was had
// in connectWait; stop ends its timer.
func connecting(ctx context.Context) (_ context.Context, stop func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	t := time.AfterFunc(connectWait, func() { cancel(errNoConnect) })
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { t.Stop() }})
	return ctx, func() { t.Stop(); cancel(nil) }
}

// AuthHeaders is how a request to the vendor proves who it is. Anthropic's
// own API wants x-api-key alone, and so does Bedrock's, which turns away a
// request with both (#176); other compatible vendors take either, so both.
// Azure OpenAI takes a key in api-key alone: a Bearer there is an Entra ID
// token, and the key sent as one is turned away.
func AuthHeaders(p Provider, proto Protocol) map[string]string {
	// Vertex AI's is the Google token Sign sets, which a key would replace
	if p.Key == "" || p.IsVertex() {
		return map[string]string{}
	}
	if p.IsAzure() {
		if proto == Anthropic {
			return map[string]string{"x-api-key": p.Key}
		}
		return map[string]string{"api-key": p.Key}
	}
	if proto == Gemini && !p.FactoryGemini() {
		// Google's Gemini API takes an API key here, and turns one away as
		// a Bearer token ("Expected OAuth 2 access token"); relays that
		// answer as it does read it here too
		return map[string]string{"x-goog-api-key": p.Key}
	}
	if proto == Anthropic {
		if strings.HasSuffix(p.Host(), "anthropic.com") || p.IsBedrock() {
			return map[string]string{"x-api-key": p.Key}
		}
		// a vendor that takes one alone (AuthHeader, RetryOneAuth)
		switch p.AuthHeader {
		case AuthXAPIKey:
			return map[string]string{"x-api-key": p.Key}
		case AuthBearer:
			return map[string]string{"Authorization": "Bearer " + p.Key}
		}
		return map[string]string{"x-api-key": p.Key, "Authorization": "Bearer " + p.Key}
	}
	return map[string]string{"Authorization": "Bearer " + p.Key}
}

// ownRequests is ctx with the requests sent under it written into the
// request log as magpie's own, of kind (probelog), for p.
func (p Provider) ownRequests(ctx context.Context, kind string) context.Context {
	account := ""
	if p.Account != nil {
		account = p.Account.User
	}
	return probelog.With(ctx, kind, p.ID, account)
}

// The test is one row of the request log, written here with what came of
// it: the vendor's error, a stream's error after its 200 too. Do would
// write the status alone, so a failed test's row said nothing of why
// (ysm119 on Discord: "no answer", and no error to find anywhere).
func probe(ctx context.Context, p Provider, proto Protocol, url string, body []byte, model string, wait time.Duration) Result {
	r := probeRetried(ctx, p, proto, url, body, model, wait)
	if r.Account == "" {
		r.Account = p.testedAccount()
	}
	return r
}

func probeRetried(ctx context.Context, p Provider, proto Protocol, url string, body []byte, model string, wait time.Duration) Result {
	r := probeAt(ctx, p, proto, url, body, model, wait)
	page := r.Status == http.StatusBadGateway && ServedPage(r.Error)
	if r.Status != http.StatusNotFound && !page {
		return r
	}
	// a relay given without the /v1 it serves OpenAI's API under
	// (Cyrus_4433 on X: claude-relay-service's …/openai, whose chat is at
	// …/openai/v1/chat/completions, answered every model 404 Not Found;
	// sarosaka1023 on X: new-api's site answers its root's
	// /chat/completions 200 with its web page) is asked there too, and an
	// answer there sets the base right, so the gateway's requests go there
	// as well
	if base, at, ok := p.missingV1(proto, url); ok {
		v := probeAt(ctx, p, proto, at, body, model, wait)
		if v.OK {
			p.setV1(base)
			v.V1 = base + "/v1"
			return v
		}
		if page && v.Status != 0 && v.Status != http.StatusNotFound && !(v.Status == http.StatusBadGateway && ServedPage(v.Error)) {
			// the API is there, and refused (a key it doesn't take): its
			// refusal is the answer, and says where it is
			v.Error += " — " + MissingV1Hint(base)
			return v
		}
	}
	return r
}

// MissingV1Hint says what to change when a relay's base URL base, given
// without /v1, was answered with the relay's web page and its API under
// /v1 answered.
func MissingV1Hint(base string) string {
	return "the Base URL " + base + " answers with the relay's website, not its API, which is under /v1: set the Base URL to " + base + "/v1"
}

func probeAt(ctx context.Context, p Provider, proto Protocol, url string, body []byte, model string, wait time.Duration) Result {
	r := probeOnce(ctx, p, proto, url, body, model, wait)
	if proto == Chat && r.Status == http.StatusBadRequest {
		// a vendor whose 400 names the other reply-length field as the
		// one to send (a relay in front of OpenAI's reasoning models, or
		// one that reads max_tokens alone) is asked once more with it, as
		// the gateway asks it (forward)
		if b, ok := WithTokenField(body, TokenFieldWanted([]byte(r.Error))); ok {
			return probeOnce(ctx, p, proto, url, b, model, wait)
		}
	}
	if !p.AsksWhole() && (r.Status == http.StatusBadRequest || r.Status == http.StatusUnprocessableEntity) && StreamRequired([]byte(r.Error)) {
		// a backend that only streams (a claude-relay-service's
		// Responses, Cyrus_4433 on X: "Stream must be set to true") is
		// asked once more streamed, as the gateway asks it
		if b, ok := WithStream(body); ok {
			return probeOnce(ctx, p, proto, url, b, model, wait)
		}
	}
	return r
}

// missingV1 is the base of url, proto's endpoint at an OpenAI-style base
// with no version in its path, and the same endpoint under that base's
// /v1. Only a key's own base is asked so: a sign-in, a plugin, Azure,
// Bedrock and Vertex AI have paths of their own, and a versioned base
// (…/api/plan/v3) is the vendor's API as written (fixV1).
func (p Provider) missingV1(proto Protocol, url string) (base, at string, ok bool) {
	end := map[Protocol]string{Chat: "/chat/completions", Responses: "/responses"}[proto]
	if end == "" {
		return "", "", false
	}
	base, found := strings.CutSuffix(url, end)
	if !found || base == "" || strings.TrimRight(base, "/") != p.v1Missable(proto) {
		return "", "", false
	}
	base = strings.TrimRight(base, "/")
	return base, base + "/v1" + end, true
}

// v1Missable is p's OpenAI base for proto, without a trailing slash, when
// it is one a relay's /v1 may be missing from (missingV1): a URL, not an
// account's or a cloud's, with no version in its path (catalog.Versioned:
// a vendor's …/v3 or …/v1beta is its API as written); "" otherwise.
func (p Provider) v1Missable(proto Protocol) string {
	if proto != Chat && proto != Responses || p.Account != nil || p.IsAzure() || p.IsBedrock() || p.IsVertex() {
		return ""
	}
	base := strings.TrimRight(strings.TrimSpace(p.Base(proto)), "/")
	if base == "" || catalog.Versioned(base) {
		return ""
	}
	return base
}

func probeOnce(ctx context.Context, p Provider, proto Protocol, url string, body []byte, model string, wait time.Duration) (r Result) {
	ctx = WithModel(ctx, p.ID, model) // the model's own headers, as its requests carry
	if ModelProxy(p.ID, model) != "" {
		ctx = p.Via(ctx) // and its own proxy (modelproxy.go)
	}
	r = Result{Protocol: proto, Model: model}
	if model == "" {
		r.Error = "no model to try: expose one, or refresh the model list"
		return r
	}
	if p.IsPlugin() {
		// the plugin host started and the account's loader run (a
		// sign-in renewed) under the caller's time, as a warm host
		// answers the gateway, not the probe's: a cold host took the
		// whole of it (mingxia_16024)
		p.warmPlugin(ctx)
		wait = max(wait, pluginTestWait)
	}
	if p.IsRemoteMagpie() {
		// it serves plugins' models too, and retries for them
		// (pluginTestWait)
		wait = max(wait, pluginTestWait)
	}
	ctx, cancel := context.WithTimeout(probelog.WithModel(ctx, model), wait)
	defer cancel()
	rctx := ctx
	logged := probelog.Pending(ctx)
	if logged {
		rctx = probelog.Taken(ctx)
	}
	if !p.IsPlugin() && (p.Account == nil || p.Account.transport == nil && p.Account.clientFor == nil) {
		// a plugin's or an account's own client may make no connection
		// that tells the trace
		var stop func()
		rctx, stop = connecting(rctx)
		defer stop()
	}
	req, err := http.NewRequestWithContext(rctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		r.Error = err.Error()
		return r
	}
	host := hostPort(req.URL)
	dead, _ := ctx.Value(unreachedKey{}).(*unreached)
	if dead != nil {
		if why, ok := dead.Load(host); ok {
			r.Error = why.(string)
			return r
		}
	}
	req.Header.Set("Content-Type", "application/json")
	if proto == Anthropic {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	if opencode.URL(url) {
		OpenCodeClient(req.Header, "", "", "") // a session of the probe's own, from the home folder
	}
	if p.IsCline() {
		ClineClient(req.Header)
	}
	if p.IsKilo() {
		KiloClient(req.Header, p.Key, "")
	}
	if client := testClient(ctx); client != "" {
		clientHeaders(client, req.Header)
	}
	if p.IsPlugin() {
		// a model its vendor has queued is said so at once, not waited
		// out for minutes as an agent's turn is (Qoder's free models)
		req.Header.Set(FallbackHeader, "1")
	}
	if p.IsRemoteMagpie() {
		// its gateway takes no pause that ends past the test's wait, and
		// the test is told the error (WaitHeader, plugins#827)
		req.Header.Set(WaitHeader, strconv.Itoa(int(wait/time.Second)))
	}
	if err := p.Sign(ctx, req, proto, body); err != nil {
		r.Error = err.Error()
		return r
	}
	// the OpenCode account, else the user's key, and what OpenCode's
	// Console gives it, as the gateway sends it (opencode_account.go)
	OpenCodeFreeAuth(req)
	if opencode.URL(url) {
		// gzipped, as the gateway sends it and OpenCode 2.4.3 and later
		// send theirs (opencode_gzip.go)
		OpenCodeCompressed(req, body)
	}
	if p.chatGPTDraws(model) && strings.HasSuffix(req.URL.Path, "/images/generations") {
		// as the gateway asks it: the images API answers in JSON, not the
		// stream Codex's signing asks of its Responses, with Codex CLI's
		// own ids (codex-rs ext/image-generation)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("x-codex-imagegen-request-id", randomUUID())
		req.Header.Set("x-codex-image-turn-id", randomUUID())
	}
	start := time.Now()
	// each request sent, a retry's too, is a row; the last one carries
	// what the test came to
	type try struct {
		url    string
		start  time.Time
		status int
		err    error
	}
	var tries []try
	send := func(q *http.Request) (*http.Response, error) {
		t := try{url: q.URL.String(), start: time.Now()}
		res, err := p.Do(http.DefaultClient, q)
		if t.err = err; err == nil {
			t.status = res.StatusCode
		}
		tries = append(tries, t)
		return res, err
	}
	if logged {
		defer func() {
			for i, t := range tries {
				if i == len(tries)-1 {
					if r.Status != 0 {
						t.status = r.Status
					}
					if r.Error != "" {
						t.err = errors.New(r.Error)
					}
				}
				probelog.Note(ctx, t.url, http.MethodPost, t.start, t.status, t.err)
			}
		}()
	}
	res, err := send(req)
	if err == nil && proto == Anthropic {
		// a vendor that takes one of the two key headers alone
		res, err = RetryOneAuth(p, req, res, send)
	}
	if err == nil && proto == Gemini {
		// a relay's Gemini API that takes the key as a Bearer token alone
		// (gemini_relay.go, #9764)
		res, err = RetryGeminiBearer(p, req, res, send)
	}
	if err == nil && proto == Chat {
		// a GLM Coding Plan's key at Zhipu's pay-as-you-go endpoint
		res, err = RetryZhipuCoding(p, req, res, send)
	}
	if err == nil && opencode.URL(req.URL.String()) {
		// one of Zen's free models whose key Zen turned away as a key,
		// asked again signed out, as the gateway asks it
		res, err = RetryZenFreePublic(p, proto, req, res, send)
	}
	if err == nil && opencode.URL(req.URL.String()) {
		// a free model OpenCode Go turns away ("Model is unavailable",
		// "isn't included in OpenCode Go") asked at Zen's free tier with
		// the user's key, as the gateway asks it
		res, err = RetryOpenCodeFreeOnZen(p, proto, req, res, send)
	}
	if err == nil {
		// Zhipu's Responses API refuses a key 200, in an envelope: the
		// refusal it is, not a green check (@xanahopper on X)
		res = ZhipuEnveloped(req, res)
		// a web page or an empty body answered 200 is no answer, as the
		// gateway reads it (NotAnAPIReply): a relay's site, which answers
		// any path it doesn't serve, made a wrong Gemini URL's models
		// green while agents' requests there failed (Neo on Discord)
		res = NotAnAPIReply(res, "")
	}
	r.Millis = time.Since(start).Milliseconds()
	if err != nil {
		r.Error = strings.TrimPrefix(err.Error(), "Post \""+url+"\": ")
		if context.Cause(rctx) == errNoConnect {
			err, r.Error = errNoConnect, fmt.Sprintf("couldn't connect to %s in %s", req.URL.Host, connectWait)
		} else if ctx.Err() == context.DeadlineExceeded {
			r.Error = fmt.Sprintf("no answer in %s", time.Since(start).Round(time.Second))
		}
		if dead != nil && hostOnly(err) {
			dead.Store(host, r.Error)
		}
		return r
	}
	defer res.Body.Close()
	r.Status = res.StatusCode
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		// a stream is answered 200 before the model has said anything, and
		// can still fail in it: read on to its first word or its error
		if streams(body) {
			if msg, failed := streamAnswer(res.Body); failed {
				r.Error = msg
				if ctx.Err() == context.DeadlineExceeded {
					r.Error = fmt.Sprintf("no answer in %s", time.Since(start).Round(time.Second))
				}
				return r
			}
		}
		r.OK = true
		return r
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	r.Error = APIError(b, res.Status)
	if hint := p.RefusalHint(res.StatusCode, b); hint != "" {
		r.Error += " — " + hint
	}
	if p.IsPlugin() && res.StatusCode == http.StatusServiceUnavailable && res.Header.Get("Retry-After") != "" && strings.Contains(strings.ToLower(r.Error), "queued") {
		// asked not to wait (FallbackHeader), a plugin says its vendor's
		// queue at once. A model in a queue is served, and an agent's
		// turn waits it out: not a failed test (Mr7Faith on X: Qoder's
		// models were red all day while queued)
		r.OK, r.Queued, r.Error = true, r.Error, ""
		return r
	}
	r.otherAPI = catalog.WrongEndpoint(res.StatusCode, b)
	r.Unserved = catalog.APIRefused(res.StatusCode, b)
	r.modelGone = !r.otherAPI && !r.Unserved && modelUnservedHere(res.StatusCode, b)
	return r
}

// modelUnservedHere is a refusal of the model asked as one the vendor
// doesn't serve the key, the key itself good: sub2api's 404 "Model
// \"gpt-5.6\" is not supported by any configured account in this group"
// for a model its /v1/models lists (Sidrune AI, Axo 11-20). The words are
// ModelUnserved's, the gateway's for resting that model alone, with none
// of a sign-in's beside them.
func modelUnservedHere(status int, body []byte) bool {
	switch status {
	case http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity:
	default:
		return false
	}
	words := catalog.Words(body)
	return ModelUnserved.Match(words) && !signInWords.Match(words)
}

// streams reports whether a request body asks for a stream.
func streams(body []byte) bool {
	var v struct {
		Stream bool `json:"stream"`
	}
	return json.Unmarshal(body, &v) == nil && v.Stream
}

// streamAnswer reads a streamed answer up to the first thing the model
// says — a word, a thought or a tool call, in Chat's, Responses' or
// Anthropic's events — and reports an error the stream gives before that.
// A stream that ends with neither was answered, as a 200 always was; one
// broken off, or held open past the probe's wait, was not.
func streamAnswer(r io.Reader) (msg string, failed bool) {
	sc := bufio.NewScanner(io.LimitReader(r, 1<<20))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		data, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "" || data == "[DONE]" {
			continue
		}
		var ev struct {
			Type     string          `json:"type"`
			Error    json.RawMessage `json:"error"`
			Response struct {
				Error json.RawMessage `json:"error"`
			} `json:"response"`
			Choices []struct {
				Delta map[string]any `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &ev) != nil {
			continue
		}
		if ev.Type == "error" || len(ev.Error) > 0 && string(ev.Error) != "null" {
			return APIError([]byte(data), "error in the stream"), true
		}
		if ev.Type == "response.failed" {
			if len(ev.Response.Error) > 0 && string(ev.Response.Error) != "null" {
				return APIError([]byte(`{"error":`+string(ev.Response.Error)+`}`), "response failed"), true
			}
			return "response failed", true
		}
		if ev.Type == "content_block_start" || ev.Type == "content_block_delta" || ev.Type == "response.output_item.added" ||
			strings.HasPrefix(ev.Type, "response.") && strings.HasSuffix(ev.Type, ".delta") {
			return "", false
		}
		for _, c := range ev.Choices {
			for _, k := range []string{"content", "reasoning", "reasoning_content", "tool_calls"} {
				if v, ok := c.Delta[k]; ok && v != nil && v != "" {
					return "", false
				}
			}
		}
	}
	if err := sc.Err(); err != nil {
		return "the stream broke off before the model answered: " + err.Error(), true
	}
	return "", false
}
