package media

import (
	"cmp"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

// withMarkedVideos is out, a plan's video models or a MiniMax key's, with
// those of p's models the user said make videos (provider.SetModelKind) and
// without those they said make something else, as customVideomakers takes
// a relay's (Hank on Discord: the Qwen Token Plan's happywan, marked Video,
// was in neither the editor's Video models nor Settings › Models' video
// list, which took the plan's own list alone). Such a model is made at the
// plan's own video API, as the plan's are (planVideomaker).
func withMarkedVideos(p provider.Provider, out []catalog.Model) []catalog.Model {
	for _, id := range p.KindModels(provider.KindVideo) {
		if !slices.ContainsFunc(out, func(m catalog.Model) bool { return m.ID == id }) {
			m := KindModel(p, id)
			m.Films = true
			out = append(out, m)
		}
	}
	return slices.DeleteFunc(out, func(m catalog.Model) bool {
		k := p.ModelKind(m.ID)
		return k != "" && k != provider.KindVideo
	})
}

// planVideomaker is whether model is one of p's plan's video models
// (PlanVideos) or one the user said makes videos, made at the plan's own
// video API (withMarkedVideos).
func planVideomaker(p provider.Provider, model string) bool {
	return slices.ContainsFunc(withMarkedVideos(p, p.PlanVideos()), func(m catalog.Model) bool { return m.ID == model })
}

// videoBase is the root of the OpenAI-shaped videos API of another magpie
// or a provider set up with a base URL: the images and videos URL the user
// gave it (provider.MediaBase), else its Chat base, or a Responses-only
// relay's Responses base, under which it serves the images API too; a
// plugin's fetch whatever API its chat is on (Provider.OpenAIBase).
func VideoBase(p provider.Provider) string {
	return cmp.Or(p.MediaBase(), strings.TrimRight(cmp.Or(p.OpenAIBase(), p.Base(provider.Responses)), "/"))
}

// filmsCustom is whether p makes model as its model list says
// (customVideomakers): at its OpenAI-shaped videos API, or, at Volcengine
// Ark, at Ark's tasks (ArkFilms arkMedia=ArkMedia arkRoot=ArkRoot arkVideoSize=ArkVideoSize aspectAmong=AspectAmong codeUnlessSaid=CodeUnlessSaid customVideoID=CustomVideoID customVideomakers=CustomVideomakers customVideomakersOf=CustomVideomakersOf dashScope=DashScope dashScopeRoot=DashScopeRoot dashScopeSaid=DashScopeSaid dashScopeTask=DashScopeTask dashScopeVideoBody=DashScopeVideoBody dashScopeVideoURL=DashScopeVideoURL drawsGrok=DrawsGrok drawsWorkBuddy=DrawsWorkBuddy errUnfit=ErrUnfit filming=Filming filmsCustom=FilmsCustom filmsDashScope=FilmsDashScope filmsMiniMax=FilmsMiniMax filmsWorkBuddy=FilmsWorkBuddy formValue=FormValue grokVideoAspects=GrokVideoAspects grokVideoFamily=GrokVideoFamily isArk=IsArk isGeminiAPIHost=IsGeminiAPIHost isMiniMaxHost=IsMiniMaxHost isSiliconFlowHost=IsSiliconFlowHost isTogetherHost=IsTogetherHost isWorkBuddy=IsWorkBuddy isZhipuHost=IsZhipuHost keyMark=KeyMark kindModel=KindModel makesDashScopeVideo=MakesDashScopeVideo minimaxHost=MinimaxHost minimaxSaid=MinimaxSaid minimaxVideoBody=MinimaxVideoBody nameOnce=NameOnce openRouterState=OpenRouterState openRouterVideoHost=OpenRouterVideoHost parseSeconds=ParseSeconds pickAccounts=PickAccounts pickKeys=PickKeys picture=Picture planModels=PlanModels signer=Signer siliconFlowKey=SiliconFlowKey siliconFlowRoot=SiliconFlowRoot theirVideoID=TheirVideoID togetherKey=TogetherKey togetherRoot=TogetherRoot transport=Transport vendorVideoAPI=VideoAPIOf videoAPI=VideoAPI videoBase=VideoBase videoFail=VideoFail videoID=VideoID videoRequest=VideoRequest videoResolution=VideoResolution videoState=VideoState volcengineVideoBody=VolcengineVideoBody xaiHost=XAIHost zhipuKey=ZhipuKey zhipuRoot=ZhipuRoot).
func FilmsCustom(p provider.Provider, model string) bool {
	return slices.ContainsFunc(CustomVideomakers(p), func(m catalog.Model) bool { return m.ID == model })
}

// customVideomakers are the video models of a provider set up with a base
// URL — not a subscription's account, not another magpie, not a preset plan
// whose own video API magpie speaks — that its fetched model list marks
// "kind": "video" (catalog.LiveVideomakers, #1446), or the user said make
// videos (provider.SetModelKind, #1399). They are asked at the
// OpenAI-shaped videos API under its base, as another magpie's are. A
// model's name alone makes none of them one: a list that doesn't say so,
// and a user who doesn't, leave the provider making no videos. A plugin's
// are the models it says give video (capabilities.output.video), asked
// through its fetch on the account (XYenon's Google AI Studio plugin, Veo).
func CustomVideomakers(p provider.Provider) []catalog.Model {
	return CustomVideomakersOf(p, p.Available)
}

func CustomVideomakersOf(p provider.Provider, avail func() []catalog.Model) []catalog.Model {
	if FilmsWorkBuddy(p) {
		return nil // its config's, at WorkBuddy's own videos API
	}
	if p.IsPlugin() && !DrawsGrok(p) {
		var out []catalog.Model
		for _, m := range avail() {
			if slices.Contains(m.OutputModalities, "video") {
				m.Provider = p.ID
				out = append(out, m)
			}
		}
		return out
	}
	if p.Account != nil || p.IsRemoteMagpie() || len(p.PlanVideos()) > 0 || FilmsMiniMax(p) || VideoBase(p) == "" {
		return nil
	}
	out := catalog.LiveVideomakers(p.ID)
	for i := range out {
		out[i].Provider = p.ID
	}
	if ArkMedia(p) {
		// a Volcengine Ark key's Seedance models (pay-as-you-go, or one
		// added by hand), those its list has and those the user picked, as
		// Drawers takes a Seedream; Ark makes them at its own
		// content-generation tasks (ArkFilms arkMedia=ArkMedia arkRoot=ArkRoot arkVideoSize=ArkVideoSize aspectAmong=AspectAmong codeUnlessSaid=CodeUnlessSaid customVideoID=CustomVideoID customVideomakers=CustomVideomakers customVideomakersOf=CustomVideomakersOf dashScope=DashScope dashScopeRoot=DashScopeRoot dashScopeSaid=DashScopeSaid dashScopeTask=DashScopeTask dashScopeVideoBody=DashScopeVideoBody dashScopeVideoURL=DashScopeVideoURL drawsGrok=DrawsGrok drawsWorkBuddy=DrawsWorkBuddy errUnfit=ErrUnfit filming=Filming filmsCustom=FilmsCustom filmsDashScope=FilmsDashScope filmsMiniMax=FilmsMiniMax filmsWorkBuddy=FilmsWorkBuddy formValue=FormValue grokVideoAspects=GrokVideoAspects grokVideoFamily=GrokVideoFamily isArk=IsArk isGeminiAPIHost=IsGeminiAPIHost isMiniMaxHost=IsMiniMaxHost isSiliconFlowHost=IsSiliconFlowHost isTogetherHost=IsTogetherHost isWorkBuddy=IsWorkBuddy isZhipuHost=IsZhipuHost keyMark=KeyMark kindModel=KindModel makesDashScopeVideo=MakesDashScopeVideo minimaxHost=MinimaxHost minimaxSaid=MinimaxSaid minimaxVideoBody=MinimaxVideoBody nameOnce=NameOnce openRouterState=OpenRouterState openRouterVideoHost=OpenRouterVideoHost parseSeconds=ParseSeconds pickAccounts=PickAccounts pickKeys=PickKeys picture=Picture planModels=PlanModels signer=Signer siliconFlowKey=SiliconFlowKey siliconFlowRoot=SiliconFlowRoot theirVideoID=TheirVideoID togetherKey=TogetherKey togetherRoot=TogetherRoot transport=Transport vendorVideoAPI=VideoAPIOf videoAPI=VideoAPI videoBase=VideoBase videoFail=VideoFail videoID=VideoID videoRequest=VideoRequest videoResolution=VideoResolution videoState=VideoState volcengineVideoBody=VolcengineVideoBody xaiHost=XAIHost zhipuKey=ZhipuKey zhipuRoot=ZhipuRoot). A list fetched now has them
		// as LiveVideomakers already (its domain VideoGeneration); one
		// fetched before has them among its chat models, until the next
		// fetch
		ms := slices.Clone(avail())
		for _, id := range p.Models {
			ms = append(ms, catalog.Model{ID: id, Name: id})
		}
		for _, m := range ms {
			if arkVideoModel(m.ID) && !slices.ContainsFunc(out, func(o catalog.Model) bool { return o.ID == m.ID }) {
				m.Provider, m.Films = p.ID, true
				out = append(out, m)
			}
		}
	}
	// those the user said make videos, whatever the list says, and none
	// they said draws or speaks (shen-joe, #1399: a relay whose /models
	// marks none)
	for _, id := range p.KindModels(provider.KindVideo) {
		if !slices.ContainsFunc(out, func(m catalog.Model) bool { return m.ID == id }) {
			out = append(out, KindModel(p, id))
		}
	}
	return slices.DeleteFunc(out, func(m catalog.Model) bool {
		k := p.ModelKind(m.ID)
		return k != "" && k != provider.KindVideo
	})
}

// kindModel is p's model id, one the user said makes images or videos
// (provider.SetModelKind), as its list names it.
func KindModel(p provider.Provider, id string) catalog.Model {
	all, _ := catalog.LiveAll(p.ID)
	for _, m := range append(p.Available(), all...) {
		if m.ID == id {
			m.Provider = p.ID
			return m
		}
	}
	return catalog.Model{ID: id, Provider: p.ID}
}
