package websearch

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/gateway/ir"
	"github.com/yetone/magpie/internal/platform/lazyre"
)

// What the search APIs answer: each vendor's results and errors read as
// pages, and the pages of several mixed.

// PageText is the most of a page's text a hit carries.
const PageText = 1500

// Page is one page a search API found.
type Page struct {
	Title, URL, Text string
	Age              string // how old the search said it is, "" when it didn't
}

// Mix takes the search APIs' pages in turn, in the APIs' order:
// each one's first, then each one's second. A page an earlier one gave is
// left out (by pageKey), and there are at most most of them.
func Mix(found [][]Page, most int) []Page {
	var out []Page
	seen := map[string]bool{}
	for rank := 0; len(out) < most; rank++ {
		more := false
		for _, pages := range found {
			if rank >= len(pages) {
				continue
			}
			more = true
			if k := pageKey(pages[rank].URL); !seen[k] && len(out) < most {
				seen[k] = true
				out = append(out, pages[rank])
			}
		}
		if !more {
			break
		}
	}
	return out
}

// pageKey is a page's address as two search APIs may write it apart: host
// in lower case, http and https alike, without its fragment or a closing
// slash.
func pageKey(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return strings.TrimSpace(raw)
	}
	u.Scheme, u.Host, u.Fragment, u.RawFragment = "https", strings.ToLower(u.Host), "", ""
	u.Path, u.RawPath = strings.TrimSuffix(u.Path, "/"), ""
	return u.String()
}

// Refused is a search API's refusal of the key it was asked with,
// by its status: 401/403 turned away, 402/432/433 out of credit (Tavily's
// plan and pay-as-you-go limits), 429 rate limited.
type Refused struct {
	Status     int
	Msg        string
	RetryAfter string // its Retry-After, "" when it said none
}

func (e Refused) Error() string { return e.Msg }

// KeyRefusal is whether an answer's status is about the key it was asked
// with (Refused).
func KeyRefusal(status int) bool {
	switch status {
	case 401, 402, 403, 429, 432, 433:
		return true
	}
	return false
}

// PagesSaid is what the pages a search found say, as its model is given
// it, and the pages as the client hears of them.
func PagesSaid(pages []Page) (string, []ir.Hit) {
	var b strings.Builder
	var hits []ir.Hit
	for i, p := range pages {
		fmt.Fprintf(&b, "%d. %s — %s\n", i+1, p.Title, p.URL)
		if p.Text != "" {
			b.WriteString(p.Text + "\n")
		}
		b.WriteString("\n")
		hits = append(hits, ir.Hit{Title: p.Title, URL: p.URL, PageAge: p.Age, Cited: p.Text})
	}
	return strings.TrimSpace(b.String()), hits
}

// ReadAnswer reads the pages out of a search API's reply.
func ReadAnswer(vendor string, b []byte) ([]Page, error) {
	switch vendor {
	case "you":
		return readYouSearch(b)
	case "volcengine":
		return readVolcSearch(b)
	case "wsa":
		return readWSASearch(b)
	case "contextdev":
		return readContextDevSearch(b)
	}
	type result struct {
		Title         string `json:"title"`
		URL           string `json:"url"`
		Content       string `json:"content"`
		Description   string `json:"description"`
		Text          string `json:"text"`
		Markdown      string `json:"markdown"`
		Summary       string `json:"summary"`       // deepseek: its longer text for a model
		Snippet       string `json:"snippet"`       // deepseek: its short one; tinyfish's only text
		Date          string `json:"date"`          // deepseek: RFC 3339, or null; tinyfish: news and some web pages; jina: age or date
		PublishedTime string `json:"publishedTime"` // jina: when the page says it was published
	}
	var out struct {
		Results []result `json:"results"` // tavily, exa, searxng, deepseek, ollama, tinyfish
		Web     struct {
			Results []result `json:"results"`
		} `json:"web"` // brave
		Data json.RawMessage `json:"data"` // firecrawl: {web: […]}, or […] on its v1; jina: […]
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	rs := out.Results
	switch vendor {
	case "brave":
		rs = out.Web.Results
	case "firecrawl":
		var v2 struct {
			Web []result `json:"web"`
		}
		if json.Unmarshal(out.Data, &v2) != nil || v2.Web == nil {
			json.Unmarshal(out.Data, &rs)
		} else {
			rs = v2.Web
		}
	case "jina":
		if len(out.Data) > 0 && string(out.Data) != "null" {
			if err := json.Unmarshal(out.Data, &rs); err != nil {
				return nil, err
			}
		}
	}
	var pages []Page
	for _, r := range rs {
		if r.URL == "" {
			continue
		}
		text := r.Content
		for _, t := range []string{r.Summary, r.Text, r.Description, r.Markdown, r.Snippet} {
			if text == "" {
				text = t
			}
		}
		title := Plain(r.Title)
		if title == "" {
			title = r.URL
		}
		age := r.Date
		if age == "" {
			age = r.PublishedTime
		}
		pages = append(pages, Page{Title: title, URL: r.URL, Text: Clip(Plain(text), PageText), Age: age})
	}
	return pages, nil
}

// DeepSeekQueryMax is the most characters DeepSeek's Search API takes in a
// query; a longer one is turned away with 400.
const DeepSeekQueryMax = 128

// VolcQueryMax is the most characters Doubao Search takes in a query.
const VolcQueryMax = 100

// ContextDevQueryMax is the most characters Context.dev's Web Search takes
// in a query; a longer one is turned away with 400.
const ContextDevQueryMax = 500

// readContextDevSearch reads Context.dev's Web Search reply: results[] of
// url, title and description (its snippet, "" when it has none), each with
// a markdown and a highlights object that are empty unless asked for.
func readContextDevSearch(b []byte) ([]Page, error) {
	var out struct {
		Results []struct {
			URL         string `json:"url"`
			Title       string `json:"title"`
			Description string `json:"description"`
		} `json:"results"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	var pages []Page
	for _, r := range out.Results {
		if r.URL == "" {
			continue
		}
		title := Plain(r.Title)
		if title == "" {
			title = r.URL
		}
		pages = append(pages, Page{Title: title, URL: r.URL, Text: Clip(Plain(r.Description), PageText)})
	}
	return pages, nil
}

// ContextDevMessage is what a Context.dev error says: its message, or the
// list of issues a request it turned away has in its place, each as
// "path: message". Its 401 NOT_FOUND for a key it doesn't know can say only
// that an endpoint wasn't found (docs.context.dev/optimization/
// troubleshooting), so with a key that one says the key is wrong; with
// none, NOT_FOUND is a refusal its message explains (docs.context.dev/
// keyless). "" when the body has no message.
func ContextDevMessage(b []byte, status int, keyed bool) string {
	var e struct {
		Code    string          `json:"error_code"`
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal(b, &e) != nil || len(e.Message) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(e.Message, &s) == nil {
		switch {
		case !keyed || status != http.StatusUnauthorized:
		case e.Code == "NOT_FOUND":
			return "the API key is wrong or was removed (" + s + ")"
		case e.Code == "DISABLED":
			return "the API key is turned off (" + s + ")"
		}
		return s
	}
	var issues []struct {
		Path    []any  `json:"path"`
		Message string `json:"message"`
	}
	if json.Unmarshal(e.Message, &issues) != nil {
		return ""
	}
	var said []string
	for _, i := range issues {
		var path []string
		for _, p := range i.Path {
			path = append(path, fmt.Sprint(p))
		}
		if len(path) > 0 {
			said = append(said, strings.Join(path, ".")+": "+i.Message)
		} else if i.Message != "" {
			said = append(said, i.Message)
		}
	}
	return strings.Join(said, "; ")
}

// VolcError is the status a Doubao Search reply stands for, and its
// error's words: its ResponseMetadata.Error, read by its code, as a key
// turned away (403), out of credit (402) or rate limited (429), or as
// the status it came with; a reply with no error is its own status.
func VolcError(b []byte, status int) (int, string) {
	var out struct {
		ResponseMetadata struct {
			Error *struct {
				CodeN   int
				Code    string
				Message string
			}
		}
	}
	if json.Unmarshal(b, &out) != nil || out.ResponseMetadata.Error == nil {
		return status, ""
	}
	e := out.ResponseMetadata.Error
	code := e.CodeN
	if code == 0 {
		code, _ = strconv.Atoi(e.Code)
	}
	msg := strings.TrimSpace(fmt.Sprintf("%d %s", code, e.Message))
	switch code {
	case 10401, 10403, 10409:
		// a key it doesn't know, a service not opened for it, a plan's
		// key that can't search the web this way
		return 403, msg
	case 10406, 10408, 10410, 10412:
		// the free searches spent and none paid for, no plan, a plan
		// spent
		return 402, msg
	case 700429:
		return 429, msg
	}
	if status < 300 {
		status = 502
	}
	return status, msg
}

// readVolcSearch reads Doubao Search's reply: its pages under
// Result.WebResults, each with a Summary (what its docs give a model:
// the page's text about the query) and a short Snippet.
func readVolcSearch(b []byte) ([]Page, error) {
	type hit struct {
		Title, Url, Summary, Snippet, PublishTime string
	}
	var out struct {
		Result *struct {
			WebResults []hit
		}
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out.Result == nil {
		return nil, errors.New("no Result in it")
	}
	var pages []Page
	for _, h := range out.Result.WebResults {
		if h.Url == "" {
			continue
		}
		text := h.Summary
		if strings.TrimSpace(text) == "" {
			text = h.Snippet
		}
		title := Plain(h.Title)
		if title == "" {
			title = h.Url
		}
		age := h.PublishTime
		if strings.HasPrefix(age, "1970-01-01") {
			// its time for a page it has none for
			age = ""
		}
		pages = append(pages, Page{Title: title, URL: h.Url, Text: Clip(Plain(text), PageText), Age: age})
	}
	return pages, nil
}

// WSACount is the Cnt Yuanbao Search is asked for to find n pages: the
// fewest of the 10/20/30/40/50 it takes that covers n.
func WSACount(n int) int { return min(max((n+9)/10*10, 10), 50) }

// WSAError is the status a Yuanbao Search (Tencent Cloud) reply
// stands for, and its error's words. Tencent Cloud answers 200 whenever
// the request was handled (cloud.tencent.com/document/api/1806/121818),
// its error in Response.Error {Code, Message}, so the code decides: one
// about the key or the service not opened for it is a key turned away
// (403), one about an account in arrears (ResourceUnavailable, "请检查账号
// 是否欠费") or a spent quota out of credit (402), a frequency limit
// rate limited (429). Any other code is a plain error.
func WSAError(b []byte, status int) (int, string) {
	var out struct {
		Response struct {
			Error *struct{ Code, Message string }
		}
	}
	if json.Unmarshal(b, &out) != nil || out.Response.Error == nil || out.Response.Error.Code == "" {
		return status, ""
	}
	e := out.Response.Error
	msg := strings.TrimSpace(e.Code + " " + e.Message)
	code, _, _ := strings.Cut(e.Code, ".")
	switch code {
	case "AuthFailure", "UnauthorizedOperation", "ResourceNotFound":
		// a key it doesn't take ("请检查服务密钥 API KEY 是否正确"), or
		// the service not opened ("用户资源未开通")
		return 403, msg
	case "ResourceUnavailable", "LimitExceeded", "ResourceInsufficient":
		return 402, msg
	case "RequestLimitExceeded":
		return 429, msg
	}
	if status < 300 {
		status = 502
	}
	return status, msg
}

// readWSASearch reads Yuanbao Search's reply: Response.Pages, each page
// a JSON object in a string, with its title, url, date, passage (its
// standard summary, in every edition) and content (a summary for the
// query, not in its 极速版).
func readWSASearch(b []byte) ([]Page, error) {
	var out struct {
		Response *struct {
			Pages []string
		}
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out.Response == nil || out.Response.Pages == nil {
		return nil, errors.New("no Response.Pages in it")
	}
	var pages []Page
	for _, s := range out.Response.Pages {
		var h struct {
			Title, URL, Date, Passage, Content string
		}
		if json.Unmarshal([]byte(s), &h) != nil || h.URL == "" {
			continue
		}
		text := h.Passage
		if strings.TrimSpace(Plain(text)) == "" || Plain(text) == Plain(h.Title) {
			// a passage that is only its title says less than its content
			if c := Plain(h.Content); c != "" {
				text = h.Content
			}
		}
		title := Plain(h.Title)
		if title == "" {
			title = h.URL
		}
		pages = append(pages, Page{Title: title, URL: h.URL, Text: Clip(Plain(text), PageText), Age: h.Date})
	}
	return pages, nil
}

// FirstRunes is s cut to at most n characters, with nothing added.
func FirstRunes(s string, n int) string {
	i := 0
	for at := range s {
		if i == n {
			return s[:at]
		}
		i++
	}
	return s
}

// readYouSearch reads You.com's reply, free or keyed alike: its pages
// under results.web, then results.news, each with a description and the
// snippets that matched.
func readYouSearch(b []byte) ([]Page, error) {
	type hit struct {
		Title       string   `json:"title"`
		URL         string   `json:"url"`
		Description string   `json:"description"`
		Snippets    []string `json:"snippets"`
		PageAge     string   `json:"page_age"`
	}
	var out struct {
		Results *struct {
			Web  []hit `json:"web"`
			News []hit `json:"news"`
		} `json:"results"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out.Results == nil {
		return nil, errors.New("no results in it")
	}
	var pages []Page
	for _, h := range append(out.Results.Web, out.Results.News...) {
		if h.URL == "" {
			continue
		}
		text := strings.Join(h.Snippets, " ")
		if text == "" {
			text = h.Description
		}
		title := Plain(h.Title)
		if title == "" {
			title = h.URL
		}
		pages = append(pages, Page{Title: title, URL: h.URL, Text: Clip(Plain(text), PageText), Age: h.PageAge})
	}
	return pages, nil
}

var searchTags = lazyre.New(`<[^>]*>`)

// Plain is a search API's text without the tags it marks matches with
// (Brave's <strong>), on one line.
func Plain(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(searchTags.ReplaceAllString(s, ""))), " ")
}

// Clip cuts s to at most n bytes, at a rune.
func Clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
