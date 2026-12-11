package websearch

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"strings"

	"github.com/yetone/magpie/internal/provider"
)

// CodexModel is the "model" a ChatGPT account searches with when it
// searches by the backend's search: "<provider>/@search" in Settings'
// Searcher. No model id starts with "@".
const CodexModel = "@search"

// CodexBudget is the max_output_tokens Codex sends with a search: the
// truncation budget of its models' tool output (10,000 tokens). The backend
// answered the same whatever it was (1,000 to 10,000 tried).
const CodexBudget = 10000

// CodexSearches is whether p searches by the ChatGPT backend's search: a
// ChatGPT account (Codex's sign-in).
func CodexSearches(p provider.Provider) bool {
	return p.Account != nil && p.Account.Agent == "codex"
}

// webAccessKey holds the client's web search mode, as Codex sends it in
// external_web_access: false for "cached", true for "live", an object for
// "indexed".
type webAccessKey struct{}

// WithAccess is ctx whose searches are made in the mode v says, as the
// client sent it; none sent leaves ctx as it is.
func WithAccess(ctx context.Context, v json.RawMessage) context.Context {
	if len(bytes.TrimSpace(v)) == 0 || string(bytes.TrimSpace(v)) == "null" {
		return ctx
	}
	return context.WithValue(ctx, webAccessKey{}, v)
}

// Access is the external_web_access a search with ctx is sent with: the
// client's (#5018: Codex's web_search = "cached" was dropped, and every
// search went live), else true, a live search, as Codex's "live" sends.
func Access(ctx context.Context) json.RawMessage {
	if v, ok := ctx.Value(webAccessKey{}).(json.RawMessage); ok {
		return v
	}
	return json.RawMessage("true")
}

// CodexReply is the ChatGPT backend's SearchResponse: output is what
// Codex shows the model, results the pages it names.
type CodexReply struct {
	Output  *string `json:"output"`
	Results []struct {
		RefID   string `json:"ref_id"`
		Title   string `json:"title"`
		URL     string `json:"url"`
		Snippet string `json:"snippet"`
	} `json:"results"`
}

// CodexRule is the line between the pages of a search's output.
var CodexRule = "\n" + strings.Repeat("-", 80) + "\n"

// CodexBlocks are a search's output cut at its rules. A rule doesn't
// always start a line: a real image search (2026-11-15) put every rule
// straight after its page's last word ("…beauty.----…----\n"), and a page
// search after some, so cutting only at "\n"+rule read twelve images as
// one. A rule is 80 dashes ending a line with no dash before them, so a
// longer line of dashes in a page's text is no rule.
func CodexBlocks(output string) []string {
	dashes := strings.Repeat("-", 80) + "\n"
	var blocks []string
	from, at := 0, 0
	for {
		i := strings.Index(output[at:], dashes)
		if i < 0 {
			break
		}
		i += at
		at = i + len(dashes)
		if i > 0 && output[i-1] == '-' {
			continue
		}
		blocks = append(blocks, output[from:i])
		from = at
	}
	return append(blocks, output[from:])
}

// CodexPages are the pages a search's output names, in its order: each
// is "Title (URL)", then a line opening with its citation mark (the
// private-use "\ue200cite\ue202turn0search0\ue201") and "[wordlim: N]",
// then what the page says, and a rule of 80 dashes before the next. The
// results name each page's title and address by its ref_id, which the
// mark carries.
func CodexPages(output string, out CodexReply, n int) []Page {
	type result struct{ title, url, snippet string }
	byRef := map[string]result{}
	for _, x := range out.Results {
		if x.RefID != "" && x.URL != "" {
			byRef[x.RefID] = result{x.Title, x.URL, x.Snippet}
		}
	}
	var pages []Page
	for _, block := range CodexBlocks(output) {
		head, rest, _ := strings.Cut(strings.TrimSpace(block), "\n")
		title, link := head, ""
		if i := strings.LastIndex(head, " ("); i >= 0 && strings.HasSuffix(head, ")") {
			title, link = head[:i], head[i+2:len(head)-1]
		}
		ref := ""
		if i := strings.Index(rest, "\ue202"); i >= 0 {
			if j := strings.Index(rest[i:], "\ue201"); j >= 0 {
				ref = rest[i+len("\ue202") : i+j]
				rest = rest[i+j+len("\ue201"):]
			}
		}
		rest = strings.TrimSpace(rest)
		if strings.HasPrefix(rest, "[wordlim:") {
			if _, after, ok := strings.Cut(rest, "]"); ok {
				rest = after
			}
		}
		text := imageSaid(rest)
		if r, ok := byRef[ref]; ok {
			title, link = cmp.Or(strings.TrimSpace(r.title), title), r.url
			if strings.TrimSpace(text) == "" {
				text = r.snippet
			}
		}
		if !strings.HasPrefix(link, "http://") && !strings.HasPrefix(link, "https://") {
			continue
		}
		title = Plain(title)
		if title == "" {
			title = link
		}
		pages = append(pages, Page{Title: title, URL: link, Text: Clip(Plain(strings.Map(dropPrivateUse, text)), PageText)})
		if len(pages) == n {
			break
		}
	}
	return pages
}

// dropPrivateUse leaves out the private-use characters OpenAI marks
// citations with.
func dropPrivateUse(r rune) rune {
	if r >= 0xe000 && r <= 0xf8ff {
		return -1
	}
	return r
}

// imageSaid sets an image result's text out: the backend gives it as
// "Image URL: <url># <caption>" with no break between the two.
func imageSaid(text string) string {
	t := strings.TrimSpace(text)
	u, ok := strings.CutPrefix(t, "Image URL:")
	if !ok {
		return text
	}
	img, caption, _ := strings.Cut(strings.TrimSpace(u), "# ")
	return strings.TrimSpace("Image: " + strings.TrimSpace(img) + "\n" + strings.TrimSpace(caption))
}
