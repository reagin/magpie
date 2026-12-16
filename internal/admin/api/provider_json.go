package api

import (
	"slices"
	"time"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/gateway/egress"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/antigravity"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/opencode"
	"github.com/yetone/magpie/internal/settings"
)

// The JSON the Providers page reads: each provider, its keys and
// accounts, the presets, the gateway's groups and what was left out.

type modelJSON struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`              // the user's name for it, if they gave one
	Default string   `json:"default,omitempty"` // its own name, when the user gave it another
	Plain   string   `json:"plain,omitempty"`   // a remote magpie's model's name there alone, when Name has its provider there after it (catalog.Model's)
	By      string   `json:"by,omitempty"`      // a remote magpie's model's provider there, the first in a chain (catalog.Model's)
	Kept    []string `json:"kept,omitempty"`    // the reasoning levels the user keeps of Efforts, when not all
	Efforts []string `json:"efforts,omitempty"`
	Given   bool     `json:"given,omitempty"` // its levels aren't known: Efforts are those it can be given, Kept those it was
	// Twin: the agents' lists show another model by its name, so it keeps
	// its provider's after it under Off too (provider.NamesListed)
	Twin bool `json:"twin,omitempty"`
	// Reasonless: the user said it takes no reasoning ask
	// (provider.SetModelReasonless): none of Efforts is kept, and none is sent
	Reasonless bool    `json:"reasonless,omitempty"`
	Images     bool    `json:"images"`              // agents are told it can see images
	ImageSet   bool    `json:"imageSet,omitempty"`  // the user said so, rather than its vendor
	Own        bool    `json:"ownImages,omitempty"` // its vendor's answer, which a staged Restore default shows
	On         bool    `json:"on"`                  // exposed to agents
	Best       bool    `json:"best,omitempty"`      // the newest of its family in the list: what Best in family serves (provider.NewestInFamily)
	Context    int     `json:"context,omitempty"`   // the window agents are told: the user's, else Listed
	Whole      int     `json:"whole,omitempty"`     // the window prompt and reply share, when models.dev gives one larger than Context, its input limit (catalog.WholeOf): what the context badge says
	Output     int     `json:"output,omitempty"`    // the reply limit agents are told: provider.ReplyLimit within Context (provider.OutputWithin)
	Listed     int     `json:"listed,omitempty"`    // its window before the user's: its vendor's list's, else models.dev's; absent when Context
	Max        int     `json:"max,omitempty"`       // the most its context may be set to, above Listed
	Free       bool    `json:"free,omitempty"`      // costs the subscription nothing
	Zero       bool    `json:"zero,omitempty"`      // listed at $0 on this provider (provider.PricedFree), where Free is the vendor's word
	Rate       float64 `json:"rate,omitempty"`      // the credits a request costs the subscription, as a multiple
	RateWas    float64 `json:"rateWas,omitempty"`   // the rate before a discount running now
	Tag        string  `json:"tag,omitempty"`       // its plugin's own few words on it (m.tag), drawn beside Load
	TagListed  *string `json:"tagListed,omitempty"` // the tag it was listed with, when its plugin changed it since (Tag is then the changed one)
	// Load is how busy its plugin last said the model is, a percent, when
	// that was within plugin.LoadFresh (magpie.load); nil when unknown.
	// Over accounts that differ it is the least busy one's, LoadTo the
	// busiest's, and Loads each named account's, a lone one's too (Axel
	// Burks on Discord: each account's plan, permissions and pool make its
	// load its own)
	Load   *float64               `json:"load,omitempty"`
	LoadTo *float64               `json:"loadTo,omitempty"`
	Loads  []provider.AccountLoad `json:"loads,omitempty"`

	API   string   `json:"api,omitempty"`   // the one API the user said it is asked on
	Auto  []string `json:"auto,omitempty"`  // the APIs its vendor's list says it is served on, what Auto asks it on
	NoAPI bool     `json:"noAPI,omitempty"` // the provider has a URL for none of them: agents aren't offered it (provider.NoAPIFor, #2094)
	Same  string   `json:"same,omitempty"`  // the model the user said it is the same as, for the groups magpie finds (#583)
	Merge string   `json:"merge,omitempty"` // what those groups merge it by when the user says nothing; absent when ID
	Kind  string   `json:"kind,omitempty"`  // what the user said it makes: image or video (#1399)
	// Inputs are the media beyond text and images its source listed it
	// takes, video and audio (catalog.Model.InputModalities; pingqipai3 on X)
	Inputs []string `json:"inputs,omitempty"`
	// Maker is the logo of the model's maker, as its id or else its name
	// says (agent.ModelIcon, what the agents' pickers draw beside it), ""
	// for one magpie doesn't know: the editor draws its models by maker
	// (modelorder.js; WJaunita45604 on X)
	Maker string `json:"maker,omitempty"`
	// Route: one of a Remote magpie's routing groups, as its list said
	// (catalog.Model.RoutingGroup), which the editor draws first under
	// Routing groups, not by a maker its name looks like (maohy915 on X)
	Route bool `json:"route,omitempty"`
	// Local: a server on a computer of the Remote magpie's user runs it
	// there, as its list said (catalog.Model.Local), which the editor
	// draws after the routing groups under that server's name (By), not
	// among the makers (maohy915 on X)
	Local bool `json:"local,omitempty"`
	// Released is the day it came out, its list's or else models.dev's
	// (catalog.ReleasedOf): a maker's models are drawn the newest first
	// (elis_pina on X); "" when neither dates it
	Released string `json:"released,omitempty"`
	// Headers are the request headers the user gave the model, sent after
	// the provider's (provider.SetModelHeaders)
	Headers map[string]string `json:"headers,omitempty"`
	// System is the system prompt the user gave the model, added after the
	// agent's own (provider.SetModelSystemPrompt)
	System string `json:"system,omitempty"`
	// Tier is the speed the user gave the model, "priority" or "ultrafast"
	// (provider.SetModelTier); CanFast says it has a fast mode to give,
	// CanUltra that an account offers the faster one (kdajenks on X)
	Tier     string `json:"tier,omitempty"`
	CanFast  bool   `json:"canFast,omitempty"`
	CanUltra bool   `json:"canUltra,omitempty"`
	// Upstream is the provider at OpenRouter the user sends the model to
	// (provider.SetModelUpstream), "" for OpenRouter's own choice
	Upstream string `json:"upstream,omitempty"`
	// Proxy is the model's own way out (provider.SetModelProxy), "" for
	// the provider's
	Proxy string `json:"proxy,omitempty"`
	// EffortBy is the decision model that picks the model's reasoning for
	// each turn (provider.SetModelEffortBy), "" for the agent's
	EffortBy string `json:"effortBy,omitempty"`
	// Listed is the reasoning levels the vendor's list gives a model the
	// user said takes others (Override, provider.ModelEffortOverrides,
	// #8107), which Efforts are then. FastOffered is the user's word that
	// it serves Fast though the list offers no tier, which Offers says
	// can be given (provider.FastOffered)
	ListedEfforts []string `json:"listedEfforts,omitempty"`
	Override      bool     `json:"override,omitempty"`
	FastOffered   bool     `json:"fastOffered,omitempty"`
	Offers        bool     `json:"offers,omitempty"`
	// Vendor is the provider's own id of a model the user lists by
	// another (provider.SetModelID), "" for one listed by its own; IDs
	// says the provider's models can be given ids at all (a key's)
	Vendor string `json:"vendor,omitempty"`
	IDs    bool   `json:"ids,omitempty"`
	// Desktop is the number Claude Desktop's menu says beside this model
	// (gateway.DesktopNumber), so a row of that menu can be matched to its
	// provider (#2578): only for a model Claude Desktop, installed here,
	// is shown and names after its own catalog, "" for every other.
	Desktop string `json:"desktop,omitempty"`
	// Disabled is the pattern of Settings' disabled models (#1867) that
	// turns it off, "" for a model that isn't
	Disabled string `json:"disabled,omitempty"`
	// what it costs, USD per million tokens (#819): the price the user set
	// for it, and its list price, its vendor's else its maker's, before the
	// provider's price rate
	Price *catalog.Price `json:"price,omitempty"`
	List  *catalog.Price `json:"list,omitempty"`
	// RemoteList says the list price is what the other magpie counts the
	// model at, as its list told (a Remote magpie's), not models.dev's
	RemoteList bool `json:"remoteList,omitempty"`
	// ListedOutput is its reply limit before the user's Max output: its
	// vendor's list's, else models.dev's, within Listed; Model settings'
	// Max output shows it when none is set (sayagoodbyeplz on Discord)
	ListedOutput int `json:"listedOutput,omitempty"` // absent when Output
	// Keys are the ids of the provider's keys in use whose own list has
	// the model, in the keys' order, when some of them don't (cliddO11 on
	// X): absent when every key lists it. At most keysShown, with KeyCount
	// how many there are when more.
	Keys     []string `json:"keys,omitempty"`
	KeyCount int      `json:"keyCount,omitempty"`
}

// keysShown is the most key ids a model of the editor names: past that the
// editor says how many, and a provider of a thousand keys sends no list of
// them with each model.
const keysShown = 6

// keysApart is which of on (the provider's keys in use, in order; at is
// each one's place in it) listed a model, by listed (catalog.Model.Keys),
// and how many: none when every one of them did or none did, or when on is
// a single key.
func keysApart(listed, on []string, at map[string]int) ([]string, int) {
	if len(on) < 2 || len(listed) == 0 {
		return nil, 0
	}
	idx := make([]int, 0, len(listed))
	for _, id := range listed {
		if i, ok := at[id]; ok {
			idx = append(idx, i)
		}
	}
	slices.Sort(idx)
	idx = slices.Compact(idx)
	if len(idx) == 0 || len(idx) == len(on) {
		return nil, 0
	}
	n := len(idx)
	ids := make([]string, 0, min(n, keysShown))
	for _, i := range idx[:min(n, keysShown)] {
		ids = append(ids, on[i])
	}
	return ids, n
}

type providerJSON struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Icon      string            `json:"icon"`
	IconFrom  string            `json:"iconFrom,omitempty"` // the address Icon was fetched from (provider.IconFrom)
	Preset    string            `json:"preset"`
	Host      string            `json:"host"`
	Chat      string            `json:"chat"`
	Responses string            `json:"responses"`
	Anthropic string            `json:"anthropic"`
	Gemini    string            `json:"gemini,omitempty"` // a Gemini API's base (#1346)
	Decide    string            `json:"decide,omitempty"` // a decision API: it only routes groups
	Catalog   string            `json:"catalog"`
	Website   string            `json:"website"`
	KeysURL   string            `json:"keysUrl"`
	Headers   map[string]string `json:"headers,omitempty"`
	// JSON fields added to each request's body (provider.ExtraBody, #1604)
	ExtraBody provider.ExtraBody `json:"extraBody,omitempty"`
	// headers of the vendor's reply passed on (provider.ReplyHeaders, #4145)
	ReplyHeaders []string `json:"replyHeaders,omitempty"`
	// headers of the agent's request passed on (provider.PassHeaders)
	PassHeaders []string `json:"passHeaders,omitempty"`
	// the API the user gave a custom provider's Base URL as (BaseAPI)
	BaseAPI string `json:"baseAPI,omitempty"`
	// the name the user wrote and the addresses they gave it, which Hide
	// accounts hides with the accounts (hideWords)
	HideWords []string `json:"hideWords,omitempty"`
	// the vendor searches the web by itself (provider.Searches)
	Searches bool `json:"searches"`
	// on the Cline API: its DeepSeek models are served by DeepSeek's own
	// API alone and its GLM models by Z.ai's (provider.PinUpstream), which
	// only it offers
	Cline       bool `json:"cline,omitempty"`
	PinUpstream bool `json:"pinUpstream"`
	// on this machine or the local network, set to go unmasked by
	// Settings' redaction (provider.Unredacted)
	Unredacted bool `json:"unredacted"`
	// every model of it counted free by the user's word, for Free first
	// and Cheapest (provider.CountFree)
	CountFree bool `json:"countFree,omitempty"`
	// how it bills, by the user's word ("" for magpie's reading), and as
	// it is taken: plan, payg, mixed or "" when unknown
	// (provider.BillingKind; EV_John_Liu on X)
	Billing     string `json:"billing,omitempty"`
	BillingKind string `json:"billingKind,omitempty"`
	// a provider the user added whose own HTTPS host's certificate is
	// taken as it is (provider.InsecureTLS, #2383); TakesInsecureTLS: it
	// may be, being the user's own and not a preset's or a sign-in's
	InsecureTLS      bool `json:"insecureTLS"`
	TakesInsecureTLS bool `json:"takesInsecureTLS"`
	// spoken HTTP/1.1 to, never HTTP/2 (provider.HTTP1); selected at a
	// provider's own endpoint independently of certificate verification
	HTTP1      bool `json:"http1"`
	TakesHTTP1 bool `json:"takesHTTP1"`
	// the client certificate, its key and the server CA it is reached
	// with (provider.ClientCert, #5596), as shown; TakesClientCert: it
	// may have them, being the user's own or Remote magpie
	ClientCert      string `json:"clientCert,omitempty"`
	ClientKey       string `json:"clientKey,omitempty"`
	ServerCA        string `json:"serverCA,omitempty"`
	TakesClientCert bool   `json:"takesClientCert,omitempty"`
	// the server certificate its own hosts are taken with alone, their
	// certificate otherwise unchecked (provider.ServerPin)
	ServerPin string `json:"serverPin,omitempty"`
	// Resolve: the connect addresses of its hosts (provider.Resolve);
	// TakesResolve: it may have them
	Resolve      map[string][]string `json:"resolve,omitempty"`
	TakesResolve bool                `json:"takesResolve,omitempty"`
	// Addresses: a Remote magpie's other addresses, or a custom
	// provider's backup base URLs (provider.Addresses); TakesAddresses:
	// it may have them
	Addresses      []string `json:"addresses,omitempty"`
	TakesAddresses bool     `json:"takesAddresses,omitempty"`
	// TakesServerPin: an https:// address of the user's own to pin
	// (provider.PinHosts), a preset's pointed at their own server too
	TakesServerPin bool `json:"takesServerPin,omitempty"`
	// its Responses turns over the Responses WebSocket (provider.Socket,
	// #5781, #9074): auto, on, off or "" (provider.SocketMode);
	// TakesSocket: ChatGPT, or a provider of a key with a Responses URL
	Socket      string `json:"socket"`
	TakesSocket bool   `json:"takesSocket"`
	// asked as usual after a quota refusal or a 429, never set aside for
	// it (provider.LimitRestOff); TakesLimitRestOff: the editor offers it,
	// for a plugin's provider too (provider.TakesLimitRestOff)
	LimitRestOff      bool `json:"limitRestOff"`
	TakesLimitRestOff bool `json:"takesLimitRestOff,omitempty"`
	LimitRestCap      int  `json:"limitRestCap,omitempty"`
	RetryInPlaceOff   bool `json:"retryInPlaceOff,omitempty"`
	// a Remote magpie's models named by the provider serving each there
	// (provider.UpstreamProviders, lcc580 on X)
	UpstreamProviders bool `json:"upstreamProviders,omitempty"`
	// DeepSeek's own API sent an agent's images inline on every turn, not
	// once by file id (provider.ImageFilesOff, #5407); TakesImageFiles:
	// it is DeepSeek's own API, so the editor offers it
	ImageFilesOff   bool `json:"imageFilesOff"`
	TakesImageFiles bool `json:"takesImageFiles,omitempty"`
	// Volcengine Ark's pay as you go asked at its Flex tier
	// (provider.Flex, 在线推理（低优）); TakesFlex: a key of it is asked
	// there, so the editor offers it
	Flex      bool `json:"flex"`
	TakesFlex bool `json:"takesFlex,omitempty"`
	// TakesCheckin: a relay whose own daily check-in magpie can press with
	// the access token saved for its balance (provider.RelayCheckinTakes,
	// dsl_492), so its editor offers it under Advanced
	TakesCheckin bool `json:"takesCheckin,omitempty"`
	// Codex's compaction asked of it as Codex sent it, its sealed item
	// back as it came (provider.NativeCompaction, #1099); CarriesCompaction: its
	// wire can carry it, so the editor offers it
	NativeCompaction  bool `json:"nativeCompaction"`
	CarriesCompaction bool `json:"carriesCompaction,omitempty"`
	// requests go with the agent's own User-Agent, not magpie's
	// (provider.MagpieUserAgent off, #1851); OwnClient: they go as a client of
	// the vendor's own whatever is set (provider.OwnClient), so the
	// editor offers no such choice
	PassUserAgent bool `json:"passUserAgent"`
	OwnClient     bool `json:"ownClient,omitempty"`
	// its errors go to the agent as the vendor sent them, asked once
	// (provider.PassErrors, ne9ko9); TakesPassErrors: it is a provider
	// of a key, so the editor offers it
	PassErrors      bool `json:"passErrors"`
	TakesPassErrors bool `json:"takesPassErrors,omitempty"`
	// its replies are asked whole and streamed to the agent by magpie
	// (provider.StreamOff, Jacknam23118929 on X); the editor offers it
	// with Errors, to the same providers (TakesStreamOff)
	StreamOff bool `json:"streamOff"`
	// which header its key goes in on a third-party Anthropic API
	// (provider.AuthHeader: "" both, "x-api-key", "bearer"), and whether
	// it is one that sends both by default (provider.BothAuth)
	AuthHeader string `json:"authHeader"`
	BothAuth   bool   `json:"bothAuth,omitempty"`
	// the proxy its requests go through: "" the global one, "direct"
	// none, or an address (#237)
	Proxy string `json:"proxy"`
	// the proxy of each of a subscription's accounts that has one of its
	// own, by its name in lower case; the others follow Proxy
	AccountProxies map[string]string `json:"accountProxies,omitempty"`
	// the models each account or key the user narrowed serves alone, by
	// its name in lower case or its key's id (#474); the others serve all
	AccountModels map[string][]string `json:"accountModels,omitempty"`
	// the usage cap each account the user capped is held at, in percent
	// of its windows (0.1–99.9), by its name in lower case
	// (provider.AccountCaps)
	AccountCaps map[string]float64 `json:"accountCaps,omitempty"`
	// the share of a window each account is held at where the user set
	// one for that window apart, by the account and then the window's
	// capId (provider.AccountWindowCaps); 100 is none on that window
	AccountWindowCaps map[string]map[string]float64 `json:"accountWindowCaps,omitempty"`
	// AccountWindowAmounts: a window capped at a fixed amount of its own
	// unit in place of a share (provider.AccountWindowAmounts)
	AccountWindowAmounts map[string]map[string]float64 `json:"accountWindowAmounts,omitempty"`
	// the names the user gave its accounts, by the account in lower
	// case (provider.AccountNames, #1515), and the name of the key plan
	// each account was found to stand in for (provider.SeatNameOf): the
	// name an account has until the user gives it one
	AccountNames map[string]string `json:"accountNames,omitempty"`
	AccountSeats map[string]string `json:"accountSeats,omitempty"`
	// the name a plugin's usage gives each account where it isn't the
	// accountId the account is kept by (Provider.PluginUser, #4416): a
	// masked phone for an IAM id, the name the account goes by until the
	// user gives it one
	AccountUsers map[string]string `json:"accountUsers,omitempty"`
	// where a custom provider's balance is asked (see provider.Balance)
	BalanceURL    string `json:"balanceURL,omitempty"`
	BalancePath   string `json:"balancePath,omitempty"`
	BalanceMethod string `json:"balanceMethod,omitempty"`
	// QuotaGroups are a custom provider's named allowances
	// (provider.QuotaGroup), each a window on its card
	QuotaGroups []provider.QuotaGroup `json:"quotaGroups,omitempty"`
	// NoBalanceProbe: the look for a balance query is turned off
	NoBalanceProbe bool `json:"noBalanceProbe,omitempty"`
	// the query magpie found by itself for a relay added by hand with no
	// Balance URL, and its field (provider.BalanceFound)
	BalanceFound      string `json:"balanceFound,omitempty"`
	BalanceFoundField string `json:"balanceFoundField,omitempty"`
	// BalanceQuery: a relay's or partner's preset, whose editor has the
	// Balance URL and field under Advanced, as a custom provider's does,
	// to name a query or put right the one found
	BalanceQuery bool `json:"balanceQuery,omitempty"`
	// whether magpie looks for a balance query for it at all (the switch
	// aside), and whether it looked and found none
	BalanceProbe      bool `json:"balanceProbe,omitempty"`
	BalanceUndetected bool `json:"balanceUndetected,omitempty"`
	// its keys may have a balance typed by hand, their vendor telling
	// none (provider.TakesOwnBalance)
	TakesOwnBalance bool   `json:"takesOwnBalance,omitempty"`
	ModelsURL       string `json:"modelsURL,omitempty"`
	// where its images and videos are asked, and in which format
	// (provider.MediaURL, MediaAPI)
	MediaURL string `json:"mediaURL,omitempty"`
	MediaAPI string `json:"mediaAPI,omitempty"`
	// its vendor's list is never asked for, and only the models added by
	// id are served (provider.Provider.ListOff); TakesListOff: a key's
	// provider, where it can be turned off
	ListOff      bool `json:"listOff,omitempty"`
	TakesListOff bool `json:"takesListOff,omitempty"`
	// TakesModelHeaders: a key's provider, whose models can each be given
	// headers of their own (provider.SetModelHeaders); a signed-in
	// account's and a plugin's carry their sign-in's
	TakesModelHeaders bool `json:"takesModelHeaders,omitempty"`
	// PicksUpstream: a key's provider at openrouter.ai, whose models can
	// each be sent to one provider of OpenRouter's (provider.PicksUpstream)
	PicksUpstream bool `json:"picksUpstream,omitempty"`
	// DecideAPIKind: a provider whose models can each be asked on its
	// System One URL once it has one beside a conversation URL
	// (provider.DecideAPI); the editor offers System One then
	DecideAPIKind bool `json:"decideAPIKind,omitempty"`
	// an account-wide balance token (provider.BalanceToken): whether the
	// vendor takes one, and whether one is saved; never the token itself
	BalanceToken struct {
		Takes bool `json:"takes"`
		Set   bool `json:"set"`
	} `json:"balanceToken"`
	// a key can carry its own account's balance query, where the
	// provider's token is another account's (provider.KeyBalanceAuth)
	KeyBalanceAuth bool `json:"keyBalanceAuth,omitempty"`
	// a key can carry its own account's Volcengine access key, which its
	// plan's windows are read with where the provider's is another
	// account's (provider.KeyAccessKeys)
	KeyAccessKey bool `json:"keyAccessKey,omitempty"`
	// a StepFun provider's Step Plan windows, told to its key or to a
	// platform sign-in: which site's, whether one is kept, and whether the
	// key is told them
	StepPlan *stepPlanJSON `json:"stepPlan,omitempty"`
	// a Qwen AI platform Token Plan's windows, told only to a sign-in on
	// the platform: whether magpie has one, and whose
	QianwenPlan *qianwenPlanJSON `json:"qianwenPlan,omitempty"`
	// an OpenCode provider's free models, signed with the OpenCode
	// account signed in to in magpie: whether there is one, and whose
	// (never its token)
	OpenCodeAccount *opencode.AccountState `json:"opencodeAccount,omitempty"`
	// a Baidu Qianfan Token Plan Personal's month, told only to a sign-in
	// on Baidu Cloud's console, brought from the user's browser as
	// StepFun's is: whether one is kept, and where and how to get one
	QianfanPlan *stepPlanJSON `json:"qianfanPlan,omitempty"`
	// a Zhipu or Z.ai key's team, for a team's GLM Coding Plan (#236):
	// set, if empty, for those providers alone, which the editor asks it of
	ZhipuTeam *provider.ZhipuTeam `json:"zhipuTeam,omitempty"`
	// a Volcengine account's access key or a Tencent Cloud account's
	// SecretId and SecretKey, which its plan's windows are read with
	// (provider.AccessKeyVendor): whether the provider takes one, whose,
	// its ID, and whether a Secret is saved; never the Secret itself
	AccessKey *accessKeyJSON `json:"accessKey,omitempty"`
	// a Google Vertex AI provider's project, location and Google
	// credentials, which it is asked with in place of a key: set for it
	// alone, which the editor asks them of
	Vertex *provider.Vertex `json:"vertex,omitempty"`
	// ModelTest is why its models can't each be sent a test request, ""
	// when they can (provider.ModelTest): the editor says so on a chip's
	// right-click rather than offer no menu
	ModelTest string `json:"modelTest,omitempty"`
	// TestsAs is the agents a model's test can be asked as
	// (provider.TestAs), for a relay that serves only them: the chip's
	// right-click offers each, and says why one can't be when it can't
	TestsAs map[string]string `json:"testsAs,omitempty"`
	// TestPicks is the accounts or keys, on or off, when there are two
	// or more or one is off (provider.TestPicks): the chip's right-click
	// offers a test on one of them, an account off tested before it is
	// turned on
	TestPicks []provider.TestPick `json:"testPicks,omitempty"`
	// DecideTest is set when its decision models can each be sent a
	// System One question (provider.AsksDecideModels): a mixed
	// provider's Jev too, beside its conversation models
	DecideTest bool `json:"decideTest,omitempty"`
	// MarksKinds is set when its models can be said to make images or
	// videos (provider.MarksKinds, #1399): a chip's right-click offers it
	MarksKinds bool `json:"marksKinds,omitempty"`
	// Deciders explicitly identifies decision models for OpenRouter and
	// remote magpie. An empty remote list suppresses name-based guessing.
	Deciders *[]string `json:"deciders,omitempty"`

	Key struct {
		Set      bool   `json:"set"`
		Masked   string `json:"masked"`
		Optional bool   `json:"optional"`
	} `json:"key"`
	// AnonKey is the key Add another key adds when nothing is pasted
	// (provider.AnonymousKey: OpenCode Zen's public, #1795), while the
	// provider doesn't have it yet
	AnonKey string   `json:"anonKey,omitempty"`
	Ready   bool     `json:"ready"`
	Chosen  []string `json:"chosen"` // the user's explicit picks, if any
	// Speaks: the APIs a provider of keys has a URL for, which a model's
	// own API set in the editor is checked against (NoAPI); none for a
	// sign-in, whose models are never left out for it
	Speaks   []string `json:"speaks,omitempty"`
	Fallback []string `json:"fallback"` // where requests go when this one can't take them
	Routing  string   `json:"routing"`  // how requests spread over its keys or accounts
	Affinity string   `json:"affinity"` // how long a conversation stays with who answered it
	// Sink: a key or account rate limited with quota left goes to the
	// back of the order (provider.Provider.Sink)
	Sink bool `json:"sink,omitempty"`
	// UseFirst: Smart puts it ahead of the other providers serving the
	// same model (provider.Provider.UseFirst), set on its own with usefirst
	UseFirst bool `json:"useFirst,omitempty"`
	// NoStandIn: never a fallback for, or a routing group's next after,
	// another provider's model (provider.Provider.NoStandIn), set on its
	// own with standin
	NoStandIn bool `json:"noStandIn,omitempty"`
	// KeepLogin: magpie keeps Codex or Claude Code signed in to the first
	// account rather than moving it on when that runs low (#524)
	KeepLogin bool `json:"keepLogin,omitempty"`
	// KeepLoginAs: the account it is kept signed in to instead of the
	// first, the gateway still trying them in their order
	KeepLoginAs string `json:"keepLoginAs,omitempty"`
	// SwitchOnly: magpie only moves Codex's own sign-in between its
	// accounts, never routing its requests for failover (#1907); on
	// Claude's, the accounts are kept to Claude Code's own sign-in and
	// serve no request through magpie (myduso on Discord)
	SwitchOnly bool `json:"switchOnly,omitempty"`
	// KeptTo: the agent whose own sign-in alone its accounts are kept to
	// (provider.Provider.KeptToAgent), so it serves no request through
	// magpie; its row says so in place of its models
	KeptTo string `json:"keptTo,omitempty"`
	// SignInMoves: how magpie moves Codex's or Claude Code's own sign-in
	// between its accounts (provider.SignInMovesOf), said beside them
	SignInMoves *provider.SignInMoves `json:"signInMoves,omitempty"`
	// RestartApp: magpie restarts the Codex app's app-server for an
	// account change it makes by itself (provider.Provider.RestartApp)
	RestartApp bool `json:"restartApp,omitempty"`
	// AutoSwitch: under SwitchOnly, magpie moves Codex's or Claude Code's
	// sign-in, or signs agy in, to the next account with room by itself
	// (provider.Provider.AutoSwitchOn)
	AutoSwitch bool `json:"autoSwitch"`
	// AgyWait: the switch AutoSwitch waits to make until agy and the
	// Antigravity app have quit (provider.AgyWaiting)
	AgyWait *antigravity.Wait `json:"agyWait,omitempty"`
	// Self: a Remote magpie that turned out to be this magpie (sync
	// brought it from the computer that uses this one), left out of
	// routing unless KeepSelf (provider.Provider.SelfAnswered)
	Self     bool `json:"self,omitempty"`
	KeepSelf bool `json:"keepSelf,omitempty"`
	// ThisDevice: kept on this computer, out of sync: marked so, or on its
	// loopback (provider.Provider.OnThisDevice)
	ThisDevice bool `json:"thisDevice,omitempty"`
	// CapStop and CapCareful: how its accounts end at their caps
	// (plugins#349), set on their own with capstop and capcareful
	CapStop    bool `json:"capStop,omitempty"`
	CapCareful bool `json:"capCareful,omitempty"`
	// how many requests each of its keys or accounts has out at once, the
	// rest queued: the user's (null: not set), and what its plugin says
	// when the user set none (provider.Concurrency)
	MaxConcurrency    *int `json:"maxConcurrency"`
	PluginConcurrency int  `json:"pluginConcurrency,omitempty"`
	// how many of its keys or accounts take requests at once, the rest
	// held back as reserves: the user's (null: not set), and what its
	// plugin says when the user set none (provider.AtOnce; 01huadalang
	// on Discord, ZCode)
	MaxAccounts    *int `json:"maxAccounts"`
	PluginAccounts int  `json:"pluginAccounts,omitempty"`
	// each key's or account's own limit over it (#892), by its name in
	// lower case or its key id; 0 there is none
	AccountConcurrency map[string]int `json:"accountConcurrency,omitempty"`
	// each subscription account's weight under By weight routing, by its
	// name in lower case; one not in it weighs 1 (provider.AccountWeights)
	AccountWeights map[string]int `json:"accountWeights,omitempty"`
	// how many may wait for each key or account, and for how many seconds
	// (0: no bound)
	QueueLimit int  `json:"queueLimit,omitempty"`
	QueueWait  int  `json:"queueWait,omitempty"`
	NoQueue    bool `json:"noQueue,omitempty"`
	// the seconds its streamed replies may take to begin before the next
	// key, account or member is asked, 0 for none of its own
	// (provider.Provider.FirstToken)
	FirstToken int `json:"firstToken,omitempty"`
	// how many requests each key or account sends the vendor in any
	// minute, 0 for no limit (coeo91 on Discord)
	MaxRPM int `json:"maxRPM,omitempty"`
	// how many conversations each key or account serves at once, 0 for
	// no limit (provider.Provider.MaxSessions)
	MaxSessions int `json:"maxSessions,omitempty"`
	// MaxImages is how many images one request to it may carry, by the
	// user's word: by model id, "*" for all (provider.Provider.MaxImages)
	MaxImages map[string]int `json:"maxImages,omitempty"`
	// RateWindows are the time-of-day windows it bills at its own rate
	// (#2463), as the editor opens on them
	RateWindows []provider.RateWindow `json:"rateWindows,omitempty"`
	// RateNow is what it bills at now, the price rate times the window
	// of the hour (rateNowOf), 0 for 1×: read on this computer's clock,
	// which calls are counted on, not the browser's
	RateNow float64 `json:"rateNow,omitempty"`
	// each key's own rate on the official price, by its id, where it
	// bills apart from PriceRate (@tnt12231 on X)
	KeyPriceRates map[string]float64 `json:"keyPriceRates,omitempty"`
	// what one of a sub2api relay's dollars cost the user, and each key's
	// group rate read from the relay, by its id (@YIXIE233 on X)
	TopUpRate     float64            `json:"topUpRate,omitempty"`
	RateReadHours int                `json:"rateReadHours,omitempty"`
	KeyGroupRates map[string]float64 `json:"keyGroupRates,omitempty"`
	// what each key's read group rate is multiplied by, by its id, where
	// it isn't 1 (@YIXIE233 on X)
	KeyRateFactors map[string]float64 `json:"keyRateFactors,omitempty"`
	// each API's own rate on the official price, by chat, responses,
	// anthropic or gemini, and the APIs it has, where it has two or more
	// to rate apart (@iXerol on X)
	EndpointPriceRates map[string]float64 `json:"endpointPriceRates,omitempty"`
	RateEndpoints      []string           `json:"rateEndpoints,omitempty"`
	// the account or key each agent set to one uses, by the agent's id
	// (nb5p on Discord)
	AgentAccounts map[string]string `json:"agentAccounts,omitempty"`
	// the accounts and keys an agent may be set to, when there are two or
	// more to choose from
	AgentChoices []agentChoiceJSON `json:"agentChoices,omitempty"`

	// what it charges against the official price, 0 for that (#819)
	PriceRate float64     `json:"priceRate,omitempty"`
	Models    []modelJSON `json:"models"`            // everything the vendor lists, exposed ones flagged
	Exposed   int         `json:"exposed"`           // how many reach the agents
	Draws     int         `json:"draws,omitempty"`   // how many of its models draw images (gateway.Drawers)
	DrawIDs   []string    `json:"drawIds,omitempty"` // those models' ids, listed apart in its editor
	// the names those are shown by where one isn't its id: a ChatGPT
	// account's gpt-image-2 is its one GPT Image, whichever model its
	// backend draws with (StarBits on X read the id as an old model)
	DrawNames map[string]string `json:"drawNames,omitempty"`
	// its vendor draws with the model it picks, whichever is named: a
	// ChatGPT account's one GPT Image (gateway.VendorPicksDrawer)
	DrawPicks bool `json:"drawPicks,omitempty"`
	// those of them unticked in its editor (provider.HiddenDrawers)
	HiddenDrawers []string `json:"hiddenDrawers,omitempty"`
	// with none listed to chat with, how many embedding and rerank models
	// it lists: served on /v1/embeddings and /v1/rerank, with no pick
	Retrieval int `json:"retrieval,omitempty"`
	// its embedding and rerank models (gateway.RetrievalModels), listed
	// apart in its editor: they need no pick, and agents don't chat with
	// them, so they aren't among Models (@rfiacne on X couldn't find them)
	EmbedIDs  []string `json:"embedIds,omitempty"`
	RerankIDs []string `json:"rerankIds,omitempty"`
	// Models made for the two audio APIs, apart from chat models that
	// take audio: read-only rows, like the embedding and rerank models
	TranscribeIDs []string          `json:"transcribeIds,omitempty"`
	SpeechIDs     []string          `json:"speechIds,omitempty"`
	AudioNames    map[string]string `json:"audioNames,omitempty"`
	// those of the four kinds unticked in its editor
	// (provider.HiddenAPIModels)
	HiddenAPIModels []string `json:"hiddenApiModels,omitempty"`
	// whether it has any of those four kinds: the core's one test for
	// drawing their rows (retrievalRows), which costs it no room
	APIModels bool `json:"apiModels,omitempty"`
	// its video models (gateway.Videomakers), listed apart in its editor
	// as its image models are, and those unticked there
	// (provider.HiddenVideomakers)
	FilmIDs           []string `json:"filmIds,omitempty"`
	HiddenVideomakers []string `json:"hiddenVideomakers,omitempty"`
	// what the user said those image and video models make
	// (provider.ModelKind), by id: they aren't among Models, whose kind is
	// said there, and a chip's right-click starts from it (iceloon on X)
	MediaKinds map[string]string `json:"mediaKinds,omitempty"`
	Unlisted   bool              `json:"unlisted"` // its models serve only through routing groups
	NoModels   bool              `json:"noModels"` // Select none: none of its models served (#1818)
	// Best in family: with nothing picked, only the newest model of each
	// family it lists is served (provider.Provider.BestInFamily)
	BestInFamily bool `json:"bestInFamily"`
	// Free only: with nothing picked, only the models it lists free are
	// served (provider.Provider.FreeOnly)
	FreeOnly bool `json:"freeOnly"`
	// Groups are the routing groups ("group/<id>") each of its models is
	// in, by model id: what an unlisted one is still used through, and the
	// editor names those in none
	Groups map[string][]string `json:"groups,omitempty"`
	// KeptBy are the routing groups listing alone (Group.Unlists) that
	// keep each of its models out of agents' lists, by model id: its own
	// "Only through routing groups" switched off doesn't bring those back
	KeptBy   map[string][]string `json:"keptBy,omitempty"`
	Off      bool                `json:"off"`                // switched off: kept, but agents get none of its models
	Contexts map[string]int      `json:"contexts,omitempty"` // the windows the user set, "*" for all its models
	Outputs  map[string]int      `json:"outputs,omitempty"`  // the reply limits the user set (provider.OutputsOf)
	Compacts map[string]int      `json:"compacts,omitempty"` // where Codex and Claude Code compact on its models (provider.CompactsOf)
	Fetched  *time.Time          `json:"fetched,omitempty"`  // when the list came from the vendor; the page says how long ago in its language
	// ListError is why a plugin's account has only the plugin's defaults
	// (provider.ListError): the editor says so under its models
	ListError string             `json:"listError,omitempty"`
	Agents    []providerAgent    `json:"agents"` // detected agents, current ones flagged
	Sponsored bool               `json:"sponsored"`
	KeyList   []provider.KeyInfo `json:"keyList"`           // its keys, in the order requests try them
	Account   *accountJSON       `json:"account,omitempty"` // a signed-in agent, see provider.Account
	// Move is where a built-in subscription stands with the community
	// plugin that can run it (provider.Move): set for those that have one
	Move *moveJSON `json:"move,omitempty"`
	// ProxyGone names a saved proxy this provider (or one of its accounts)
	// chooses that isn't on this computer: its requests fail until another
	// is picked, as a missing proxy never means a direct connection.
	ProxyGone string `json:"proxyGone,omitempty"`
	// Egress is where the Claude subscription's accounts' way out to the
	// internet is (internal/egress): the worst of their proxies' lookups,
	// set on the Claude row when it has accounts.
	Egress *egress.Result `json:"egress,omitempty"`
	// a subscription account's rests in force, by its user in lower case:
	// its own and each of its models' (maxleebeta on Discord: WorkBuddy's
	// 429 "将在 … 重置" rested a model, credits left, and nothing here said so)
	AccountRests map[string][]provider.KeyRest `json:"accountRests,omitempty"`
	// Budgets are a provider of API keys' budgets (provider.Budgets,
	// #1410), each with what magpie's usage says it spent in the period
	Budgets []budgetJSON `json:"budgets,omitempty"`
}

// budgetJSON is a provider's budget, what was spent of it as the gateway
// counts it (gateway.budgetHeld), and when it renews. Held: spent, or
// Unknown: the usage log can't be read, which holds the provider too.
type budgetJSON struct {
	provider.SpendCap
	Spent   float64   `json:"spent"`
	Reset   time.Time `json:"reset"`
	Held    bool      `json:"held,omitempty"`
	Unknown bool      `json:"unknown,omitempty"`
}

type moveJSON struct {
	Package string `json:"package"`
	// State is "" (built-in, never moved), "plugin", "back" or "failed";
	// a retired built-in's row is its plugin's, "plugin"
	State string `json:"state"`
	Error string `json:"error,omitempty"`
	// Why is a failed move's reason, which the page says in its language
	Why *provider.MoveWhy `json:"why,omitempty"`
}

// accessKeyJSON is a provider's account access key as the editor sees
// it: whose ("volcengine", "tencent"), the ID, and whether a Secret is
// saved, never the Secret.
type accessKeyJSON struct {
	Vendor    string `json:"vendor"`
	ID        string `json:"id"`
	SecretSet bool   `json:"secretSet"`
	// TokenSet is that an AWS access key has a session token saved, which
	// is never sent here either
	TokenSet bool `json:"tokenSet,omitempty"`
}

// stepPlanJSON: whether a StepFun provider's own platform sign-in is kept,
// and where and how the user gets one
type stepPlanJSON struct {
	Site        string `json:"site"`
	SignedIn    bool   `json:"signedIn"`
	URL         string `json:"url"`
	Bookmarklet string `json:"bookmarklet"`
	// Ended: the vendor has ended the kept sign-in, and a new one is asked
	// for (Baidu Qianfan's alone tells it)
	Ended bool `json:"ended,omitempty"`
	// KeyReads: the provider's key is told its Step Plan's windows
	// (provider.StepPlanByKey), so no sign-in is asked for
	KeyReads bool `json:"keyReads,omitempty"`
}

// qianwenPlanJSON: whether magpie has a sign-in to the Qwen AI platform
// for the provider, and its account
type qianwenPlanJSON struct {
	SignedIn bool   `json:"signedIn"`
	Account  string `json:"account,omitempty"`
}

type accountJSON struct {
	provider.Account
	Agent string `json:"agent"`     // the agent's id
	Name  string `json:"agentName"` // the agent's name, for "from Codex CLI's sign-in"
	Icon  string `json:"agentIcon"`
	// Logins are the agent's accounts magpie remembers, to switch between
	Logins []provider.Login `json:"logins,omitempty"`
	// Builtin is a plugin's provider id, for a plugin beside a built-in
	// subscription (cursor-plugin's cursor): its plan named as the built-in's
	Builtin string `json:"builtin,omitempty"`
	// WSL is the distro Claude Code runs in, for a Windows with none of its own
	WSL string `json:"wsl,omitempty"`
	// NoUsage: magpie reads none of these accounts' usage
	// (provider.UsageWithheld), so each row says why, not "No allowance
	// reported" (KorwinTeo on X)
	NoUsage bool `json:"noUsage,omitempty"`
	// agy-cli's: the account agy and the Antigravity app are really
	// signed in to, which its row is marked by (provider.MarkAgyOn, #1762)
	antigravity.SignIn
}

type providerAgent struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Icon    string `json:"icon"`
	Current bool   `json:"current"` // this agent is on one of this provider's models now
	Model   string `json:"model,omitempty"`
	Group   string `json:"group,omitempty"` // through this routing group, one of whose members it is
	// Hides are this provider's models (by model id) the agent's own model
	// list leaves out, set on the Agents page (provider.PicksOff): the
	// editor's model picks are every agent's, so it says which agent
	// doesn't show one it has ticked (Kylin_Cloud on X)
	Hides []string `json:"hides,omitempty"`
}

type presetJSON struct {
	provider.PresetDef
	Added bool `json:"added"`
	// ZhipuTeam: a key of it may be on a team's GLM Coding Plan, whose
	// organization and project the editor offers to take
	ZhipuTeam bool `json:"zhipuTeam,omitempty"`
	// AccessKey: a plan whose windows are read with the account's access
	// key (Volcengine Ark's, Tencent Cloud's Token Plan 企业版), which the
	// editor offers to take; AccessKeyVendor whose, and AccessKeyRegions
	// the regions it is asked at when not all of them (presetAccessKey)
	AccessKey        bool     `json:"accessKey,omitempty"`
	AccessKeyVendor  string   `json:"accessKeyVendor,omitempty"`
	AccessKeyRegions []string `json:"accessKeyRegions,omitempty"`
	// Vertex: it is Google Vertex AI, whose editor asks for a Google Cloud
	// project and the Google credentials to sign with, not a key
	Vertex bool `json:"vertex,omitempty"`
	// OwnClient: its requests go as a client of the vendor's own
	// (provider.OwnClient), whatever User-Agent the agent gave
	OwnClient bool `json:"ownClient,omitempty"`
	// a partner's tagline by language, and the languages it is listed in
	Notes map[string]string `json:"notes,omitempty"`
	Langs []string          `json:"langs,omitempty"`
	// New: a partner listed since the add sheet last showed the partners,
	// and not added; the add button marks it
	New bool `json:"new,omitempty"`
}

// pluginPartnerJSON is a plugin's partner as the Plugins page lists it: its
// package, its name and logo, its tagline by language and the languages
// it is listed in, and its site (a usemagpie.ai/go link, siteHost the
// host it sends the browser to).
type pluginPartnerJSON struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Plugin   string            `json:"plugin"`
	Icon     string            `json:"icon,omitempty"`
	Notes    map[string]string `json:"notes,omitempty"`
	Langs    []string          `json:"langs,omitempty"`
	Website  string            `json:"website,omitempty"`
	SiteHost string            `json:"siteHost,omitempty"`
	// New is a partner Discover hasn't shown the user yet, whose plugin
	// they don't have: Plugins in the sidebar says so (provider.PartnerNoticed)
	New bool `json:"new,omitempty"`
}

type gatewayJSON struct {
	URL     string   `json:"url"`
	LAN     bool     `json:"lan"`
	LANURLs []string `json:"lanURLs,omitempty"`
	// PublicURL is MAGPIE_PUBLIC_URL when it is among LANURLs: Connect
	// starts there until the user picks an address (#1551)
	PublicURL string `json:"publicURL,omitempty"`
	// PublicKind is gateway.URLKind's of PublicURL, which Connect and
	// the list above it name it by
	PublicKind string `json:"publicKind,omitempty"`
	// LANPublic are those of LANURLs at an internet address, which anyone
	// online reaches, not only this network
	LANPublic []string `json:"lanPublic,omitempty"`
	// Container: LANURLs are a container's own addresses, which other
	// devices, and containers on other Docker networks, can't reach: the
	// page offers the host's it was opened at first (lanShown)
	Container bool `json:"container,omitempty"`
	// ContainerHost: where other containers on this host reach the
	// gateway while magpie runs in one (gateway.ContainerHostURL)
	ContainerHost string `json:"containerHost,omitempty"`
	// LazyCat: a LazyCat app's domain, which only devices with LazyCat's
	// client reach; LazyCatBox: the box's LAN addresses are listed too
	LazyCat    string `json:"lazyCat,omitempty"`
	LazyCatBox bool   `json:"lazyCatBox,omitempty"`
	// OnNetwork: MAGPIE_ADDR puts it beyond loopback (a server, a Docker
	// image), so every caller is shown a gateway key, and LAN is true too:
	// callers from elsewhere, a container's host among them, need one
	OnNetwork bool `json:"onNetwork,omitempty"`
	Running   bool `json:"running"`
	Mine      bool `json:"mine"` // this process serves it
	// Paused: the user paused it (gatewaypause.go), and nothing serves it
	Paused bool `json:"paused,omitempty"`
	Window bool `json:"window"` // the magpie serving it shows its routing
	// Version is another magpie's, serving it, and Older says it is older
	// than this one: agents' requests are then sent as that version sends
	// them, without this one's fixes (#506)
	Version string `json:"version,omitempty"`
	Older   bool   `json:"older,omitempty"`
	// Pid and Serves are the serving magpie's own: which process it is and
	// how it was started, for the Routing page to name the one that is
	// routing (#2606)
	Pid    int            `json:"pid,omitempty"`
	Serves string         `json:"serves,omitempty"`
	Models int            `json:"models"`
	Calls  []gateway.Call `json:"calls"`
	// Lanes are the keys and accounts with requests out or waiting under
	// a limit on requests at once (#892), by provider#keyid or
	// provider@account
	Lanes   map[string]gateway.Lane `json:"lanes,omitempty"`
	Groups  []gwGroupJSON           `json:"groups"`  // the catalog's routing groups, listed before the models
	Archive archiveJSON             `json:"archive"` // the request archive's switch, and where it goes
}

// gwGroupJSON is a routing group as the Gateway view lists it.
type gwGroupJSON struct {
	ID        string   `json:"id"` // group/<id>, what a request names
	Name      string   `json:"name"`
	Icons     []string `json:"icons"`     // its providers', one each
	Providers []string `json:"providers"` // their names, in the group's order
	// what agents are told of it, as of a model: its reasoning levels,
	// whether it takes images (every member does) and the context and
	// output its members all hold
	Efforts []string `json:"efforts,omitempty"`
	Images  bool     `json:"images,omitempty"`
	Inputs  []string `json:"inputs,omitempty"` // video and audio, when one of its models takes them (provider.Entry.Inputs)
	Context int      `json:"context,omitempty"`
	Output  int      `json:"output,omitempty"`
	Members []string `json:"members,omitempty"` // the models it sends to, provider/model, in its order
	// Follows: whose window Context is, when not its largest model's:
	// "smallest" for a group that follows its smallest member, "own" for
	// one the user named a length for (provider.ContextSmallest), which
	// the row's tooltip says
	Follows string `json:"follows,omitempty"`
}

type excludedJSON struct {
	provider.Exclusion
	Name string `json:"agentName"`
	Icon string `json:"agentIcon"`
}

type providersJSON struct {
	Providers []providerJSON `json:"providers"`
	Presets   []presetJSON   `json:"presets"`
	// PluginPartners are the partners whose product is a plugin: the
	// Plugins page lists them first in Discover
	PluginPartners []pluginPartnerJSON `json:"pluginPartners,omitempty"`
	Excluded       []excludedJSON      `json:"excluded"` // sign-ins magpie found but will not share
	Gateway        gatewayJSON         `json:"gateway"`
	// Deciders are the decision models magpie offers, as a routing
	// group's pickers offer them (deciderRefs): a model's Effort is
	// decided by one of them
	Deciders []modelRef `json:"deciders"`
	// CodexDaemon is the account Codex's background app-server is still
	// signed in to after Codex was switched to another; "" when none is
	// left behind (provider.CodexDaemonStale).
	CodexDaemon string `json:"codexDaemon,omitempty"`
	// CodexApp is the account the Codex desktop app is still signed in to
	// after Codex was switched to another, until it is quit and opened
	// again (provider.CodexAppStale)
	CodexApp string `json:"codexApp,omitempty"`
	// CodexProjects says the open Codex app shows fewer projects than
	// Codex's accounts have, after a switch (provider.CodexAppProjectsShort)
	CodexProjects bool `json:"codexProjects,omitempty"`
	// Plugins are the providers the plugins sign in to, for the add sheet
	Plugins []pluginSubJSON `json:"plugins"`
	// OnPlugins are the built-in subscriptions moved onto their plugins,
	// which the add sheet offers as the plugin's alone
	OnPlugins []string `json:"onPlugins,omitempty"`
	// Movable are the built-in subscriptions a community plugin can run,
	// deprecated in magpie itself: the add sheet marks them so
	Movable []string `json:"movable,omitempty"`
	// ProviderGroups are the user's own groups of this list (#7230,
	// provider_groups.go), for the page to draw it in them; nothing else here
	// follows them
	ProviderGroups []settings.ProviderGroup `json:"providerGroups,omitempty"`
	// ProviderUngroupedAt and ProviderUngroupedFolded are where among them
	// the page draws the providers in none, and that header folded
	ProviderUngroupedAt     *int `json:"providerUngroupedAt,omitempty"`
	ProviderUngroupedFolded bool `json:"providerUngroupedFolded,omitempty"`
	// MovesTo is the plugin each of them goes to, for the add sheet's
	// offer to install it before signing in
	MovesTo map[string]string `json:"movesTo,omitempty"`
	// NoNew are the ones whose plugin magpie gives to nobody new
	// (plugin.WithdrawnOf): the add sheet offers one only to a user who
	// still has its accounts
	NoNew []string `json:"noNew,omitempty"`
	// Unmoved are the retired built-ins whose accounts haven't moved onto
	// their plugins yet, served by nothing until they do, with why
	Unmoved []provider.MoveCandidate `json:"unmoved,omitempty"`
	// Withdrawn are the plugins this magpie still has on that magpie gives
	// to nobody new, for the page to say the risk and what to use instead
	Withdrawn []withdrawnJSON `json:"withdrawn,omitempty"`
	// AgyMove are the withdrawn Antigravity plugin's accounts (by email)
	// that Antigravity (local agy CLI) can take as they are, which it
	// doesn't have yet (provider.MoveToAgy), and AgyMoved what moving
	// them did, account by account
	AgyMove  []string                   `json:"agyMove,omitempty"`
	AgyMoved []provider.ImportedAccount `json:"agyMoved,omitempty"`
	// Moved is the agents the change moved off models it stopped serving
	// (agent.Reseat), for the page to say so.
	Moved []struct{} `json:"moved,omitempty"`
	// AgyPick is what became of a pick of agy's account something running
	// held back: made around the idle Antigravity app, or kept to be made
	// once it has finished (provider.SwitchLoginHow)
	AgyPick *antigravity.Pick `json:"agyPick,omitempty"`
	// SignedOut is what became of the vendor's side of the account a
	// forget signed out (provider.SignOutLogin): ended there, or why not
	SignedOut *provider.Revocation `json:"signedOut,omitempty"`
	// Placed names the region of its preset a provider saved was moved to,
	// its key refused where it was and taken there (MoveToKeyPlace).
	Placed string `json:"placed,omitempty"`
	// Added and Had: of the keys pasted at once (keys/import), how many
	// were new and how many the provider had already.
	Added int `json:"added,omitempty"`
	Had   int `json:"had,omitempty"`
	// Removed: of the keys removed at once (keys/remove-many), how many.
	Removed int `json:"removed,omitempty"`
	// Unremoved: of the providers removed at once (providers/delete), the
	// ones left, each with why
	Unremoved []unremovedJSON `json:"unremoved,omitempty"`
	// FileError is why providers.json can't be read (provider.FileError):
	// the page says so over what is listed, which is then the signed-in
	// accounts alone, never "add your first provider".
	FileError string `json:"fileError,omitempty"`
	// Fetching: accounts' lists are still being asked for
	// (provider.FetchingNew); the page asks again until they are in
	Fetching bool `json:"fetching,omitempty"`
}

// unremovedJSON is a provider providers/delete couldn't remove, and why.
type unremovedJSON struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

// agentUse is what an agent is on now: read once for the page, not again
// for each provider (reading it may ask the agent itself, as Alma's does).
type agentUse struct {
	ID, Name, Icon string
	pid, model     string
	group          provider.Group
	members        []provider.Member
	inGroup        bool
	// off is the agent's own model list's picks (provider.PicksOff), nil
	// when it leaves nothing out, or another agent sharing its list (a WSL
	// one, an omp profile) says it already. The models turned off for
	// every agent on the Gateway page aren't among them: each agent would
	// name each one, so the editor's line would list every agent
	off func(id string) bool
}

// withdrawnJSON is a withdrawn plugin the page names. Beside is set when
// the plugin to use instead is on and signed in with every account the
// withdrawn one has: nothing is left to move, so the page offers to turn
// the withdrawn one off rather than to use what is in use already (a
// user signed in to agy-cli was still told to use it).
type withdrawnJSON struct {
	plugin.Withdrawal
	Beside bool `json:"beside,omitempty"`
}

// agentChoiceJSON is an account or key an agent may be set to use
// (provider.SetAgentAccount), by its id and the name it is shown by.
type agentChoiceJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
