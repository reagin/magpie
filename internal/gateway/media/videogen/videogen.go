package videogen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway/media"
	"github.com/yetone/magpie/internal/platform/lazyre"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// API is one vendor's videos API: all magpie needs to make a video
// there and pass it on. Each vendor's is one value in its own file
// (video_minimax.go, video_openrouter.go …), saying only what is its own:
// how the key or account a video starts on is chosen, the request that
// starts it, what its answer says, how a video is asked after and where
// its bytes are. videoAPIOf picks it once for a provider; videosCreate,
// videosGet and videosContent then do the rest alike, where each used to
// test every vendor in turn on each call.
type API struct {
	// name is the vendor's, as an error says it
	Name string
	// makes is whether the provider makes model's videos here
	Makes func(p provider.Provider, model string) bool
	// pick is how the key or account a video starts on is chosen;
	// keysIfListed picks by key only a model the key's list has (xAI's,
	// whose newer grok-imagine-video work before its list names them)
	Pick         keyPick
	KeysIfListed bool
	// arkFields: it takes the fields only Ark's tasks know (arkOnly)
	ArkFields bool
	// keyed: the video's id names that key or account, and the video is
	// asked after there, the vendor keeping it for the one that started it
	Keyed bool
	// ids is how the vendor's id for a video is kept in magpie's
	ids idScheme
	// passes: its answers are OpenAI's video objects already (another
	// magpie's, a relay's OpenAI-shaped /videos), passed on as they came,
	// magpie's id in place of the vendor's
	Passes bool
	// start is the request that starts model's video
	Start func(ctx context.Context, tr media.Transport, p provider.Provider, model string, f Filming) (Request, error)
	// run makes the video in place of start where the vendor answers only
	// once the video is made (Gemini Omni's): it asks in the background and
	// is the id the video is asked after by
	Run func(ctx context.Context, tr media.Transport, p provider.Provider, model string, f Filming) (string, error)
	// accept reads the answer to the start: a refusal the vendor gives as
	// a 200, or its id put where the request's field names it; nil takes
	// the answer as it came
	Accept func(p provider.Provider, model string, b []byte, code int, err error) ([]byte, int, error)
	// lacks is whether a key's answer, besides one any vendor gives for a
	// model the key doesn't serve, hands the video to the provider's next
	// key (#1657): a vendor's own words for it; nil when it has none
	Lacks func(code int, b []byte, err error) bool
	// status says how a video goes, for those not passed on as they came,
	// by the vendor's own id for it (vendorIDOf)
	Status func(ctx context.Context, tr media.Transport, p provider.Provider, vendorID string) (State, int, error)
	// content is where a finished video's bytes are, asked as the vendor's
	// own API is (signed); nil: the bytes its state holds, else the URL it
	// gives, fetched as any URL a vendor names is (vendorClient)
	Content func(p provider.Provider, vendorID string, st State) string
	// model is the model a video is said to be made with when neither its
	// state nor magpie remembers it
	Model string
	// models are the video models the provider makes here (Videomakers);
	// nil: those its own model list says (customVideomakersOf)
	Models func(p provider.Provider, avail func() []catalog.Model) []catalog.Model
}

// PlanModels are the video models p's preset names for its plan, with
// those the user said make videos (withMarkedVideos)
func PlanModels(p provider.Provider, _ func() []catalog.Model) []catalog.Model {
	return withMarkedVideos(p, p.PlanVideos())
}

// Request is the request that starts a video
type Request struct {
	At     string // where it is POSTed
	Body   []byte
	Field  string // the answer's field that names the video
	Header http.Header
}

// keyPick is how the key or account a video starts on is chosen
type keyPick int

const (
	// pickHeld: the provider as it comes, or a key the calling key may use
	// when it is held to some (#905); a provider of keys on plans of their
	// own, a key whose plan makes the model
	pickHeld keyPick = iota
	// pickKeys: the first key a chat for the model would go to, the next
	// while one doesn't serve it (onKeys, #1657)
	PickKeys
	// pickAccounts: the plan's accounts, as it draws (drawingAccounts)
	PickAccounts
)

// idScheme is how the vendor's id for a video goes in magpie's
type idScheme int

const (
	// idPlain: as it came (a task id of letters and digits)
	idPlain idScheme = iota
	// idBase64: in base64, for one that may hold dots (an OpenAI-shaped
	// API's, OpenRouter's "job.1")
	idBase64
	// idRemote: another magpie's, in base64 under its signer
	idRemote
)

// APIOf is the videos API p makes its videos at, nil when it
// makes none here. A provider makes them at one API: a vendor's own where
// magpie speaks it, else, set up with a base URL, at its OpenAI-shaped
// /videos (customVideomakers): a relay's, AIHubMix's. A WorkBuddy plan's
// is the gateway's own (videoAPIOf).
func APIOf(p provider.Provider) *API {
	var a API
	switch {
	case p.IsRemoteMagpie():
		a = remoteVideos
	case media.DrawsGrok(p):
		a = grokVideos
	case media.XAIHost(p):
		a = xaiVideos
	case media.ArkMedia(p) || p.Preset == "volcengine" && len(p.PlanVideos()) > 0:
		a = arkVideos
		if media.ArkMedia(p) {
			// an Ark key's video is a task of that key's account
			a.Pick, a.Keyed = PickKeys, true
		}
	case media.MiniMax.Key(p):
		a = minimaxVideos
	case FilmsDashScope(p):
		a = dashScopeVideos
	case filmsOpenRouter(p):
		a = openRouterVideos
	case p.IsVertex():
		if !filmsVertex(p) {
			return nil
		}
		a = vertexVideos
	case media.Zhipu.Key(p):
		a = zhipuVideos
	case media.SiliconFlow.Key(p):
		a = siliconFlowVideos
	case media.Together.Key(p):
		a = togetherVideos
	case media.GeminiAPI.Key(p):
		a = geminiAPIVideos
	case p.Account == nil && Base(p) != "":
		a = openAIShapedVideos
	default:
		return nil
	}
	if !p.IsRemoteMagpie() && p.PlansMixed() {
		// keys on plans of their own: a key whose plan makes the model,
		// the video asked after on it
		a.Keyed = true
	}
	return &a
}

// IDOf is magpie's id for the video p started, by the vendor's id for it
func (a *API) IDOf(p provider.Provider, theirs string, t time.Time) string {
	switch a.ids {
	case idRemote:
		return remoteVideoID(p, theirs, t)
	case idBase64:
		return CustomID(p, theirs, t)
	}
	id := ID(p, theirs, t)
	if a.Keyed {
		id = trimSigner(id, p) + "." + KeyMark(p)
	}
	return id
}

// VendorIDOf is the vendor's id for a video, from what magpie's id holds
func (a *API) VendorIDOf(vendorID string) string {
	if a.ids == idPlain {
		return vendorID
	}
	return TheirID(vendorID)
}

// trimSigner is a video id without the signer videoID ends it with
func trimSigner(id string, p provider.Provider) string {
	if s := "." + Signer(p); len(id) > len(s) && id[len(id)-len(s):] == s {
		return id[:len(id)-len(s)]
	}
	return id
}

// videoGet asks after a video at a vendor's API at as JSON, signed as the
// provider's requests are
func videoGet(ctx context.Context, tr media.Transport, p provider.Provider, at string) ([]byte, int, error) {
	return tr.Send(ctx, p, http.MethodGet, at, "", nil, true, nil)
}

// videoPathID is a vendor's video id as it goes in a URL path
func videoPathID(id string) string { return url.PathEscape(id) }

// Fail is a start that failed before its vendor was asked, with the
// status it is answered with (502: what the vendor's config said couldn't
// be read)
type Fail struct {
	Code int
	Err  error
}

func (e Fail) Error() string { return e.Err.Error() }
func (e Fail) Unwrap() error { return e.Err }

// ErrUnfit is a start's answer for a model its provider makes no videos
// with, before any vendor is asked
var ErrUnfit = errors.New("makes no videos")

// Filming is one videos request, whichever shape it came in.
type Filming struct {
	Model, Prompt, Seconds, Size string
	Start                        *media.Picture  // the first frame to animate
	End                          *media.Picture  // the last frame, where the video ends (MiniMax)
	References                   []media.Picture // images the video draws its subjects from
	// the request's other fields, which magpie doesn't read: a provider's
	// own videos API takes them as they came (Agnes's mode, aspect_ratio;
	// #1399, shen-joe: "mode 不能为空")
	Extra map[string]any
	// Form: the request was a multipart form, whose Extra are all text
	Form bool
}

// HasContent says the request sent a content of Ark's own.
func (f Filming) HasContent() bool {
	c, _ := f.Extra["content"].([]any)
	if f.Form {
		if str, ok := f.Extra["content"].(string); ok {
			c, _ = media.FormValue("content", str, nil).([]any)
		}
	}
	return len(c) > 0
}

// ArkOnly is what f asks of Ark alone, which another vendor is told it
// can't take: "" when nothing.
func (f Filming) ArkOnly() string {
	switch {
	case f.Seconds == "-1":
		return "seconds -1 (the model picks the length) is Volcengine Ark's alone"
	case strings.TrimSpace(f.Prompt) == "":
		return "say what to film in prompt (only Volcengine Ark's Seedance films an image with no prompt)"
	}
	for _, pic := range append([]*media.Picture{f.Start, f.End}, ptrs(f.References)...) {
		if pic != nil && strings.HasPrefix(pic.URL, "asset://") {
			return "an asset:// image is in Volcengine Ark's asset library, which only Ark's Seedance reads"
		}
	}
	return ""
}

// ParseSeconds is a duration in whole seconds, however it was written: 6,
// "6", 6.0, 6e0. What the vendor's limit makes of a length it says itself.
func ParseSeconds(v string) (int, error) {
	whole := func() (int, bool) {
		if !decimalNumber.MatchString(v) {
			return 0, false
		}
		n, err := strconv.ParseFloat(v, 64)
		if err != nil || n != math.Trunc(n) || n < 1 || n > math.MaxInt32 {
			return 0, false
		}
		return int(n), true
	}
	if n, ok := whole(); ok {
		return n, nil
	}
	return 0, fmt.Errorf("seconds is a whole number of at least 1, not %q", v)
}

func pixelResolution(size string) string {
	w, h, ok := strings.Cut(strings.ToLower(strings.TrimSpace(size)), "x")
	if !ok {
		return ""
	}
	x, err1 := strconv.ParseFloat(w, 64)
	y, err2 := strconv.ParseFloat(h, 64)
	if err1 != nil || err2 != nil || x <= 0 || y <= 0 {
		return ""
	}
	switch short := math.Min(x, y); {
	case short >= 1080:
		return "1080p"
	case short >= 720:
		return "720p"
	}
	return "480p"
}

// State is how the vendor says a video is going.
type State struct {
	Status   string `json:"status"`
	Progress int    `json:"progress"`
	Model    string `json:"model"`
	Video    struct {
		URL      string  `json:"url"`
		Duration float64 `json:"duration"`
	} `json:"video"`
	Content struct {
		VideoURL string `json:"video_url"`
	} `json:"content"`
	Duration float64 `json:"duration"`
	Error    struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	// Ark is an Ark task's whole answer, whose fields OpenAI's video
	// doesn't have are passed on as they came (videoObject)
	Ark map[string]any `json:"-"`
	// Data is the video itself when the vendor's answer holds it, of type
	// Mime (Vertex AI's Veo, with no bucket to keep it in)
	Data []byte `json:"-"`
	Mime string `json:"-"`
}

// Resolution is the resolution Grok's video API is asked for when size
// says WIDTHxHEIGHT: by the shorter side, and no more than the model makes
// (grok-imagine-video stops at 720p, which the vendor turns 1080p away for;
// 1.5 makes 1080p). "" when size names no pixels.
func Resolution(model, size string) string {
	res := pixelResolution(size)
	if res == "1080p" && model == "grok-imagine-video" {
		return "720p"
	}
	return res
}

func ptrs(pics []media.Picture) []*media.Picture {
	out := make([]*media.Picture, len(pics))
	for i := range pics {
		out[i] = &pics[i]
	}
	return out
}

// decimalNumber is a number as JSON writes it, not as Go's ParseFloat also
// takes it (hex, inf, nan, underscores).
var decimalNumber = lazyre.New(`^[0-9]+(\.[0-9]*)?([eE][+-]?[0-9]+)?$`)

// videoStateAt reads a video's state at at: Grok's, xAI's, or an Ark
// task's (ark), whose fields OpenAI's video lacks are kept to pass on
func videoStateAt(ctx context.Context, tr media.Transport, p provider.Provider, at string, ark bool) (State, int, error) {
	var st State
	b, code, err := videoGet(ctx, tr, p, at)
	if err != nil {
		return st, code, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, 502, fmt.Errorf("%s's answer isn't a video's: %v", p.Name, err)
	}
	if ark {
		json.Unmarshal(b, &st.Ark)
		if st.Ark == nil {
			st.Ark = map[string]any{}
		}
	}
	return st, code, nil
}
