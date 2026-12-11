package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// videoAPI is one vendor's videos API: all magpie needs to make a video
// there and pass it on. Each vendor's is one value in its own file
// (video_minimax.go, video_openrouter.go …), saying only what is its own:
// how the key or account a video starts on is chosen, the request that
// starts it, what its answer says, how a video is asked after and where
// its bytes are. videoAPIOf picks it once for a provider; videosCreate,
// videosGet and videosContent then do the rest alike, where each used to
// test every vendor in turn on each call.
type videoAPI struct {
	// name is the vendor's, as an error says it
	name string
	// makes is whether the provider makes model's videos here
	makes func(p provider.Provider, model string) bool
	// pick is how the key or account a video starts on is chosen;
	// keysIfListed picks by key only a model the key's list has (xAI's,
	// whose newer grok-imagine-video work before its list names them)
	pick         keyPick
	keysIfListed bool
	// arkFields: it takes the fields only Ark's tasks know (arkOnly)
	arkFields bool
	// keyed: the video's id names that key or account, and the video is
	// asked after there, the vendor keeping it for the one that started it
	keyed bool
	// ids is how the vendor's id for a video is kept in magpie's
	ids idScheme
	// passes: its answers are OpenAI's video objects already (another
	// magpie's, a relay's OpenAI-shaped /videos), passed on as they came,
	// magpie's id in place of the vendor's
	passes bool
	// start is the request that starts model's video
	start func(ctx context.Context, s *Server, p provider.Provider, model string, f filming) (videoRequest, error)
	// run makes the video in place of start where the vendor answers only
	// once the video is made (Gemini Omni's): it asks in the background and
	// is the id the video is asked after by
	run func(ctx context.Context, s *Server, p provider.Provider, model string, f filming) (string, error)
	// accept reads the answer to the start: a refusal the vendor gives as
	// a 200, or its id put where the request's field names it; nil takes
	// the answer as it came
	accept func(p provider.Provider, model string, b []byte, code int, err error) ([]byte, int, error)
	// lacks is whether a key's answer hands the video to the provider's
	// next key (#1657); nil: keyLacksModel's
	lacks func(code int, b []byte, err error) bool
	// status says how a video goes, for those not passed on as they came,
	// by the vendor's own id for it (vendorIDOf)
	status func(ctx context.Context, s *Server, p provider.Provider, vendorID string) (videoState, int, error)
	// content is where a finished video's bytes are, asked as the vendor's
	// own API is (signed); nil: the bytes its state holds, else the URL it
	// gives, fetched as any URL a vendor names is (vendorClient)
	content func(p provider.Provider, vendorID string, st videoState) string
	// model is the model a video is said to be made with when neither its
	// state nor magpie remembers it
	model string
	// models are the video models the provider makes here (Videomakers);
	// nil: those its own model list says (customVideomakersOf)
	models func(p provider.Provider, avail func() []catalog.Model) []catalog.Model
}

// planModels are the video models p's preset names for its plan, with
// those the user said make videos (withMarkedVideos)
func planModels(p provider.Provider, _ func() []catalog.Model) []catalog.Model {
	return withMarkedVideos(p, p.PlanVideos())
}

// videoRequest is the request that starts a video
type videoRequest struct {
	at     string // where it is POSTed
	body   []byte
	field  string // the answer's field that names the video
	header http.Header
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
	pickKeys
	// pickAccounts: the plan's accounts, as it draws (drawingAccounts)
	pickAccounts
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

// videoAPIOf is the videos API p makes its videos at, nil when it makes
// none here. A provider makes them at one API: a vendor's own where magpie
// speaks it, else, set up with a base URL, at its OpenAI-shaped /videos
// (customVideomakers): a relay's, AIHubMix's.
func videoAPIOf(p provider.Provider) *videoAPI {
	var a videoAPI
	switch {
	case p.IsRemoteMagpie():
		a = remoteVideos
	case drawsGrok(p):
		a = grokVideos
	case xaiHost(p):
		a = xaiVideos
	case arkMedia(p) || p.Preset == "volcengine" && len(p.PlanVideos()) > 0:
		a = arkVideos
		if arkMedia(p) {
			// an Ark key's video is a task of that key's account
			a.pick, a.keyed = pickKeys, true
		}
	case filmsMiniMax(p):
		a = minimaxVideos
	case filmsDashScope(p):
		a = dashScopeVideos
	case filmsWorkBuddy(p):
		a = wbVideos
	case filmsOpenRouter(p):
		a = openRouterVideos
	case p.IsVertex():
		if !filmsVertex(p) {
			return nil
		}
		a = vertexVideos
	case zhipuKey(p):
		a = zhipuVideos
	case siliconFlowKey(p):
		a = siliconFlowVideos
	case togetherKey(p):
		a = togetherVideos
	case filmsGeminiAPI(p):
		a = geminiAPIVideos
	case p.Account == nil && videoBase(p) != "":
		a = openAIShapedVideos
	default:
		return nil
	}
	if !p.IsRemoteMagpie() && p.PlansMixed() {
		// keys on plans of their own: a key whose plan makes the model,
		// the video asked after on it
		a.keyed = true
	}
	return &a
}

// apiKeyVendor is whether p is an API key of a vendor's own: not a
// subscription's account, another magpie or a plugin
func apiKeyVendor(p provider.Provider) bool {
	return p.Account == nil && !p.IsRemoteMagpie() && !p.IsPlugin()
}

// hostRoot is scheme://host of the first of p's base URLs whose host is
// is's: "" when none is. A vendor's videos API is at its host, whatever
// path the provider chats at.
func hostRoot(p provider.Provider, is func(host string) bool) string {
	for _, base := range []string{p.MediaBase(), p.Base(provider.Chat), p.Base(provider.Anthropic), p.Base(provider.Responses)} {
		u, err := url.Parse(strings.TrimSpace(base))
		if err == nil && u.Host != "" && is(strings.ToLower(u.Host)) {
			return u.Scheme + "://" + u.Host
		}
	}
	return ""
}

// videoIDOf is magpie's id for the video p started, by the vendor's id for it
func (a *videoAPI) videoIDOf(p provider.Provider, theirs string, t time.Time) string {
	switch a.ids {
	case idRemote:
		return remoteVideoID(p, theirs, t)
	case idBase64:
		return customVideoID(p, theirs, t)
	}
	id := videoID(p, theirs, t)
	if a.keyed {
		id = trimSigner(id, p) + "." + keyMark(p)
	}
	return id
}

// vendorIDOf is the vendor's id for a video, from what magpie's id holds
func (a *videoAPI) vendorIDOf(vendorID string) string {
	if a.ids == idPlain {
		return vendorID
	}
	return theirVideoID(vendorID)
}

// trimSigner is a video id without the signer videoID ends it with
func trimSigner(id string, p provider.Provider) string {
	if s := "." + signer(p); len(id) > len(s) && id[len(id)-len(s):] == s {
		return id[:len(id)-len(s)]
	}
	return id
}

// videoGet asks after a video at a vendor's API at as JSON, signed as the
// provider's requests are
func (s *Server) videoGet(ctx context.Context, p provider.Provider, at string) ([]byte, int, error) {
	return s.sendAs(ctx, p, http.MethodGet, at, "", nil, true)
}

// videoPathID is a vendor's video id as it goes in a URL path
func videoPathID(id string) string { return url.PathEscape(id) }

// videoFail is a start that failed before its vendor was asked, with the
// status it is answered with (502: what the vendor's config said couldn't
// be read)
type videoFail struct {
	code int
	err  error
}

func (e videoFail) Error() string { return e.err.Error() }
func (e videoFail) Unwrap() error { return e.err }

// errUnfit is a start's answer for a model its provider makes no videos
// with, before any vendor is asked
var errUnfit = errors.New("makes no videos")

// unfitVideo is why p can't make model's videos: what magpie makes them with
func unfitVideo(p provider.Provider, model string) error {
	return fmt.Errorf(`%s/%s can't make videos: magpie makes videos with a Grok subscription's or an xAI API key's grok-imagine-video, Volcengine Agent Plan's or an Ark key's Seedance models, a MiniMax API key's H3 and Hailuo models, Alibaba's Wan, HappyHorse and HappyWan models (Token Plan or pay-as-you-go), Zhipu's and Z.ai's CogVideoX and Vidu, SiliconFlow's Wan, Together AI's video models, Vertex AI's Veo, a Gemini API key's Gemini Omni, a WorkBuddy plan's video models its config lists (%s), the video models OpenRouter and AIHubMix list, another magpie's, and a provider's models its own model list marks "kind": "video" or that you mark a Video model (right-click the model in the provider's editor: Makes…)`, p.ID, model, wbVideoNames(wbVideomakers(p)))
}
