package websearch

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/usage/budget"
)

// FetchCardMark is in the id of every web_fetch card magpie makes.
const FetchCardMark = "srvtoolu_magpiefetch_"

// FetchCardChars is how much of the page's text the card carries: enough
// to show what was read, never the page.
const FetchCardChars = 500

// FetchErrorCode is the error_code of Anthropic's web_fetch nearest to a
// failed fetch: a URL web_fetch doesn't take, the gateway key's limit, or
// a page that couldn't be read.
func FetchErrorCode(asked string, err error) string {
	var refused *budget.Refusal
	if errors.As(err, &refused) {
		return "unavailable"
	}
	u, perr := url.Parse(strings.TrimSpace(asked))
	if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "invalid_tool_input"
	}
	return "url_not_accessible"
}

// FetchCardHit is the page a web_fetch answer (fetchPart's) tells of: the
// URL it was read from, its title, and the start of its text.
func FetchCardHit(asked, got string) ir.Hit {
	h := ir.Hit{URL: strings.TrimSpace(asked)}
	head, text, _ := strings.Cut(got, "\n\n")
	for line := range strings.SplitSeq(head, "\n") {
		switch {
		case strings.HasPrefix(line, "URL: "):
			h.URL = strings.TrimPrefix(line, "URL: ")
		case strings.HasPrefix(line, "Title: "):
			h.Title = strings.TrimPrefix(line, "Title: ")
		}
	}
	// the note of where the rest starts is web_fetch's to the model
	if i := strings.LastIndex(text, "\n\n["); i >= 0 && strings.HasSuffix(text, " to read on]") {
		text = text[:i]
	}
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > FetchCardChars {
		text = strings.TrimSpace(string(r[:FetchCardChars])) + "…"
	}
	h.Cited = text
	return h
}

// FetchResultBlock is the web_fetch_tool_result block of a web_fetch card:
// the page read, or the error_code of a fetch that failed.
func FetchResultBlock(id string, hits []ir.Hit, code string) map[string]any {
	if code != "" || len(hits) == 0 {
		return map[string]any{"type": "web_fetch_tool_result", "tool_use_id": id,
			"content": map[string]any{"type": "web_fetch_tool_result_error", "error_code": cmp.Or(code, "unavailable")}}
	}
	h := hits[0]
	doc := map[string]any{"type": "document",
		"source": map[string]any{"type": "text", "media_type": "text/plain", "data": h.Cited}}
	if h.Title != "" {
		doc["title"] = h.Title
	}
	return map[string]any{"type": "web_fetch_tool_result", "tool_use_id": id,
		"content": map[string]any{"type": "web_fetch_result", "url": h.URL, "content": doc,
			"retrieved_at": time.Now().UTC().Format(time.RFC3339)}}
}

// SrvToolPrefix begins the id of every server tool call, Anthropic's and
// the cards magpie shows.
const SrvToolPrefix = "srvtoolu_"

// OwnCardID says id is one magpie minted for a card it showed an
// Anthropic client: a web_fetch card's (FetchCardMark), or a web_search
// card's, srvtoolu_ and newID's 24 lowercase hex digits (anthropic.go's
// KSearch). Anthropic's own srvtoolu_ ids are base62 ("srvtoolu_01…"),
// so a real web_search or web_fetch of Anthropic's goes on as it came.
func OwnCardID(id string) bool {
	if strings.HasPrefix(id, FetchCardMark) {
		return true
	}
	hex, ok := strings.CutPrefix(id, SrvToolPrefix)
	if !ok || len(hex) != 24 {
		return false
	}
	for _, c := range []byte(hex) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

type SrvBlock struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	ToolUseID string `json:"tool_use_id"`
}

// DropSrvBlocks removes blocks selected by drop from an Anthropic Messages
// body's messages array, dropping any message left empty. Fast-exits byte for
// byte when body contains no srvtoolu_ prefix or no block matches, leaving
// untouched messages and every other top-level field byte for byte as sent.
func DropSrvBlocks(body []byte, drop func(SrvBlock) bool) []byte {
	if !fastjson.BodyHas(body, SrvToolPrefix) {
		return body
	}
	var msgs []json.RawMessage
	raw, found, ok := fastjson.TopMember(body, "messages")
	if !ok || !found || fastjson.DecodeView(raw, &msgs) != nil {
		return body
	}
	out := make([]json.RawMessage, 0, len(msgs))
	changed := false
	for _, m := range msgs {
		var msg struct {
			Content json.RawMessage `json:"content"`
		}
		var content []json.RawMessage
		if !fastjson.BodyHas(m, SrvToolPrefix) || fastjson.DecodeView(m, &msg) != nil || fastjson.DecodeView(msg.Content, &content) != nil {
			out = append(out, m)
			continue
		}
		var kept []json.RawMessage
		for _, b := range content {
			var bl SrvBlock
			if fastjson.DecodeView(b, &bl) == nil && drop(bl) {
				continue
			}
			kept = append(kept, b)
		}
		if len(kept) == len(content) {
			out = append(out, m)
			continue
		}
		changed = true
		if len(kept) == 0 {
			continue
		}
		encKept, err := fastjson.MarshalPlain(kept)
		if err != nil {
			return body
		}
		out = append(out, fastjson.WithTopValue(m, "content", encKept))
	}
	if !changed {
		return body
	}
	arr, err := fastjson.MarshalPlain(out)
	if err != nil {
		return body
	}
	return fastjson.WithTopValue(body, "messages", arr)
}
