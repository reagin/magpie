package gateway

// What a request's prompt is made of: the agent's system prompt, its tool
// definitions, the skills it lists, the instruction files it read in
// (CLAUDE.md, AGENTS.md), the files its tools read, its tools' other output, and the
// conversation, each as the tokens it takes of the model's context window.
// Read from the body the agent sent, as it sent it: the parsed Request has
// the system blocks run together, and Codex's additional_tools lifted out.
//
// The sizes are estimated as the body is read, then scaled to the prompt
// the vendor counted once it answers (calibrate). The Prompt keeps only
// names — the instruction files' and read files' paths, the tools' names,
// "turn 3" — never the prompt's text, and it is what goes in the routing
// history on disk. An item's text is read again from the body only when
// the context window card asks for it (PromptText), from the last few
// requests' bodies the trace holds in memory (keepBody).

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

// The kinds of a prompt's parts, in the order they are shown.
const (
	PartSystem  = "system"  // the agent's own prompt: system, developer and harness messages
	PartTools   = "tools"   // tool definitions
	PartSkills  = "skills"  // the skills the agent lists for the model to load
	PartMemory  = "memory"  // instruction files, reminders
	PartFiles   = "files"   // files and images the tools read in
	PartResults = "results" // the tools' other output
	PartChat    = "chat"    // what the user and the model said, the model's calls
	// PartUpstream is what the vendor counted beyond the agent's request:
	// added on its way, by the provider or its plugin (an agy-cli
	// plugin's agy puts its own system prompt and tools before the
	// agent's) or by magpie. It has no items and no text: the body the
	// card reads is the agent's (addedUpstream).
	PartUpstream = "upstream"
)

// partOrder is the parts of the request the agent sent; PartUpstream,
// shown last, isn't one of them.
var partOrder = []string{PartSystem, PartTools, PartSkills, PartMemory, PartFiles, PartResults, PartChat}

// Prompt is a request's prompt, part by part.
type Prompt struct {
	Window int `json:"window,omitempty"` // the context window of the model that answered, when known
	// Tokens: the prompt, as the vendor counted it when Counted, the parts
	// scaled to it; estimated from the body before that
	Tokens  int  `json:"tokens"`
	Counted bool `json:"counted,omitempty"`
	// Held: the request named a previous response, whose turns the vendor
	// holds; they are in Tokens once counted, as the conversation
	Held  bool         `json:"held,omitempty"`
	Turns int          `json:"turns,omitempty"` // the user's turns in it
	Parts []PromptPart `json:"parts"`
	// sent is what the body's bytes were made of (sentSizes), for the
	// ledger row's Record.UpParts; never written to the routing history
	sent sentSizes
	// est is the estimate read from the body, before it was anchored or
	// counted (anchored); in memory only, 0 for a prompt read back from
	// the history
	est int
}

// sentSizes is a body's bytes by what they were, as the builder read the
// pieces it already had in hand: the agent's own prompt and its
// instructions (system, skills, memory), the tools' definitions, the
// images and documents sent inline, and all it read (the rest is the
// conversation, and the JSON around it). Counting them is a length added
// per piece, no second read of the body (#upload).
type sentSizes struct{ system, tools, images, all int }

// size is how many bytes a piece took in the body: its raw JSON, its
// text, an image's source, a sealed piece's size.
func (pc *PromptPiece) size() int { return len(pc.raw) + len(pc.img) + len(pc.Text) + pc.Size }

// PromptPart is one kind of what a prompt holds.
type PromptPart struct {
	Kind   string       `json:"kind"`
	Tokens int          `json:"tokens"`
	Items  []PromptItem `json:"items,omitempty"` // largest first, promptItems at most
}

// PromptItem is one thing in a part: a tool, an MCP server's tools, an
// instruction file, a file read, a turn.
type PromptItem struct {
	Name   string `json:"name"`
	Tag    string `json:"tag,omitempty"` // what it is: mcp, user, project, skills, reminder, image, read, shell, turn…
	N      int    `json:"n,omitempty"`   // how many it gathers: an MCP server's tools, a tool's results
	Tokens int    `json:"tokens"`
}

// promptItems is how many items a part keeps; the rest are summed in one.
const promptItems = 24

// tokensOf estimates the tokens of a text: about four characters a token
// for ASCII, a token a character for the rest (CJK, mostly).
func tokensOf(s string) int {
	ascii, other := 0, 0
	i, n := 0, len(s)
	for i+8 <= n {
		w := uint64(s[i]) | uint64(s[i+1])<<8 | uint64(s[i+2])<<16 | uint64(s[i+3])<<24 |
			uint64(s[i+4])<<32 | uint64(s[i+5])<<40 | uint64(s[i+6])<<48 | uint64(s[i+7])<<56
		if w&0x8080808080808080 != 0 {
			break
		}
		ascii += 8
		i += 8
	}
	for i < n {
		if s[i] < utf8.RuneSelf {
			ascii++
			i++
			continue
		}
		_, sz := utf8.DecodeRuneInString(s[i:])
		other++
		i += sz
	}
	return (ascii+3)/4 + other
}

func promptHex4(b []byte) rune {
	if len(b) < 6 || b[0] != '\\' || b[1] != 'u' {
		return -1
	}
	var r rune
	for _, c := range b[2:6] {
		r <<= 4
		switch {
		case '0' <= c && c <= '9':
			r |= rune(c - '0')
		case 'a' <= c && c <= 'f':
			r |= rune(c - 'a' + 10)
		case 'A' <= c && c <= 'F':
			r |= rune(c - 'A' + 10)
		default:
			return -1
		}
	}
	return r
}

// tokensAndLenJSONString returns tokensOf(decoded) and len(decoded) for a valid
// JSON string token raw (with quotes) without allocating the unquoted string.
func tokensAndLenJSONString(raw []byte) (tokens, byteLen int, ok bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return 0, 0, false
	}
	s := raw[1 : len(raw)-1]
	if fastjson.PlainASCII(s) {
		return (len(s) + 3) / 4, len(s), true
	}
	ascii, other := 0, 0
	for r := 0; r < len(s); {
		for r+8 <= len(s) {
			w := uint64(s[r]) | uint64(s[r+1])<<8 | uint64(s[r+2])<<16 | uint64(s[r+3])<<24 |
				uint64(s[r+4])<<32 | uint64(s[r+5])<<40 | uint64(s[r+6])<<48 | uint64(s[r+7])<<56
			if fastjson.StopsPlainASCII(w) {
				break
			}
			ascii += 8
			byteLen += 8
			r += 8
		}
		if r >= len(s) {
			break
		}
		c := s[r]
		if c < utf8.RuneSelf && c >= ' ' && c != '\\' && c != '"' {
			ascii++
			byteLen++
			r++
			continue
		}
		if c == '\\' {
			r++
			if r >= len(s) {
				return 0, 0, false
			}
			switch s[r] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				ascii++
				byteLen++
				r++
			case 'u':
				rr := promptHex4(s[r-1:])
				if rr < 0 {
					return 0, 0, false
				}
				r += 5
				if utf16.IsSurrogate(rr) {
					if dec := utf16.DecodeRune(rr, promptHex4(s[r:])); dec != unicode.ReplacementChar {
						r += 6
						other++
						byteLen += utf8.RuneLen(dec)
						break
					}
					rr = unicode.ReplacementChar
				}
				if rr < utf8.RuneSelf {
					ascii++
					byteLen++
				} else {
					other++
					byteLen += utf8.RuneLen(rr)
				}
			default:
				return 0, 0, false
			}
			continue
		}
		if c == '"' || c < ' ' {
			return 0, 0, false
		}
		rr, sz := utf8.DecodeRune(s[r:])
		other++
		if rr == utf8.RuneError && sz == 1 {
			byteLen += 3
		} else {
			byteLen += sz
		}
		r += sz
	}
	return (ascii+3)/4 + other, byteLen, true
}

func rawTokens(b json.RawMessage) int { return (len(b) + 3) / 4 }

// imageTokens is what an image is taken to cost: about what Anthropic
// counts for a 1092×1092 one.
const imageTokens = 1600

// promptBuilder reads a body through fastjson.DecodeView: what it keeps of
// the body, a piece's raw JSON, lives only as long as the builder, which
// the body outlives (promptOf's request; promptPieces' kept body, its
// pieces read out before PromptText returns). Each item's content and
// output copied out was 0.8 of the 14.9 MB a 680 KB Codex request
// allocated (#3383).
type itemKeyPair struct {
	tag, name string
}

type promptBuilder struct {
	parts map[string]map[itemKeyPair]*PromptItem
	turn  int
	held  bool
	calls map[string]toolCall // call id → what was called, for its result
	// keep: each item's text is kept too, in pieces, by part and item
	// (itemKey), for PromptText; off when only the sizes are read
	keep   bool
	pieces map[string][]PromptPiece
	// sent: the pieces' bytes by what they were (sentSizes); again off
	// while one tool result is shared among the files it read (result),
	// so its bytes count once
	sent  sentSizes
	again bool
	// from and model: the protocol the request speaks and the model it
	// names, whose vendor's rule an inline image is counted by
	// (imageTokensOf)
	from  provider.Protocol
	model string
}

// image is what an inline image of src takes, at detail when the request
// named one.
func (b *promptBuilder) image(detail string, src []byte) int {
	return imageTokensOf(b.from, b.model, detail, src)
}

// PromptPiece is a stretch of an item's text as the request sent it: a
// message, a tool's definition, a call and its input, what a tool
// answered. Sealed reasoning is only named, with its size; an image is
// its picture when the request carried it inline (Src).
type PromptPiece struct {
	// Role: system, user, assistant, thinking, call, result, tool, image,
	// sealed; "" for text that is the item itself (an instruction file)
	Role string `json:"role,omitempty"`
	Name string `json:"name,omitempty"` // the tool called or defined
	Text string `json:"text,omitempty"`
	Size int    `json:"size,omitempty"` // a sealed piece's bytes
	// Src: an image's picture as a data: URL, when the request sent it
	// inline as a PNG, JPEG, GIF or WebP; a linked image stays a name
	Src string `json:"src,omitempty"`
	raw []byte // JSON (or a custom tool's text), Text once read out
	img []byte // an image's source as the request sent it, Src once read out
}

func txt(role, s string) PromptPiece { return PromptPiece{Role: role, Text: s} }

func rawPiece(role, name string, raw []byte) PromptPiece {
	return PromptPiece{Role: role, Name: name, raw: raw}
}

// imgPiece is an image, its source (an Anthropic source, an image_url,
// Gemini's inlineData) kept to be read out as its picture.
func imgPiece(src []byte) PromptPiece { return PromptPiece{Role: "image", img: src} }

func sealedPiece(n int) PromptPiece { return PromptPiece{Role: "sealed", Size: n} }

// itemKey is an item's key in its part: its tag and name.
func itemKey(tag, name string) string { return tag + "\x00" + name }

type toolCall struct {
	name  string
	files []string // the files it reads, when it reads files
}

func newPromptBuilder() *promptBuilder {
	return &promptBuilder{parts: map[string]map[itemKeyPair]*PromptItem{}, calls: map[string]toolCall{}}
}

func (b *promptBuilder) add(kind, name, tag string, tokens int, pc PromptPiece) {
	if tokens <= 0 {
		return
	}
	m := b.parts[kind]
	if m == nil {
		m = map[itemKeyPair]*PromptItem{}
		b.parts[kind] = m
	}
	pk := itemKeyPair{tag: tag, name: name}
	it := m[pk]
	if it == nil {
		cn, ct := strings.Clone(name), strings.Clone(tag)
		it = &PromptItem{Name: cn, Tag: ct}
		m[itemKeyPair{tag: ct, name: cn}] = it
	}
	it.N++
	it.Tokens += tokens
	if !b.again {
		n := pc.size()
		b.sent.all += n
		switch {
		case tag == "image":
			b.sent.images += n
		case kind == PartSystem || kind == PartSkills || kind == PartMemory:
			b.sent.system += n
		case kind == PartTools:
			b.sent.tools += n
		}
	}
	if b.keep {
		k := kind + "\x00" + itemKey(tag, name)
		b.pieces[k] = append(b.pieces[k], pc)
	}
}

// chat adds to the conversation's current turn.
func (b *promptBuilder) chat(tokens int, pc PromptPiece) {
	if b.turn == 0 {
		b.turn = 1
	}
	b.add(PartChat, strconv.Itoa(b.turn), "turn", tokens, pc)
}

func (b *promptBuilder) newTurn() { b.turn++ }

func (b *promptBuilder) prompt() *Prompt {
	p := &Prompt{Held: b.held, Turns: b.turn, Parts: []PromptPart{}, sent: b.sent}
	for _, kind := range partOrder {
		m := b.parts[kind]
		if len(m) == 0 {
			continue
		}
		part := PromptPart{Kind: kind}
		items := make([]PromptItem, 0, len(m))
		for _, it := range m {
			part.Tokens += it.Tokens
			c := *it
			if c.Tag != "mcp" && c.Tag != "namespace" && c.Tag != "result" {
				c.N = 0 // a count only where it says something
			}
			if c.N == 1 {
				c.N = 0
			}
			items = append(items, c)
		}
		if kind == PartChat {
			slices.SortFunc(items, func(a, b PromptItem) int {
				x, _ := strconv.Atoi(a.Name)
				y, _ := strconv.Atoi(b.Name)
				return x - y
			})
			// the turns keep the latest ones, oldest first
			if len(items) > promptItems {
				rest := PromptItem{Name: "earlier", Tag: "turns", N: len(items) - promptItems + 1}
				for _, it := range items[:len(items)-promptItems+1] {
					rest.Tokens += it.Tokens
				}
				items = append([]PromptItem{rest}, items[len(items)-promptItems+1:]...)
			}
		} else {
			slices.SortFunc(items, func(a, b PromptItem) int {
				if a.Tokens != b.Tokens {
					return b.Tokens - a.Tokens
				}
				return strings.Compare(a.Name, b.Name)
			})
			if len(items) > promptItems {
				rest := PromptItem{Name: "other", Tag: "more", N: len(items) - promptItems + 1}
				for _, it := range items[promptItems-1:] {
					rest.Tokens += it.Tokens
				}
				items = append(items[:promptItems-1:promptItems-1], rest)
			}
		}
		part.Items = items
		p.Tokens += part.Tokens
		p.Parts = append(p.Parts, part)
	}
	p.est = p.Tokens
	return p
}

// skillsApart reads a prompt kept when the skills were memory: they are
// their own part, before it.
func (p *Prompt) skillsApart() {
	if p == nil {
		return
	}
	for i, x := range p.Parts {
		if x.Kind != PartMemory {
			continue
		}
		skills := PromptPart{Kind: PartSkills}
		kept := x.Items[:0:0]
		for _, it := range x.Items {
			if it.Tag == "skills" {
				skills.Tokens += it.Tokens
				skills.Items = append(skills.Items, it)
			} else {
				kept = append(kept, it)
			}
		}
		if skills.Tokens == 0 {
			return
		}
		x.Tokens -= skills.Tokens
		x.Items = kept
		parts := append(append(p.Parts[:i:i], skills), x)
		if x.Tokens <= 0 {
			parts = parts[:i+1]
		}
		p.Parts = append(parts, p.Parts[i+1:]...)
		return
	}
}

// promptOf reads what a request's prompt holds; nil when the body isn't
// one it can read.
func promptOf(from provider.Protocol, body []byte) (p *Prompt) {
	defer func() {
		if recover() != nil {
			p = nil
		}
	}()
	b := newPromptBuilder()
	var ok bool
	switch from {
	case provider.Anthropic:
		ok = b.anthropic(body)
	case provider.Responses:
		ok = b.responses(body)
	case provider.Chat:
		ok = b.chatCompletions(body)
	case provider.Gemini:
		ok = b.gemini(body)
	}
	if !ok {
		return nil
	}
	return b.prompt()
}

// calibrate scales the parts to the prompt the vendor counted, and notes
// the window of the model that answered.
func (p *Prompt) calibrate(counted, window int) {
	if p == nil {
		return
	}
	if window > 0 {
		p.Window = window
	}
	if counted <= 0 || p.Counted {
		return
	}
	if p.addedUpstream(counted) || p.scale(counted) {
		p.Counted = true
	}
}

// A count at least upstreamRatio times the estimate, and upstreamMin
// tokens over it, is more than the agent sent: the rest was added on the
// way (PartUpstream). The estimate is chars/4 (tokensOf); real tokenizers
// count the same text at 0.74x to 1.28x of it (o200k, Gemma 3, DeepSeek
// V3, Qwen3 and the legacy Claude tokenizer over eleven agents' requests
// in testdata, and Chinese prose), and Claude's newer tokenizer
// counts up to 1.35x what the one before did: 1.73x at most. 2x is past
// that, and the 1024 tokens past a vendor's own few hundred per request
// (Anthropic's tool-use system prompt is 346), so a small request with
// tools isn't one. supermc5657 on Discord: Pi's 1.5K prompt through the
// agy-cli plugin was counted 11.3K, and spread over Pi's parts its
// 651-token prompt showed as 5K.
const (
	upstreamRatio = 2.0
	upstreamMin   = 1024
)

// addedUpstream keeps the parts at their size and puts what counted has
// over them in a part of its own, when that is more than the estimate
// can be off by (upstreamRatio); false, and p as it was, when it isn't,
// or when p names a previous response the vendor holds (Held: the rest
// is those turns), or already has the part (anchored brought it along:
// the counted prompt is scaled as a whole).
func (p *Prompt) addedUpstream(counted int) bool {
	if p.Held || p.Tokens <= 0 || p.Upstream() > 0 {
		return false
	}
	if float64(counted) < upstreamRatio*float64(p.Tokens) || counted-p.Tokens < upstreamMin {
		return false
	}
	p.Parts = append(p.Parts, PromptPart{Kind: PartUpstream, Tokens: counted - p.Tokens})
	p.Tokens = counted
	return true
}

// Upstream is the tokens added on the request's way (PartUpstream).
func (p *Prompt) Upstream() int {
	if p == nil {
		return 0
	}
	for _, x := range p.Parts {
		if x.Kind == PartUpstream {
			return x.Tokens
		}
	}
	return 0
}

// Sent is the prompt less what was added on its way: the agent's request,
// as the parts' sizes have it. The card's text scales its items to it.
func (p *Prompt) Sent() int {
	if p == nil {
		return 0
	}
	return p.Tokens - p.Upstream()
}

// scale scales the parts to counted tokens, the largest taking what rounding
// leaves so they add up; false when there is no estimate to scale.
func (p *Prompt) scale(counted int) bool {
	est := p.Tokens
	if est <= 0 {
		return false
	}
	scale := float64(counted) / float64(est)
	sum := 0
	for i := range p.Parts {
		part := &p.Parts[i]
		part.Tokens = int(float64(part.Tokens)*scale + 0.5)
		for j := range part.Items {
			part.Items[j].Tokens = int(float64(part.Items[j].Tokens)*scale + 0.5)
		}
		sum += part.Tokens
	}
	// what rounding left goes to the largest part, so they add up
	if n := len(p.Parts); n > 0 && sum != counted {
		big := 0
		for i := range p.Parts {
			if p.Parts[i].Tokens > p.Parts[big].Tokens {
				big = i
			}
		}
		p.Parts[big].Tokens += counted - sum
	}
	p.Tokens = counted
	return true
}

// calibrated is the prompt scaled to what the vendor counted, as a copy:
// the trace hands out the one it holds to readers outside its lock.
func (p *Prompt) calibrated(counted, window int) *Prompt {
	if p == nil {
		return nil
	}
	c := p.copied()
	c.calibrate(counted, window)
	return c
}

// copied is p with parts and items of its own.
func (p *Prompt) copied() *Prompt {
	c := *p
	c.Parts = make([]PromptPart, len(p.Parts))
	for i, part := range p.Parts {
		part.Items = append([]PromptItem(nil), part.Items...)
		c.Parts[i] = part
	}
	return &c
}

// anchored is p, the prompt of r as read from its body, put on the prompt
// the vendor counted for an earlier request of r's conversation: what was
// counted for that one, and the estimate of what r adds to it. The two
// estimates read the same history alike, so what the estimate gets wrong
// about it (a sealed item, a tool's output, an image) is taken back with
// the count, and only what is new is estimated (tangcuyu on Discord:
// Alma's chat on auto/gpt-6.2-astra was 294K live, past its 272K window,
// though the vendor had counted 164K for the request before).
//
// The earlier request is the one of the same agent, session (or, without
// one, conversation) and model, answered and counted, whose estimate is
// the largest not past r's: the step before it, not a title or memory
// call that went between them in the same session. p as it is when there
// is none, or when p names a previous response the vendor holds (Held).
// Called under the trace's lock: routes is the trace's.
func anchored(routes []*Route, r *Route, p *Prompt) *Prompt {
	if p == nil || r == nil || p.Held || p.est <= 0 {
		return p
	}
	if r.Session == "" && r.Conv == "" {
		return p
	}
	var at *Prompt
	for _, q := range routes {
		if q == r || !q.Done || q.Agent != r.Agent || q.Model != r.Model || q.Session != r.Session {
			continue
		}
		if r.Session == "" && q.Conv != r.Conv {
			continue
		}
		qp := q.Prompt
		if qp == nil || !qp.Counted || qp.Held || qp.est <= 0 || qp.est > p.est {
			continue
		}
		if at == nil || qp.est >= at.est {
			at = qp
		}
	}
	if at == nil {
		return p
	}
	// what was added on the earlier request's way is added on this one's
	// too: the agent's parts go on from that request's, and the part
	// added comes along as it was counted (a session through the
	// agy-cli plugin keeps its agy prompt apart as the conversation
	// grows past twice it)
	c := p.copied()
	up := at.Upstream()
	c.scale(at.Tokens - up + p.est - at.est)
	if up > 0 {
		c.Parts = append(c.Parts, PromptPart{Kind: PartUpstream, Tokens: up})
		c.Tokens += up
	}
	return c
}

// promptCounted is the prompt the vendor counted for the try that
// answered: the last billable one's input, read from its cache or not.
func promptCounted(us []RouteUsage) int {
	if len(us) == 0 {
		return 0
	}
	u := us[len(us)-1]
	return u.Input + u.CacheRead + u.CacheWrite
}

// livePrompt is p as a route still answering shows it: in the window of
// the model its try went to, read as the try went out (packinggoods on
// Discord: a request in flight on a remote magpie's claude-opus-5-5 said
// the model's window isn't known, its window set only once it was done).
// p itself is left as it is, for the route's end to scale and give the
// window of the model that answered.
func livePrompt(p *Prompt, window int) *Prompt {
	if p == nil || window <= 0 || p.Window == window {
		return p
	}
	c := *p
	c.Window = window
	return &c
}

// inspectPrompt reads the request's prompt beside it, putting the estimate
// (anchored to its conversation's last count) in the trace as soon as it
// is read; wait returns it, for the route's
// end to scale to what was counted. masked is the body as the agent sent
// it, masked with masking on, before a try's own changes for its
// provider; kept a while for the card's text (PromptText). plain when it
// went unmasked, so is masked only when the card asks.
func (s *Server) inspectPrompt(tr *Route, from provider.Protocol, body, masked []byte, plain bool) (wait func() *Prompt) {
	ch := make(chan *Prompt, 1)
	go func() {
		p := promptOf(from, body)
		if p != nil {
			s.trace.keepBody(tr.ID, from, masked, plain)
			s.trace.update(tr, func(t *Route) {
				// under the trace's lock, as update calls it
				p = anchored(s.trace.routes, t, p)
				if t.Prompt == nil {
					t.Prompt = livePrompt(p, t.window)
				}
			})
		}
		ch <- p
	}()
	var p *Prompt
	got := false
	return func() *Prompt {
		if !got {
			p, got = <-ch, true
		}
		return p
	}
}

// convOf is the conversation of a request that names no session: a digest
// of its first user turn, the same from one request of it to the next.
// Dim's is the first words its user typed (dimConv), read off plain, the
// body as the agent wrote it: a value masked in body has a placeholder
// of its own on each request, where the session's file has the words.
func convOf(h http.Header, agent string, plain, body []byte) string {
	return convOfBy(h, agent, plain, func() string { return conversationID(h, body) })
}

// convOfBy is convOf with conv the request's conversationID.
func convOfBy(h http.Header, agent string, plain []byte, conv func() string) string {
	if sessionOf(h) != "" {
		return ""
	}
	if c := dimConv(agent, plain); c != "" {
		return c
	}
	return conv()
}
