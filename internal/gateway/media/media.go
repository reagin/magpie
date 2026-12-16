package media

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/yetone/magpie/internal/provider"
)

// FormValue is a multipart form's field as Ark takes it: the form's
// fields are all text, so "false", "42", `[{"type":"web_search"}]` and
// `{"id":"…"}` are read as the JSON they are, except a field Ark takes as
// text. A JSON body's values are its own and are never read again.
func FormValue(k string, v any, text []string) any {
	str, ok := v.(string)
	if !ok || slices.Contains(text, k) {
		return v
	}
	var typed any
	if json.Unmarshal([]byte(str), &typed) == nil {
		switch typed.(type) {
		case bool, float64, []any, map[string]any:
			return typed
		}
	}
	return v
}

// NameOnce is msg, the provider's words, with the provider's name before
// them, unless the words already begin with that exact "<name>:": a
// plugin or relay that names itself was told "Google AI Studio: Google
// AI Studio: …" (#8184, plugins#1750). msg may be the error object a
// stream's error event held, as it was said: its message is what is
// looked at then.
func NameOnce(p provider.Provider, msg string) string {
	words := msg
	if t := strings.TrimSpace(msg); strings.HasPrefix(t, "{") && gjson.Valid(t) {
		for _, k := range []string{"message", "error.message"} {
			if m := gjson.Get(t, k); m.Type == gjson.String {
				words = m.String()
				break
			}
		}
	}
	if strings.HasPrefix(words, p.Name+":") {
		return msg
	}
	return p.Name + ": " + msg
}

// Picture is an image sent along to draw from, or one drawn.
type Picture struct {
	Mime string
	Data []byte
	URL  string // an image the vendor keeps, when it gave no bytes
}

func (p Picture) DataURL() string {
	if p.URL != "" {
		return p.URL
	}
	return "data:" + p.Mime + ";base64," + base64.StdEncoding.EncodeToString(p.Data)
}

// AspectAmong is size as the nearest of the aspect ratios in ratios: a
// ratio given as one passes through, WIDTHxHEIGHT is matched to the closest.
func AspectAmong(size string, ratios []string) string {
	w, h, ok := strings.Cut(strings.ToLower(strings.TrimSpace(size)), "x")
	if !ok {
		if strings.Contains(size, ":") {
			return strings.TrimSpace(size)
		}
		return ""
	}
	x, err1 := strconv.ParseFloat(w, 64)
	y, err2 := strconv.ParseFloat(h, 64)
	if err1 != nil || err2 != nil || x <= 0 || y <= 0 {
		return ""
	}
	best, bestD := "", math.Inf(1)
	for _, r := range ratios {
		a, b, _ := strings.Cut(r, ":")
		ra, _ := strconv.ParseFloat(a, 64)
		rb, _ := strconv.ParseFloat(b, 64)
		if d := math.Abs(math.Log(x/y) - math.Log(ra/rb)); d < bestD {
			best, bestD = r, d
		}
	}
	return best
}

// Transport is what a media vendor's adapter asks of the server: a request
// to the vendor, signed as the provider's requests are, a picture a caller
// named by its URL, a file a vendor's answer named, the client a vendor's
// own configuration is read with,
// the wait a refusal asked for, and the status a failure is answered with. The adapters know the vendors; the
// server knows how to reach them.
type Transport interface {
	// Send asks the vendor at url and reads its answer; a failure's code
	// is the vendor's, with its own message. sign signs it as p's
	// requests are; extra are headers of the vendor's own.
	Send(ctx context.Context, p provider.Provider, method, url, contentType string, body []byte, sign bool, extra http.Header) ([]byte, int, error)
	// FetchPicture downloads an image a caller gave by URL, from public
	// addresses only.
	FetchPicture(ctx context.Context, url string) ([]byte, string, error)
	// Fetch downloads at most limit bytes of a file a vendor's answer named
	// by its URL, through p's proxy, from public addresses and p's own
	// hosts only.
	Fetch(ctx context.Context, p provider.Provider, url string, limit int64) ([]byte, error)
	// Client is the HTTP client a vendor's own configuration is read with.
	Client() *http.Client
	// WithWait is ctx noting in *wait the Retry-After of a vendor's
	// refusal, which the error it is wrapped in loses.
	WithWait(ctx context.Context, wait *time.Duration) context.Context
	// StatusOf is the status the gateway answers with for what a vendor
	// said of a failure: 429 for a limit, 402 for credit, else 502.
	StatusOf(said string) int
}

// Ask is one request in a vendor's own shape, for an API the gateway
// otherwise asks in OpenAI's (speech, transcriptions, embeddings):
// where it goes, the body, the API it is signed for, and how the vendor's
// whole answer is turned into what the client is given (bytes,
// Content-Type and the tokens it counted).
type Ask struct {
	URL   string
	Body  []byte
	Proto provider.Protocol
	// SentModel is the model used when the adapter sends a different ID.
	SentModel string
	// ContentType defaults to application/json.
	ContentType string
	// Answer is given the request's context, for an answer that is a URL
	// to fetch the audio from (DashScope's)
	Answer func(ctx context.Context, b []byte) (out []byte, ctype string, in, outTokens int, err error)
	// TranscriptionSeconds is set by Answer when the vendor reports an
	// audio duration, regardless of the client's response format.
	TranscriptionSeconds *float64
	// Sign, when set, signs the request in the vendor's own headers in
	// place of p.Sign (openspeech's X-Api-Key)
	Sign func(http.Header)
	// Exchange, when set, asks the vendor itself, through client, in place
	// of a POST of body: the answer's bytes for Answer, and its status
	// (openspeech's ASR socket)
	Exchange func(ctx context.Context, client *http.Client) ([]byte, int, error)
}
