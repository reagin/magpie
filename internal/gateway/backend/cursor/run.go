package cursor

// Cursor is a built-in subscription on this branch (gateway); upstream
// serves it through @magpie-community/opencode-cursor-auth instead.

// A Cursor subscription is served through the API cursor-agent talks to —
// AgentService/Run, a Connect stream both ways over HTTP/2 — with the CLI's
// sign-in; the protobuf and Connect framing are connect.go's.
//
// Cursor keeps a conversation on its client: each message of the prompt is
// an AI SDK message in JSON, a blob named by its sha256, which the server
// asks the client for as it reads them. So each request goes whole, as such
// a conversation, the caller's system prompt at its head, and the server
// adds nothing of its own; the Run only resumes it. The caller's tools are
// MCP tools, which the model calls through Cursor's CallDynamicTool: the
// server hands each call to the client to run, and once it has said how
// many a step made, the stream is closed and the calls go to the caller,
// whose results come back in the next request's conversation. Nothing else
// the server asks the client to run — a shell, a file read — is run.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/provider"
	providercursor "github.com/yetone/magpie/internal/provider/cursor"
)

// Token and Version are the sign-in and the CLI version the
// API is told of, API the API that says where a team's agent API is,
// Agent the one used when it can't say, and cursorVariants the ids a
// model magpie offers stands for, baseOf the other way round; vars
// so tests can stand in for them.
var (
	Token          = provider.CursorToken
	Version        = providercursor.ClientVersion
	API            = "https://api2.cursor.sh"
	Agent          = "https://agentn.global.api5.cursor.sh"
	cursorVariants = providercursor.Variants
	baseOf         = providercursor.ModelBase
)

// Endpoint is the agent API last picked, for the token (by its
// hash) it was picked for.
var Endpoint struct {
	sync.Mutex
	Key    string
	URL    string
	At     time.Time
	Listed bool // the server config named it; else it is Agent
}

// Regional tells an error of the region a team may be served in:
// "This region is not yet available for your team".
func Regional(msg string) bool {
	return strings.Contains(strings.ToLower(msg), "region")
}

// ModelID is Cursor's id for a model magpie offers, at the effort
// asked for: the family's variant at it; else, for an effort between the
// ones it has, the one Cursor picks by default (gpt-5.2 is low, high and
// one without an effort); else the nearest. Fast, when asked, is from the
// family's fast one. An id of Cursor's own at an effort (grok-4.7-low, one
// an agent was set to before) is at the effort asked for, and fast, where
// Cursor has that id; else it goes as it is.
func ModelID(model, effort string, fast bool) string {
	if base, at, ok := baseOf(model); ok {
		if effort == "" {
			effort = at
		}
		if fast && !strings.HasSuffix(base, "-fast") {
			if _, ok := cursorVariants(base + "-fast"); ok {
				base += "-fast"
			}
		}
		if vs, ok := cursorVariants(base); ok && vs[effort] != "" && effort != "" {
			return vs[effort]
		}
		return model
	}
	if fast && !strings.HasSuffix(model, "-fast") {
		if _, ok := cursorVariants(model + "-fast"); ok {
			model += "-fast"
		}
	}
	vs, ok := cursorVariants(model)
	if !ok {
		return model
	}
	if effort == "" {
		return vs[""]
	}
	if id := vs[effort]; id != "" {
		return id
	}
	var levels []string
	unnamed := true // the default has no effort of its own
	for _, l := range ir.EffortRank {
		if id := vs[l]; id != "" {
			levels = append(levels, l)
			unnamed = unnamed && id != vs[""]
		}
	}
	if len(levels) == 0 {
		return vs[""]
	}
	at := slices.Index(ir.EffortRank, effort)
	if unnamed && at > slices.Index(ir.EffortRank, levels[0]) && at < slices.Index(ir.EffortRank, levels[len(levels)-1]) {
		return vs[""]
	}
	return vs[ir.FitEffort(effort, levels)]
}

// NoResult answers a call the conversation never answered.
const NoResult = "Tool use was interrupted and did not produce a result."

// cursorCall is how the model calls an MCP tool.
const cursorCall = "CallDynamicTool"

// MaxOnly are the ids Cursor said it serves in Max Mode only.
var MaxOnly sync.Map

// MaxRequired is Cursor's refusal of a model asked for without Max
// Mode (cursor-agent's MAX_MODE_REQUIRED): "Max Mode Required: The model
// "gpt-5.6-luna-low" requires Max Mode to be enabled. …" (ARNO on Discord).
func MaxRequired(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "max mode required") || strings.Contains(low, "max_mode_required") || strings.Contains(low, "requires max mode")
}

// Failure is the status and message for Cursor's Connect error,
// whose details say it best: {"code", "message", "details": [{"debug":
// {"error", "details": {"title", "detail"}}}]}, or the same under "error"
// at a stream's end.
func Failure(status int, body []byte) (int, string) {
	type failure struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Details []struct {
			Debug struct {
				Error   string `json:"error"`
				Details struct {
					Title  string `json:"title"`
					Detail string `json:"detail"`
				} `json:"details"`
			} `json:"debug"`
		} `json:"details"`
	}
	var e struct {
		failure
		Error *failure `json:"error"`
	}
	if json.Unmarshal(body, &e) != nil {
		return cursorStatus(status, "", strings.TrimSpace(string(body)))
	}
	f := e.failure
	if e.Error != nil {
		f = *e.Error
	}
	msg := f.Message
	for _, d := range f.Details {
		if t := strings.TrimSpace(d.Debug.Details.Title + ": " + d.Debug.Details.Detail); t != ":" {
			msg = strings.Trim(t, ": ")
		}
	}
	if msg == "" || msg == "Error" {
		msg = f.Code
	}
	if f.Code == "" && status/100 == 2 { // a stream that ended well
		return status, msg
	}
	return cursorStatus(status, f.Code, msg)
}

// cursorStatus is the status and words for Cursor's error of this code and
// message. A region the team isn't served in says so, not to sign in: a
// sign-in doesn't change it.
func cursorStatus(status int, code, msg string) (int, string) {
	if msg == "" {
		msg = http.StatusText(status)
	}
	lower := strings.ToLower(msg)
	switch {
	case Regional(msg):
		return 403, msg + " — Cursor serves your team only in some regions and turned this request away; signing in again won't change that"
	case code == "permission_denied":
		return 403, msg
	case code == "unauthenticated" || status == 401 || strings.Contains(lower, "expired"):
		return 401, msg + " — sign in to Cursor again in magpie"
	case code == "resource_exhausted" || strings.Contains(lower, "quota") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "usage limit"):
		return 429, "usage limit reached: " + msg
	case strings.Contains(lower, "too long") || strings.Contains(lower, "context length") || strings.Contains(lower, "too many tokens"):
		return 400, "input is too long for the model's context: " + msg
	case code == "invalid_argument":
		return 400, msg
	case code == "unavailable":
		return 503, msg
	case code != "":
		return 502, msg
	}
	return status, msg
}

// ---- the conversation ----------------------------------------------------

// Messages is the conversation as AI SDK messages, in JSON: the
// system prompt with the caller's tools listed, then each turn. A tool
// result answers a call of the reply before it; a call left unanswered is
// answered for, as the API wants every call to have its result.
func Messages(r *ir.Request, tools []backend.Tool) [][]byte {
	var out [][]byte
	add := func(m map[string]any) {
		b, _ := json.Marshal(m)
		out = append(out, b)
	}
	if sys := r.System + cursorCatalog(tools); sys != "" {
		add(map[string]any{"role": "system", "content": sys})
	}
	var pending []string         // calls the last reply made, not yet answered
	names := map[string]string{} // a call's tool, by the call's id
	answer := func(results []any) {
		for _, id := range pending {
			results = append(results, Result(id, NoResult, true))
		}
		pending = nil
		if len(results) > 0 {
			add(map[string]any{"role": "tool", "content": results})
		}
	}
	for _, m := range ir.JoinSplitCalls(r.Messages) {
		if m.Role == "assistant" {
			answer(nil)
			var content []any
			for _, p := range m.Parts {
				switch p.Kind {
				case ir.Text:
					if p.Text != "" {
						content = append(content, map[string]any{"type": "text", "text": p.Text})
					}
				case ir.ToolCall:
					var args any = map[string]any{}
					if json.Valid(p.Args) {
						args = json.RawMessage(p.Args)
					}
					content = append(content, map[string]any{"type": "tool-call", "toolCallId": CallID(p.ID), "toolName": cursorCall,
						"args": map[string]any{"namespace": "magpie", "toolName": p.Name, "arguments": args}})
					pending = append(pending, p.ID)
					names[p.ID] = p.Name
				}
			}
			if len(content) > 0 {
				add(map[string]any{"role": "assistant", "content": content})
			}
			continue
		}
		// seen: the images tools returned, which a tool result can't hold
		// (its text alone is shown); they open the user's message after
		// the results, as magpie's Chat request gives them Cursor's plugin
		var results, seen, content []any
		for _, p := range m.Parts {
			switch p.Kind {
			case ir.ToolResult:
				if i := indexOf(pending, p.CallID); i >= 0 {
					pending = append(pending[:i], pending[i+1:]...)
					out := p.Text
					if n := len(p.Images); n > 0 {
						note := fmt.Sprintf("[The tool returned %d images; they follow in the next message.]", n)
						if n == 1 {
							note = "[The tool returned an image; it follows in the next message.]"
						}
						if strings.TrimSpace(out) != "" {
							out += "\n\n"
						}
						out += note
						of := "tool call " + p.CallID
						if name := names[p.CallID]; name != "" {
							of = name + " (" + of + ")"
						}
						seen = append(seen, map[string]any{"type": "text", "text": "[From the result of " + of + ":]"})
						for _, im := range p.Images {
							seen = append(seen, cursorImage(im))
						}
					}
					results = append(results, Result(p.CallID, out, p.IsError))
				}
			case ir.Text:
				if p.Text != "" {
					content = append(content, map[string]any{"type": "text", "text": p.Text})
				}
			case ir.Image:
				content = append(content, cursorImage(p))
			case ir.File:
				content = append(content, map[string]any{"type": "text", "text": ir.AttachmentText(p)})
			}
		}
		answer(results)
		content = append(seen, content...)
		if len(content) > 0 {
			add(map[string]any{"role": "user", "content": content})
		}
	}
	answer(nil)
	return out
}

// cursorImage is an image as the AI SDK message takes it, its bytes
// inline; one named only by a URL is told as an attachment.
func cursorImage(p ir.Part) map[string]any {
	if b, err := base64.StdEncoding.DecodeString(p.Data); err == nil && p.Data != "" {
		return map[string]any{"type": "image", "mimeType": p.MediaType,
			"image": map[string]any{"__type": "Uint8Array", "hex": hex.EncodeToString(b)}}
	}
	return map[string]any{"type": "text", "text": ir.AttachmentText(p)}
}

func indexOf(ids []string, id string) int {
	for i, x := range ids {
		if x == id {
			return i
		}
	}
	return -1
}

// Result is a tool's result, as the model is shown it.
func Result(id, text string, isError bool) map[string]any {
	var result any = text
	if json.Valid([]byte(text)) {
		result = json.RawMessage(text)
	}
	r := map[string]any{"type": "tool-result", "toolCallId": CallID(id), "toolName": cursorCall, "result": result,
		"experimental_content": []any{map[string]any{"type": "text", "text": text}}}
	if isError {
		r["isError"] = true
	}
	return r
}

// cursorCatalog lists the caller's tools for the model. It sees MCP tools
// only through Cursor's GetDynamicTools and CallDynamicTool, and Cursor
// names them in a prompt of its own, which this conversation goes without:
// without the list the model says it has no such tool.
func cursorCatalog(tools []backend.Tool) string {
	if len(tools) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n<dynamic_tool_catalog>\nThe tools below are available in the MCP namespace \"magpie\". Call one with `" + cursorCall + "` (namespace \"magpie\", toolName, arguments). Their schemas are given here, so there is no need to call `GetDynamicTools` first.\n")
	for _, t := range tools {
		b.WriteString("<tool name=\"" + t.Name + "\">\n" + t.Description + "\ninput schema: " + string(t.InputSchema) + "\n</tool>\n")
	}
	b.WriteString("</dynamic_tool_catalog>")
	return b.String()
}

// LastUser is the user's last words, which the turn is named by.
func LastUser(r *ir.Request) string {
	for i := len(r.Messages) - 1; i >= 0; i-- {
		if r.Messages[i].Role != "user" {
			continue
		}
		for _, p := range r.Messages[i].Parts {
			if p.Kind == ir.Text && p.Text != "" {
				return p.Text
			}
		}
	}
	return "."
}

// CallID is a call's id as Cursor gave it, before the line in it
// was sent to the caller as __.
func CallID(id string) string {
	if strings.HasPrefix(id, "call_") {
		return strings.Replace(id, "__fc_", "\nfc_", 1)
	}
	return id
}

// ---- the request ---------------------------------------------------------

func blobID(b []byte) []byte {
	h := sha256.Sum256(b)
	return h[:]
}

func UUID() string {
	b, _ := hex.DecodeString(backend.RandomToken()[:32])
	return UUIDOf(b)
}

// UUIDOf is 16 bytes as a version 4 UUID, the shape of every id Cursor's
// own client sends.
func UUIDOf(b []byte) string {
	b = slices.Clone(b[:16])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// ConvKey holds, in a request's context, the conversation_id its
// Runs go with.
type ConvKey struct{}

// BuildRun is the Run's first message, an AgentClientMessage with its
// run_request, and the blobs it names. The conversation state is the
// messages and one turn, which the server wants there to sample at all.
// conv is the conversation_id (cursorConversation), a new one when "".
// maxMode asks for the model in Max Mode, as cursor-agent does for a model
// Cursor serves only that way: ModelDetails' max_mode (7) and
// RequestedModel's (2).
func BuildRun(msgs [][]byte, lastUser string, tools []backend.Tool, model, conv string, maxMode bool) ([]byte, map[string][]byte) {
	if conv == "" {
		conv = UUID()
	}
	blobs := map[string][]byte{}
	put := func(b []byte) []byte {
		id := blobID(b)
		blobs[string(id)] = b
		return id
	}
	var state PB
	for _, m := range msgs {
		state = state.Bytes(1, put(m))
	}
	mid := UUID()
	user := PB{}.Str(1, lastUser).Str(2, mid).Varint(4, 1) // mode: agent
	turn := PB{}.Bytes(1, PB{}.Bytes(1, put(user)).Str(10, mid))
	state = state.Bytes(8, put(turn)).Varint(10, 1).Str(22, "cli")

	var defs []PB
	for _, t := range tools {
		defs = append(defs, ToolDef(t))
	}
	env := PB{}.Str(1, runtime.GOOS).Str(2, os.TempDir()).Str(10, "UTC")
	rc := PB{}.Bytes(4, env)
	var mcp PB
	for _, d := range defs {
		rc = rc.Bytes(7, d)
		mcp = mcp.Bytes(1, d)
	}
	action := PB{}.Bytes(2, PB{}.Bytes(2, rc)) // resume_action
	details, requested := PB{}.Str(1, model).Str(3, model).Str(4, model), PB{}.Str(1, model)
	if maxMode {
		details, requested = details.Varint(7, 1), requested.Varint(2, 1)
	}
	rr := PB{}.Bytes(1, state).Bytes(2, action).
		Bytes(3, details).
		Bytes(4, mcp).Str(5, conv).
		Bytes(9, requested).
		Varint(19, 1) // inline images
	return PB{}.Bytes(1, rr), blobs
}

// cursorUsage is a TurnEndedUpdate as magpie counts usage. Its
// input_tokens is the whole prompt, what was read from the cache and
// written to it included, as Cursor's own client has it (it takes both out
// to get the prompt's uncached rest); Usage.Input is that rest, as
// Anthropic's count and every other provider here has it, prompt() adding
// the cache back (#498). Its reasoning_tokens is kept as Reasoning.
func cursorUsage(uf []PBField) ir.Usage {
	in, cr, cw := int(PBNum(uf, 1)), int(PBNum(uf, 3)), int(PBNum(uf, 4))
	return ir.Usage{Input: max(in-cr-cw, 0), Output: int(PBNum(uf, 2)), CacheRead: cr, CacheWrite: cw, Reasoning: int(PBNum(uf, 5))}
}

// A step that calls the caller's tools has no TurnEndedUpdate: Cursor ends
// the turn, and tells what it used, only once the client has run the tools
// and sent their results in the same Run, and the caller runs them after
// the Run is closed (#676). Before that it sends nothing more than the
// conversation's checkpoint and heartbeats, and a cancelled Run ends with
// an error and no usage either. The dashboard's usage events count every
// Run, by its conversation_id, the uncached input apart from what was read
// from the cache and written to it, as TurnEndedUpdate does; one shows
// about 2.5 s after the Run is closed. StepWait is how long a step's
// is looked for: first after that long, then every so often until the
// end, after which it is guessed as before.
var StepWait = struct{ First, Every, Until time.Duration }{1500 * time.Millisecond, 500 * time.Millisecond, 6 * time.Second}

// Claimed are the usage events already counted, by conversation and
// time, so that two steps of one conversation never count the same one.
var Claimed = struct {
	sync.Mutex
	At map[string]time.Time
}{At: map[string]time.Time{}}

// ToolDef is an McpToolDefinition.
func ToolDef(t backend.Tool) PB {
	d := PB{}.Str(1, t.Name)
	if t.Description != "" {
		d = d.Str(2, t.Description)
	}
	var schema any
	if json.Unmarshal(t.InputSchema, &schema) == nil {
		d = d.Bytes(3, pbValue(schema))
	}
	return d.Str(4, "magpie").Str(5, t.Name).Str(6, string(t.InputSchema))
}

// pbValue is a google.protobuf.Value.
func pbValue(v any) PB {
	switch x := v.(type) {
	case nil:
		return PB{}.Varint(1, 0)
	case float64:
		return PB{}.double(2, x)
	case string:
		return PB{}.Str(3, x)
	case bool:
		n := uint64(0)
		if x {
			n = 1
		}
		return PB{}.Varint(4, n)
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var st PB
		for _, k := range keys {
			st = st.Bytes(1, PB{}.Str(1, k).Bytes(2, pbValue(x[k])))
		}
		return PB{}.Bytes(5, st)
	case []any:
		var l PB
		for _, e := range x {
			l = l.Bytes(1, pbValue(e))
		}
		return PB{}.Bytes(6, l)
	}
	return PB{}.Varint(1, 0)
}

// PBAny reads a google.protobuf.Value.
func PBAny(b []byte) any {
	for _, f := range PBFields(b) {
		switch f.Num {
		case 1:
			return nil
		case 2:
			return math.Float64frombits(f.Value)
		case 3:
			return string(f.Data)
		case 4:
			return f.Value != 0
		case 5:
			m := map[string]any{}
			for _, e := range PBFields(f.Data) {
				if e.Num != 1 {
					continue
				}
				var k string
				var v any
				for _, kv := range PBFields(e.Data) {
					switch kv.Num {
					case 1:
						k = string(kv.Data)
					case 2:
						v = PBAny(kv.Data)
					}
				}
				m[k] = v
			}
			return m
		case 6:
			l := []any{}
			for _, e := range PBFields(f.Data) {
				if e.Num == 1 {
					l = append(l, PBAny(e.Data))
				}
			}
			return l
		}
	}
	return nil
}

// ---- the stream ----------------------------------------------------------

// Stream is one Run: what the client sends, and the blobs the server
// may ask for.
type Stream struct {
	mu     sync.Mutex
	Pipe   *io.PipeWriter
	Blobs  map[string][]byte
	Status int // the status an error at the head is answered with
	// done closes the Run; step is the usage of a step that called tools,
	// which Cursor never tells the Run (cursorStepUsage)
	Done func()
	Step func(context.Context) (ir.Usage, bool)
}

func (st *Stream) Send(msg []byte) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.Pipe.Write(ConnectFrame(msg))
}

// Heartbeat tells the server the client is still there, as the CLI does.
func (st *Stream) Heartbeat(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			st.Send(PB{}.Bytes(7, nil))
		}
	}
}

// closeExec ends the server's request id, as every answer to one is.
func (st *Stream) closeExec(id uint64) {
	st.Send(PB{}.Bytes(5, PB{}.Bytes(1, PB{}.Varint(1, id))))
}

// Decode follows the server's messages into events until the turn ends, or
// the model has made its tool calls.
func (st *Stream) Decode(ctx context.Context, br *bufio.Reader, out chan<- ir.Event, tools []backend.Tool) {
	defer close(out)
	send := func(ev ir.Event) bool {
		select {
		case out <- ev:
			return true
		case <-ctx.Done():
			return false
		}
	}
	fail := func(status int, msg string) {
		st.Status = status
		send(ir.Event{Kind: ir.KError, Text: msg})
	}
	var calls, listed, said int
	// answered: the step's execs answered here, not handed to the caller
	// (Cursor's get_mcp_tools, a shell or file tool of its own refused).
	// Cursor's count of a step's calls takes them in (plugins #142).
	var answered int
	// stepDone is whether every call the step listed has come. A step
	// whose calls were all answered here goes on on Cursor's side, under
	// a count of its own: this one is spent, not left to end the next
	// step early.
	stepDone := func() bool {
		if listed == 0 || calls+answered < listed {
			return false
		}
		if calls > 0 {
			return true
		}
		listed, answered = 0, 0
		return false
	}
	var usage ir.Usage
	ended := false // Cursor said what the turn used
	var finish func()
	// settle is finish once a step that called tools has its usage: the
	// dashboard's count, the Run closed first, when the turn didn't end
	settle := func() {
		if calls > 0 && !ended && st.Step != nil {
			if st.Done != nil {
				st.Done()
			}
			if u, ok := st.Step(ctx); ok {
				usage = u
			}
		}
		finish()
	}
	finish = func() {
		if usage.Output == 0 {
			usage.Output = (said + 3) / 4
		}
		send(ir.Event{Kind: ir.KUsage, Usage: usage})
		stop := "stop"
		if calls > 0 {
			stop = "tool"
		}
		send(ir.Event{Kind: ir.KStop, Stop: stop})
	}
	for {
		f, err := ReadConnectFrame(br)
		if err != nil {
			if ctx.Err() == nil {
				if errors.Is(err, io.EOF) && calls > 0 {
					settle()
					return
				}
				fail(502, "the reply broke off: "+err.Error())
			}
			return
		}
		if f.end {
			if status, msg := Failure(200, f.Data); status/100 != 2 {
				fail(status, msg)
			} else if said == 0 && calls == 0 {
				fail(502, "an empty reply")
			} else {
				settle()
			}
			return
		}
		for _, m := range PBFields(f.Data) {
			switch m.Num {
			case 1: // interaction_update
				for _, u := range PBFields(m.Data) {
					uf := PBFields(u.Data)
					switch u.Num {
					case 1: // text
						if t := PBStr(uf, 1); t != "" {
							said += len(t)
							if !send(ir.Event{Kind: ir.KText, Text: t}) {
								return
							}
						}
					case 4: // thinking
						if t := PBStr(uf, 1); t != "" {
							said += len(t)
							if !send(ir.Event{Kind: ir.KThink, Text: t}) {
								return
							}
						}
					case 14: // turn ended, with what it used
						usage, ended = cursorUsage(uf), true
						if calls == 0 {
							finish()
							return
						}
					case 27: // how many tool calls the step makes, sent before or after them
						if listed = int(PBNum(uf, 1)); stepDone() {
							settle()
							return
						}
					}
				}
			case 2: // exec_server_message: the server asks the client to run something
				called := false
				if !st.exec(m.Data, tools, func(id, name string, args []byte) bool {
					called = true
					calls++
					said += len(args)
					return send(ir.Event{Kind: ir.KToolStart, ID: id, Name: name}) && send(ir.Event{Kind: ir.KToolArgs, Text: string(args)})
				}) {
					return
				}
				if !called && !asksContext(m.Data) {
					answered++
				}
				if stepDone() { // every call made: the caller runs them
					settle()
					return
				}
			case 4: // kv_server_message: a blob wanted, or one to keep
				kv := PBFields(m.Data)
				id := PBNum(kv, 1)
				for _, k := range kv {
					switch k.Num {
					case 2:
						res := PB{}
						if b, ok := st.Blobs[PBStr(PBFields(k.Data), 1)]; ok {
							res = res.Bytes(1, b)
						} else {
							res = res.Bytes(2, PB{}.Str(1, "blob not found"))
						}
						st.Send(PB{}.Bytes(3, PB{}.Varint(1, id).Bytes(2, res)))
					case 3: // the server's own record of the turn, not needed
						st.Send(PB{}.Bytes(3, PB{}.Varint(1, id).Bytes(3, nil)))
					}
				}
			}
		}
	}
}

// exec answers what the server asks the client to run: a call of the
// caller's tools goes to call, the list of them is given, and anything
// else is refused. It is false once the caller has gone.
func (st *Stream) exec(msg []byte, tools []backend.Tool, call func(id, name string, args []byte) bool) bool {
	es := PBFields(msg)
	id := PBNum(es, 1)
	execID := PBStr(es, 15)
	answer := func(num int, result PB) {
		st.Send(PB{}.Bytes(2, PB{}.Varint(1, id).Str(15, execID).Bytes(num, result)))
		st.closeExec(id)
	}
	for _, e := range es {
		switch e.Num {
		case 11: // mcp_args: a call of the caller's tools
			a := PBFields(e.Data)
			args := map[string]any{}
			for _, kv := range a {
				if kv.Num != 2 {
					continue
				}
				ef := PBFields(kv.Data)
				var v any
				for _, x := range ef {
					if x.Num == 2 {
						v = PBAny(x.Data)
					}
				}
				args[PBStr(ef, 1)] = v
			}
			js, _ := json.Marshal(args)
			name := PBStr(a, 5)
			if name == "" {
				name = strings.TrimPrefix(PBStr(a, 1), "magpie-")
			}
			// an OpenAI model's id is its call's and its item's, a line apart,
			// which no caller would take as an id: the line goes as __
			callID := strings.ReplaceAll(PBStr(a, 3), "\n", "__")
			if callID == "" {
				callID = "call_" + backend.RandomToken()[:24]
			}
			return call(callID, name, js)
		case 36: // mcp_state_exec_args: the tools there are
			srv := PB{}.Str(1, "magpie").Str(2, "magpie").Str(7, "connected")
			for _, t := range tools {
				srv = srv.Bytes(5, ToolDef(t))
			}
			answer(36, PB{}.Bytes(1, PB{}.Bytes(1, srv)))
			return true
		case 10: // request_context_args
			env := PB{}.Str(1, runtime.GOOS).Str(2, os.TempDir()).Str(10, "UTC")
			answer(10, PB{}.Bytes(1, PB{}.Bytes(1, PB{}.Bytes(4, env))))
			return true
		}
	}
	// a shell, a file read or an edit of Cursor's own: never run
	st.Send(PB{}.Bytes(5, PB{}.Bytes(2, PB{}.Varint(1, id).Str(2, "not available"))))
	st.closeExec(id)
	return true
}

// asksContext is whether an exec is Cursor asking for the
// environment (request_context_args), which is not a call of the step.
func asksContext(msg []byte) bool {
	for _, e := range PBFields(msg) {
		if e.Num == 10 {
			return true
		}
	}
	return false
}

// PBStr and PBNum are a field of a message read, "" or 0 when it has none.
func PBStr(fs []PBField, num int) string {
	for _, f := range fs {
		if f.Num == num {
			return string(f.Data)
		}
	}
	return ""
}

func PBNum(fs []PBField, num int) uint64 {
	for _, f := range fs {
		if f.Num == num {
			return f.Value
		}
	}
	return 0
}
