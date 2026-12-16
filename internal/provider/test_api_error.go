package provider

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider/workbuddy"
)

// BlockedHint is what a vendor's edge firewall blocking magpie's address
// means, in plain words: Alibaba Cloud's (ESA, in front of zcode.z.ai)
// answers a 405 HTML page, "Sorry, your request has been blocked due to
// unusual activity", linking errors.aliyun.com. Nothing in the request is
// at fault and magpie changes nothing about it: the address is.
const BlockedHint = "the provider's network firewall blocked requests from this IP; wait a while, or switch to another network or proxy"

// edgeBlocked matches such a block page, whoever's firewall served it:
// Alibaba Cloud's, and Cloudflare's — its WAF's "Sorry, you have been
// blocked" (titled "Attention Required! | Cloudflare"), its "Access denied
// | … used Cloudflare to restrict access" page, and the plain-text
// "error code: 1020" (and the other access-denied codes, 1005 to 1012) it
// answers a client that takes no HTML.
var edgeBlocked = lazyre.New(`(?i)request has been blocked|errors\.aliyun\.com|you have been blocked|used cloudflare to restrict access|error code: 10(0[5-9]|1[0-2]|20)\b`)

// EdgeBlocked says whether an error body is a firewall's block page rather
// than the vendor's API answering, or one already put in plain words.
func EdgeBlocked(b []byte) bool {
	return edgeBlocked.Match(b) || bytes.Contains(b, []byte(BlockedHint))
}

// restrictedHinted says an error body is one a plugin already put in
// magpie's words as an account its vendor restricted: ZCode's Start Plan
// 3012 (ZCodeRestrictedHint) keeps ZCode's own "request has been blocked
// due to unusual activity" in front of the hint, which edgeBlocked reads
// as a firewall's page. Told as that, the hint was cut, the agent was told
// to change networks, and the gateway rested the account as any failure,
// never as restricted: the 405 windy_66454 met (Discord, 10-31) read
// "405 Method Not Allowed — " BlockedHint, the same words ZCode's 3012
// and Alibaba Cloud's page were both told in.
func restrictedHinted(b []byte) bool {
	return bytes.Contains(b, []byte(workbuddy.ZCodeRestrictedHint)) || bytes.Contains(b, []byte(workbuddy.RestrictedHint))
}

// APIError pulls the human message out of an error body when there is one.
// A firewall's block page is put in plain words (BlockedHint); Google's
// "verify your account" refusal also says what to do about it, with the
// link it gave.
func APIError(b []byte, fallback string) string {
	if edgeBlocked.Match(b) && !restrictedHinted(b) {
		if said, ok := WebPage(b); ok && fallback != "" {
			return fallback + ": " + said + " — " + BlockedHint
		}
		if fallback == "" {
			return BlockedHint
		}
		return fallback + " — " + BlockedHint
	}
	if link, ok := Verification(b); ok {
		return VerifyMessage(apiError(b, fallback), link)
	}
	if cmdGoNoAPI.Match(b) {
		return apiError(b, fallback) + " — " + CommandCodeGoHint
	}
	if harnessOnly.Match(b) && !bytes.Contains(b, []byte(HarnessOnlyHint)) {
		return apiError(b, fallback) + " — " + HarnessOnlyHint
	}
	return apiError(b, fallback)
}

// VendorWords is what a vendor's error body says in its own words, as
// APIError reads them but with none of magpie's hints after them: the
// error's message (with its type and code when the message is only a
// status line), or the body itself cut short. "" for a body that says
// nothing (empty), for the caller to say so.
func VendorWords(b []byte) string {
	return strings.TrimPrefix(apiError(b, ""), ": ")
}

// cmdGoNoAPI is Command Code's Provider API refusing a Go plan's key:
// "Your Go plan doesn't include API access. Upgrade to Provider or higher
// …" (#969). Go's key is only taken where Command Code's CLI asks, which
// the Command Code plugin does; an API-key provider (the "commandcode"
// preset) never can.
var cmdGoNoAPI = lazyre.New(`(?i)\bGo plan doesn.t include API access`)

// CommandCodeGoHint says where a Go plan's key works.
const CommandCodeGoHint = "a Go plan's key works in magpie through the Command Code plugin (Plugins › Command Code, then sign in with the key), which asks Command Code as its CLI does; a Command Code API-key provider can't use it"

// verifyWords is a refusal asking for the account to be verified, put in
// words rather than as VALIDATION_REQUIRED — or already by VerifyMessage.
var verifyWords = lazyre.New(`(?i)verify your account|account verification required|` + verifyAdvice)

// verifyLink is the link in a message VerifyMessage put in words.
var verifyLink = lazyre.New(verifyAdvice + `: open (https://[^\s"\\]+) in a browser`)

// Verification says whether an error body is Google's refusal of an account
// it wants verified first — Cloud Code Assist's 403 whose details say
// VALIDATION_REQUIRED (#152) — and the https link to verify it at, when the
// body has one. The link is taken as Gemini CLI takes it
// (classifyValidationRequiredError): the google.rpc.Help detail's link
// first, past a "Learn more" one, then the ErrorInfo's validation_link,
// then its validation_url.
func Verification(b []byte) (link string, ok bool) {
	var v struct {
		Error struct {
			Details []struct {
				Reason   string         `json:"reason"`
				Metadata map[string]any `json:"metadata"`
				Links    []struct {
					Description string `json:"description"`
					URL         string `json:"url"`
				} `json:"links"` // google.rpc.Help
			} `json:"details"`
		} `json:"error"`
	}
	parsed := json.Unmarshal(b, &v) == nil
	if parsed {
		help, meta := "", ""
		said := func(m map[string]any, k string) string { s, _ := m[k].(string); return s }
		for _, d := range v.Error.Details {
			if d.Reason == "VALIDATION_REQUIRED" {
				ok = true
				meta = cmp.Or(meta, said(d.Metadata, "validation_link"), said(d.Metadata, "validation_url"), said(d.Metadata, "validationUrl"))
			}
			for _, l := range d.Links {
				if !learnMore(l.Description, l.URL) {
					help = cmp.Or(help, l.URL)
				}
			}
		}
		if ok {
			link = cmp.Or(help, meta)
		}
	}
	if !ok && !verifyWords.Match(b) {
		return "", false
	}
	if link == "" {
		// said already, by VerifyMessage: in the body's words, which a
		// JSON error body holds escaped (& as \u0026, cut at the \ when
		// read raw)
		words := b
		if parsed {
			words = []byte(apiError(b, ""))
		}
		if m := verifyLink.FindSubmatch(words); m != nil {
			link = string(m[1])
		} else if m := verifyLink.FindSubmatch(b); m != nil {
			link = string(m[1])
		}
	}
	if u, err := url.Parse(link); err != nil || u.Scheme != "https" || u.Host == "" {
		link = ""
	}
	return link, true
}

// learnMore is a google.rpc.Help link to Google's help on verifying, which
// Gemini CLI tells from the link to verify at by its words or its host.
func learnMore(desc, link string) bool {
	if strings.EqualFold(strings.TrimSpace(desc), "learn more") {
		return true
	}
	u, err := url.Parse(link)
	return err == nil && u.Hostname() == "support.google.com"
}

// verifyAdvice marks a message VerifyMessage has already added to.
const verifyAdvice = "this Google account needs to be verified"

// VerifyMessage is a verification refusal as the agent and the app show it:
// the vendor's words, then what to do.
func VerifyMessage(said, link string) string {
	said = strings.TrimSpace(said)
	if strings.Contains(said, verifyAdvice) {
		return said
	}
	if link != "" {
		return said + " — " + verifyAdvice + ": open " + link + " in a browser signed in to it, verify it, then try again"
	}
	return said + " — " + verifyAdvice + ": open the Antigravity app (or Gemini CLI) signed in to it and do what it asks, then try again"
}

// ErrorType is the kind of error a vendor's body names — the error's type
// (rate_limit_error, usage_limit_reached), else its code — or "" when it
// names none: what to set beside the status when a request failed.
func ErrorType(b []byte) string {
	var v struct {
		Error json.RawMessage `json:"error"`
		Type  string          `json:"type"`
		Code  json.RawMessage `json:"code"`
	}
	if json.Unmarshal(b, &v) != nil {
		return ""
	}
	name := func(raw json.RawMessage) string {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return strings.TrimSpace(s)
		}
		var n json.Number
		if json.Unmarshal(raw, &n) == nil {
			return n.String()
		}
		return ""
	}
	var e struct {
		Type string          `json:"type"`
		Code json.RawMessage `json:"code"`
	}
	if json.Unmarshal(v.Error, &e) == nil {
		if e.Type != "" {
			return e.Type
		}
		if c := name(e.Code); c != "" {
			return c
		}
	}
	if c := name(v.Code); c != "" {
		return c
	}
	if v.Type != "" && v.Type != "error" {
		return v.Type
	}
	return ""
}

func apiError(b []byte, fallback string) string {
	var v struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Msg     string          `json:"msg"`    // Tencent's (WorkBuddy): {code, msg}
		Detail  json.RawMessage `json:"detail"` // FastAPI's (TypeSafe)
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"` // Cloudflare's
	}
	if json.Unmarshal(b, &v) == nil {
		if len(v.Detail) > 0 {
			v.Error = v.Detail
		}
		if len(v.Errors) > 0 && v.Errors[0].Message != "" {
			return v.Errors[0].Message
		}
		var e struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    any    `json:"code"`
			Param   string `json:"param"`
		}
		if json.Unmarshal(v.Error, &e) == nil && e.Message != "" {
			return withErrorFields(e.Message, e.Type, e.Code, e.Param)
		}
		var s string
		if json.Unmarshal(v.Error, &s) == nil && s != "" {
			return s
		}
		if m := cmp.Or(v.Message, v.Msg); m != "" {
			return m
		}
	}
	// a web page in place of the API's answer is said for what it is, and
	// an HTTP error with an empty body as refused with no details (a bare
	// "403 Forbidden" told the user nothing of a relay's firewall,
	// maralica on Discord); an empty stream event is no such refusal
	if said, ok := WebPage(b); ok {
		if fallback == "" {
			return said
		}
		return fallback + ": " + said
	}
	if len(bytes.TrimSpace(b)) == 0 {
		if statusLine(fallback) {
			return fallback + ": " + NoDetails
		}
		return fallback
	}
	// a body in no shape known is shown as it is, cut short, so what the
	// vendor said isn't lost; other markup (an XML error, a page's
	// fragment) by its words, its tags taken out
	s := strings.Join(strings.Fields(QuotedReply(b)), " ")
	if strings.HasPrefix(s, "<") {
		if s = MarkupText(b); s == "" {
			return fallback
		}
	}
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return fallback + ": " + s
}

// NoDetails is what an error with an empty body is said as: the upstream
// refused and gave no reason, which an API seldom does and a firewall or
// proxy in front of it often does.
const NoDetails = "refused with no details (an empty reply, often from a firewall or proxy in front of the API rather than the API itself)"

// pageStart is how a web page begins, or a fragment of one that a proxy
// serves as its error.
var pageStart = lazyre.New(`(?i)^<(!doctype\s+html|html[\s>]|head[\s>]|body[\s>]|title[\s>]|meta[\s>])`)

// pageTitle is a web page's title.
var pageTitle = lazyre.New(`(?is)<title[^>]*>(.*?)</title>`)

// PageTitle is a web page's title as plain words, cut to 120 runes: no
// markup, entities read, whitespace folded. "" when there is none.
func PageTitle(b []byte) string {
	m := pageTitle.FindSubmatch(b)
	if m == nil {
		return ""
	}
	t := strings.Join(strings.Fields(html.UnescapeString(tagRe.ReplaceAllString(string(m[1]), " "))), " ")
	if r := []rune(t); len(r) > 120 {
		t = string(r[:120]) + "…"
	}
	return t
}

// tagRe is a markup tag, taken out of a title that holds one.
var tagRe = lazyre.New(`<[^>]*>`)

// withErrorFields is a vendor's message with the error's own type, code
// and param after it when the message is only an HTTP status's text
// ("Bad Request"), which says nothing of what the vendor refused; any
// other message says it already.
func withErrorFields(msg, typ string, code any, param string) string {
	if !statusLine(strings.TrimSpace(msg)) {
		return msg
	}
	var f []string
	c := ""
	if code != nil {
		c = fmt.Sprint(code)
	}
	for _, x := range []string{typ, c, param} {
		if x != "" && !slices.Contains(f, x) {
			f = append(f, x)
		}
	}
	if len(f) == 0 {
		return msg
	}
	return msg + " (" + strings.Join(f, ", ") + ")"
}

// statusLine says a fallback is an HTTP error's status ("403 Forbidden",
// or its text alone, "Forbidden"), what an error body was answered with,
// not a stream event's or another reader's words.
func statusLine(s string) bool {
	if len(s) >= 3 && s[0] >= '1' && s[0] <= '5' && s[1] >= '0' && s[1] <= '9' && s[2] >= '0' && s[2] <= '9' && (len(s) == 3 || s[3] == ' ') {
		return true
	}
	for c := 400; c < 600; c++ {
		if t := http.StatusText(c); t != "" && t == s {
			return true
		}
	}
	return false
}

// Unsaid describes an HTTP error's body that holds no message of its
// own: an empty one (NoDetails), or a web page (WebPage). ok is false for
// any other body, whose message is the vendor's to give.
func Unsaid(b []byte) (string, bool) {
	if len(bytes.TrimSpace(b)) == 0 {
		return NoDetails, true
	}
	return WebPage(b)
}

// WebPage describes a web page served in place of the API's answer — a
// firewall's, a CDN's, a relay's own — by its title. ok is false for a
// body that isn't one.
func WebPage(b []byte) (string, bool) {
	t := bytes.TrimLeft(bytes.TrimSpace(b), "\ufeff")
	if !pageStart.Match(t) {
		return "", false
	}
	if title := PageTitle(t); title != "" {
		return "a web page, not an API reply: “" + title + "”", true
	}
	// one with no title by its words, which may say why (a relay's "only
	// … clients are allowed"), cut as a title is
	if said := MarkupText(t); said != "" {
		if r := []rune(said); len(r) > 120 {
			said = string(r[:120]) + "…"
		}
		return "a web page, not an API reply: “" + said + "”", true
	}
	return "a web page, not an API reply", true
}

// unshown is markup whose words aren't a reader's: a script, a style
// sheet, a comment, an XML declaration.
var unshown = lazyre.New(`(?is)<script[^>]*>.*?</script\s*>|<style[^>]*>.*?</style\s*>|<!--.*?-->|<\?.*?\?>|<!doctype[^>]*>`)

// MarkupText is the words markup holds, as plain words: scripts, styles
// and comments out, then every tag, entities read, whitespace folded, cut
// to 300 runes. "" when it holds none.
func MarkupText(b []byte) string {
	s := unshown.ReplaceAllString(string(b), " ")
	s = strings.Join(strings.Fields(html.UnescapeString(tagRe.ReplaceAllString(s, " "))), " ")
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}
