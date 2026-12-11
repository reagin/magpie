package gateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend"
	"github.com/yetone/magpie/internal/gateway/backend/cursor"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/provider"
)

// Serving a request with a Cursor account: asking its agent through
// cursor's protocol, and the reply's usage and steps.

// cursorAgentURL is the agent API to run on with this token. As
// cursor-agent does, it is what ServerConfigService/GetServerConfig names
// in its agentUrlConfig — a team may be served in one region only, and
// the global API turns it away — asked once a token, and again when fresh
// is set; the global one while it can't be had.
func (s *Server) cursorAgentURL(ctx context.Context, tok string, fresh bool) string {
	h := sha256.Sum256([]byte(tok))
	key := hex.EncodeToString(h[:])
	c := &cursor.Endpoint
	c.Lock()
	defer c.Unlock()
	if !fresh && c.Key == key && (c.Listed || time.Since(c.At) < time.Minute) {
		return c.URL
	}
	u, err := s.cursorServerAgent(ctx, tok)
	if err != nil {
		if ctx.Err() != nil { // the caller gone: nothing learned
			return cursor.Agent
		}
		u = cursor.Agent
	}
	c.Key, c.URL, c.At, c.Listed = key, u, time.Now(), err == nil
	return u
}

// cursorServerAgent is the agent API Cursor's server config names. The CLI
// takes agentUrl in privacy mode, which the Run always asks for, and
// agentnUrl otherwise.
func (s *Server) cursorServerAgent(ctx context.Context, tok string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, cursor.API+"/aiserver.v1.ServerConfigService/GetServerConfig", strings.NewReader("{}"))
	if err != nil {
		return "", err
	}
	hr.Header.Set("Content-Type", "application/json")
	hr.Header.Set("Connect-Protocol-Version", "1")
	hr.Header.Set("Authorization", "Bearer "+tok)
	hr.Header.Set("x-cursor-client-version", cursor.Version())
	hr.Header.Set("x-cursor-client-type", "cli")
	hr.Header.Set("x-ghost-mode", "true")
	res, err := s.client.Do(hr)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode/100 != 2 {
		return "", errors.New(res.Status)
	}
	var cfg struct {
		AgentURLConfig struct {
			AgentURL  string `json:"agentUrl"`
			AgentnURL string `json:"agentnUrl"`
		} `json:"agentUrlConfig"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return "", err
	}
	for _, raw := range []string{cfg.AgentURLConfig.AgentURL, cfg.AgentURLConfig.AgentnURL} {
		if u, err := url.Parse(raw); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
			return strings.TrimRight(raw, "/"), nil
		}
	}
	return "", errors.New("no agent URL in the server config")
}

// serveCursor answers a request through Cursor's API.
func (s *Server) serveCursor(w http.ResponseWriter, r *http.Request, from provider.Protocol, p provider.Provider, model string, body []byte, usage *ir.Usage) (int, string) {
	req, err := parse(from, body)
	if err != nil {
		return writeError(w, from, 400, err.Error()), err.Error()
	}
	// the vendor's own API is told the answer's format in words
	req = req.inSystem()
	req.Model = model
	if conv := cursorConversation(r.Header, req.CacheKey, body); conv != "" {
		r = r.WithContext(context.WithValue(r.Context(), cursor.ConvKey{}, conv))
	}
	ask := s.askCursor(model)
	if search := req.WebSearch && !searching(r.Context()) && canSearchFor(p); search || req.Advisor != "" {
		return s.searchReply(w, r, from, p, req, usage, ask, search)
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	events, status, msg := ask(ctx, req)
	if events == nil {
		return writeError(w, from, status, msg), msg
	}
	return relay(w, r, from, "Cursor", req, events, usage, cancel, nil, func(string, string, bool) {})
}

// askCursor is a round for Cursor's API.
func (s *Server) askCursor(model string) round {
	return func(ctx context.Context, req *Request) (<-chan ir.Event, int, string) {
		tok, err := cursor.Token()
		if err != nil {
			return nil, 401, "Cursor: " + err.Error()
		}
		id := cursor.ModelID(model, req.Effort, req.Fast)
		if id == "auto" { // Cursor's pick, which its API calls default
			id = "default"
		}
		base := s.cursorAgentURL(ctx, tok, false)
		_, maxMode := cursor.MaxOnly.Load(id)
		events, status, msg := s.cursorRun(ctx, req, model, id, tok, base, maxMode)
		if events == nil && cursor.Regional(msg) {
			// the team moved, or the config was kept from before: once more
			// with what the config says now
			if fresh := s.cursorAgentURL(ctx, tok, true); fresh != base {
				base = fresh
				events, status, msg = s.cursorRun(ctx, req, model, id, tok, base, maxMode)
			}
		}
		if events == nil && !maxMode && cursor.MaxRequired(msg) {
			// a model Cursor serves only in Max Mode: in Max Mode, as
			// cursor-agent turns it on for such a model, and so from now
			// on. An account Max Mode isn't open to gets Cursor's answer.
			cursor.MaxOnly.Store(id, true)
			events, status, msg = s.cursorRun(ctx, req, model, id, tok, base, true)
		}
		return events, status, msg
	}
}

// cursorRun is one Run of the request on the agent API at base, in Max
// Mode when maxMode is set.
func (s *Server) cursorRun(ctx context.Context, req *Request, model, id, tok, base string, maxMode bool) (<-chan ir.Event, int, string) {
	tools := bridgeTools(req)
	msgs := cursor.Messages(&req.Request, tools)
	conv, _ := ctx.Value(cursor.ConvKey{}).(string)
	if conv == "" { // a new one: the Run's usage event is found by it
		conv = cursor.UUID()
	}
	since := time.Now()
	run, blobs := cursor.BuildRun(msgs, cursor.LastUser(&req.Request), tools, id, conv, maxMode)

	// the Run ends with the turn, or once the calls are made
	rctx, cancel := context.WithCancel(ctx)
	pr, pw := io.Pipe()
	st := &cursor.Stream{Pipe: pw, Blobs: blobs}
	hr, err := http.NewRequestWithContext(rctx, http.MethodPost, base+"/agent.v1.AgentService/Run", pr)
	if err != nil {
		cancel()
		return nil, 500, "Cursor: " + err.Error()
	}
	hr.Header.Set("Content-Type", "application/connect+proto")
	hr.Header.Set("Connect-Protocol-Version", "1")
	hr.Header.Set("Authorization", "Bearer "+tok)
	hr.Header.Set("x-cursor-client-version", cursor.Version())
	hr.Header.Set("x-cursor-client-type", "cli") // else Cursor adds a prompt of its own
	hr.Header.Set("x-ghost-mode", "true")        // privacy mode: nothing kept for training
	hr.Header.Set("x-request-id", cursor.UUID())
	// none of Cursor's own tools, only the caller's
	hr.Header.Set("x-cursor-agent-allowed-tools", "mcp_tool_call,get_mcp_tools_tool_call")
	go st.Send(run)
	go st.Heartbeat(rctx)
	res, err := s.client.Do(hr)
	if err != nil {
		cancel()
		pw.Close()
		return nil, 502, "Cursor: " + err.Error()
	}
	res = notAnAPIReply(res, "") // a web page served 200 (#1012)
	if res.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		cancel()
		pw.Close()
		status, msg := cursor.Failure(res.StatusCode, b)
		return nil, status, "Cursor: " + msg
	}
	raw := make(chan ir.Event, 16)
	st.Done = func() {
		res.Body.Close()
		pw.Close()
	}
	st.Step = func(ctx context.Context) (ir.Usage, bool) {
		return s.cursorStepUsage(ctx, tok, conv, since)
	}
	go func() {
		defer res.Body.Close()
		defer pw.Close()
		defer cancel()
		st.Decode(rctx, bufio.NewReaderSize(res.Body, 64<<10), raw, tools)
	}()
	// an error comes before anything of the answer: out of quota, a
	// model the plan doesn't have — answered with its own status
	first, ok := <-raw
	if !ok {
		return nil, 502, "Cursor: an empty reply"
	}
	if first.Kind == ir.KError {
		cancel()
		status := st.Status
		if status == 0 {
			status = 502
		}
		return nil, status, "Cursor: " + first.Text
	}
	out := make(chan ir.Event, 16)
	go func() {
		defer close(out)
		send := func(ev ir.Event) bool {
			select {
			case out <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}
		if !send(ir.Event{Kind: ir.KStart, MsgID: "msg_" + backend.RandomToken()[:24], Model: model}) || !send(first) {
			return
		}
		for ev := range raw {
			// a guess only when Cursor counted nothing: a prompt read whole
			// from the cache leaves no uncached rest
			if u := ev.Usage; ev.Kind == ir.KUsage && u.Input == 0 && u.CacheRead == 0 && u.CacheWrite == 0 {
				ev.Usage.Input = estimate(req)
			}
			if !send(ev) {
				return
			}
		}
	}()
	return out, 0, ""
}

// cursorStepUsage is the usage of the Run of conversation conv started at
// since, as the dashboard's usage events count it; false when none shows
// in time.
func (s *Server) cursorStepUsage(ctx context.Context, tok, conv string, since time.Time) (ir.Usage, bool) {
	end := time.Now().Add(cursor.StepWait.Until)
	cursor.Claimed.Lock()
	for k, at := range cursor.Claimed.At {
		if time.Since(at) > 10*time.Minute {
			delete(cursor.Claimed.At, k)
		}
	}
	cursor.Claimed.Unlock()
	wait := func(d time.Duration) bool {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-t.C:
			return true
		case <-ctx.Done():
			return false
		}
	}
	if !wait(cursor.StepWait.First) {
		return ir.Usage{}, false
	}
	for {
		u, ok, stop := s.cursorUsageEvent(ctx, tok, conv, since)
		if ok {
			return u, true
		}
		if stop || time.Now().Add(cursor.StepWait.Every).After(end) || !wait(cursor.StepWait.Every) {
			return ir.Usage{}, false
		}
	}
}

// cursorUsageEvent is one look for the Run's usage event: the earliest of
// conv's not counted yet since the Run began; stop when the account can't
// read them.
func (s *Server) cursorUsageEvent(ctx context.Context, tok, conv string, since time.Time) (u ir.Usage, ok, stop bool) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	q, _ := json.Marshal(map[string]any{
		"teamId": 0, "page": 1, "pageSize": 50,
		"startDate": strconv.FormatInt(since.Add(-time.Minute).UnixMilli(), 10),
		"endDate":   strconv.FormatInt(time.Now().Add(time.Minute).UnixMilli(), 10),
	})
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, cursor.API+"/aiserver.v1.DashboardService/GetFilteredUsageEvents", bytes.NewReader(q))
	if err != nil {
		return ir.Usage{}, false, true
	}
	hr.Header.Set("Content-Type", "application/json")
	hr.Header.Set("Connect-Protocol-Version", "1")
	hr.Header.Set("Authorization", "Bearer "+tok)
	hr.Header.Set("x-cursor-client-version", cursor.Version())
	hr.Header.Set("x-cursor-client-type", "cli")
	hr.Header.Set("x-ghost-mode", "true")
	res, err := s.client.Do(hr)
	if err != nil {
		return ir.Usage{}, false, false
	}
	defer res.Body.Close()
	if res.StatusCode/100 == 4 && res.StatusCode != http.StatusTooManyRequests {
		return ir.Usage{}, false, true // not this account's to read
	}
	var out struct {
		Events []struct {
			Timestamp      string `json:"timestamp"`
			ConversationID string `json:"conversationId"`
			TokenUsage     *struct {
				Input      float64 `json:"inputTokens"`
				Output     float64 `json:"outputTokens"`
				CacheRead  float64 `json:"cacheReadTokens"`
				CacheWrite float64 `json:"cacheWriteTokens"`
			} `json:"tokenUsage"`
		} `json:"usageEventsDisplay"`
	}
	if res.StatusCode/100 != 2 || json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&out) != nil {
		return ir.Usage{}, false, false
	}
	cursor.Claimed.Lock()
	defer cursor.Claimed.Unlock()
	best, bestAt := -1, int64(0)
	for i, e := range out.Events {
		at, err := strconv.ParseInt(e.Timestamp, 10, 64)
		if err != nil || e.ConversationID != conv || e.TokenUsage == nil || at < since.UnixMilli()-1000 {
			continue
		}
		if _, taken := cursor.Claimed.At[conv+"\x00"+e.Timestamp]; taken {
			continue
		}
		if best < 0 || at < bestAt {
			best, bestAt = i, at
		}
	}
	if best < 0 {
		return ir.Usage{}, false, false
	}
	e := out.Events[best]
	cursor.Claimed.At[conv+"\x00"+e.Timestamp] = time.Now()
	t := e.TokenUsage
	return ir.Usage{Input: int(t.Input), Output: int(t.Output), CacheRead: int(t.CacheRead), CacheWrite: int(t.CacheWrite)}, true, false
}

// cursorConversation is the AgentRunRequest's conversation_id for a
// conversation: the same on every request of it, so that Cursor's backend
// keeps sending it to the machine that has its prompt cached — the
// x-grok-conv-id grokSigned sends xAI for Grok, which caches by machine
// (#498). Cursor's own client keeps one conversationId per agent session,
// so it is made from what names the session — the client's
// prompt_cache_key (Codex's thread id), else the agent's own session
// header (Claude Code's, OpenCode's) — together with the conversation's
// first user message, which every later request repeats: subagents
// running at once under one session (Claude Code's Task agents share its
// session id) are separate conversations to Cursor, as they are to its
// own client, and never one conversation sent twice at the same time.
// With nothing naming the session it is "", and each Run gets a new id
// as before: a first message alone ("hi") would put strangers'
// conversations under one id.
func cursorConversation(in http.Header, cacheKey string, body []byte) string {
	key := cacheKey
	if key == "" {
		key = nativeSessionOf(in)
	}
	if key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("cursor conversation\x00" + key + "\x00" + conversationID(http.Header{}, body)))
	return cursor.UUIDOf(sum[:])
}
