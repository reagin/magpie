package gateway

import (
	"bytes"
	"cmp"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/failwords"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/gateway/replyread"
	"github.com/yetone/magpie/internal/provider"
)

// errorReply says whether a reply that came whole under a success status
// is only an error: OpenAI's or Gemini's {"error":{…}}, Anthropic's
// {"type":"error","error":{…}}, a Responses object whose error is set —
// with no reply beside it. msg is what it says (provider.APIError), and
// status what it stands for (replyread.StreamStatus), as the same error
// said in a stream is read: a relay that answers OpenAI's TPM limit as a
// 200 fails as its 429 would, asked again in a moment, not as a reply
// that went through (monater on Discord).
func errorReply(body []byte) (status int, msg string, ok bool) {
	b := bytes.TrimSpace(body)
	if len(b) == 0 || b[0] != '{' {
		return 0, "", false
	}
	var v struct {
		Error      json.RawMessage `json:"error"`
		Choices    []any           `json:"choices"`
		Content    []any           `json:"content"`
		Candidates []any           `json:"candidates"`
		Output     []any           `json:"output"`
		Status     string          `json:"status"`
	}
	if json.Unmarshal(b, &v) != nil || !fastjson.Carries(v.Error) || len(v.Choices)+len(v.Content)+len(v.Candidates) > 0 ||
		len(v.Output) > 0 && v.Status != "failed" {
		return 0, "", false
	}
	var e struct {
		Message any `json:"message"`
		Type    any `json:"type"`
		Code    any `json:"code"`
		Status  any `json:"status"`
	}
	var said string
	if json.Unmarshal(v.Error, &said) == nil {
		if strings.TrimSpace(said) == "" {
			return 0, "", false
		}
	} else if json.Unmarshal(v.Error, &e) != nil || e.Message == nil && e.Type == nil && e.Code == nil && e.Status == nil {
		return 0, "", false
	}
	if said := namedStatusOf(v.Error); said != 0 {
		// the error names its own status (#4855)
		return said, provider.APIError(b, "the upstream reported an error"), true
	}
	return replyread.StreamStatus(string(failwords.Of(b))), provider.APIError(b, "the upstream reported an error"), true
}

// namedStatus is the status an error carried under a 200 names for
// itself (#4855): its error object's own (namedStatusOf), or, as words
// alone (a reply's error text), the status they name (textStatus). 0
// when it names none.
func namedStatus(body []byte) int {
	var v struct {
		Error json.RawMessage `json:"error"`
	}
	if b := bytes.TrimSpace(body); len(b) > 0 && b[0] == '{' {
		if json.Unmarshal(b, &v) == nil && fastjson.Carries(v.Error) {
			return namedStatusOf(v.Error)
		}
		return 0
	}
	return textStatus(string(body))
}

// namedEventStatus is the status a well-formed stream error event names
// for itself (namedStatusOf), its response's error's first, else its own
// error's; 0 when it names none. Only carriedError read it, for an error
// in a shape its protocol's decoder can't read: an Anthropic event's
// {"type":"error","error":{"type":"permission_error","status":403,…}},
// as the agy-cli plugin ends a stream for an account Google suspended,
// was read by its words as a 502, so the account was not set aside as
// suspended and the request was sent to it again and again (plugins#1563:
// tries=10 in a minute, each a new agy session at Google).
func namedEventStatus(data string) int {
	var v struct {
		Error    json.RawMessage `json:"error"`
		Response struct {
			Error json.RawMessage `json:"error"`
		} `json:"response"`
	}
	if json.Unmarshal([]byte(data), &v) != nil {
		return 0
	}
	return cmp.Or(namedStatusOf(v.Response.Error), namedStatusOf(v.Error))
}

// namedStatusOf is the status an error object names for itself (#4855):
// a plugin that ends an OpenAI-compatible stream after its 200 can only
// say what went wrong in the frame, and the status it names there is the
// routing signal. A number 400–599 on a member of its own, status first,
// then code as Gemini's relays carry it (a string code is not a status);
// else the status its message names in words (textStatus). 0 when it
// names none, when its words say the request is too long (its overflow is
// read from the words, wherever it is said), and for magpie's own words,
// which a magpie relayed to says too (magpieSaid).
func namedStatusOf(errRaw []byte) int {
	if !fastjson.Carries(errRaw) {
		return 0
	}
	var e struct {
		Code    json.RawMessage `json:"code"`
		Status  json.RawMessage `json:"status"`
		Message json.RawMessage `json:"message"`
	}
	var msg string
	if json.Unmarshal(errRaw, &msg) != nil {
		if json.Unmarshal(errRaw, &e) != nil {
			return 0
		}
		json.Unmarshal(e.Message, &msg)
	}
	if magpieSaid(msg) || failwords.TooLong(http.StatusBadRequest, msg) {
		return 0
	}
	num := func(raw json.RawMessage) int {
		// a string code ("429", Zhipu's "1113") is the vendor's own
		// code, not a status: json.Number would take a quoted number
		var n json.Number
		if len(raw) == 0 || raw[0] < '0' || raw[0] > '9' || json.Unmarshal(raw, &n) != nil {
			return 0
		}
		if i, err := n.Int64(); err == nil && i >= 400 && i < 600 {
			return int(i)
		}
		return 0
	}
	for _, raw := range []json.RawMessage{e.Status, e.Code} {
		if n := num(raw); n != 0 {
			return n
		}
	}
	return textStatus(msg)
}

// textStatus is the status an error's words name (replyread.HTTPSaid), 0
// when they name none, or say the request is too long, or are magpie's
// own. Only a rate limit or a server's failure is read so: a 4xx a
// message quotes may be about anything it fetched, not the request.
func textStatus(msg string) int {
	if magpieSaid(msg) || failwords.TooLong(http.StatusBadRequest, msg) {
		return 0
	}
	m := replyread.HTTPSaid.FindStringSubmatch(msg)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// magpieSaid says an error is in magpie's own words, not an upstream's:
// its loop guard ending a reply, an empty reply, a reasoning loop asked
// again. Said by a magpie this one relays to (a LAN peer) too, they are
// no failure of the account that answered (#4855).
func magpieSaid(msg string) bool {
	return loopGuardMessage(msg) || strings.Contains(msg, replyread.Empty) || strings.Contains(msg, replyread.Relooped)
}
