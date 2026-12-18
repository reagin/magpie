// Package provider holds the model vendors magpie can reach: where each one
// lives, which protocols it speaks, the API key the user typed in, and which
// of its models should show up in the agents' pickers.
//
// Provider keys are never read from environment variables. A provider is
// exactly what the user entered, kept in ~/.config/magpie/providers.json
// (mode 0600).
package provider

import (
	"net"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/antigravity"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/workbuddy"
)

// Protocol is a wire API magpie can speak to an upstream.
type Protocol string

const (
	Chat      Protocol = "chat"      // OpenAI Chat Completions
	Responses Protocol = "responses" // OpenAI Responses
	Anthropic Protocol = "anthropic" // Anthropic Messages
	Gemini    Protocol = "gemini"    // Google Gemini's generateContent: served to clients; spoken upstream at a custom provider's Gemini URL, Vertex AI and Factory's generate route
)

// Protocols in the order magpie prefers them when it has to translate.
var Protocols = []Protocol{Chat, Responses, Anthropic}

// Provider is one configured vendor.
type Provider struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Was are ids the provider had before it was renamed (see Rename):
	// a model still picked by one of them reaches it.
	Was []string `json:"was,omitempty"`
	// Gave are ids it had that another provider took after it (a rename
	// onto one, a provider added under one), each with when: the calls
	// recorded under such an id before then were this one's (Renames).
	Gave []Gave `json:"gave,omitempty"`
	Icon string `json:"icon,omitempty"`
	// IconFrom is the picture's address a custom provider's Icon was
	// fetched from in its editor, shown there again (hoobnn): only a
	// record, never fetched again
	IconFrom string `json:"iconFrom,omitempty"`
	Preset   string `json:"preset,omitempty"` // preset this was created from, if any
	Key      string `json:"key"`              // API key, as typed by the user

	// AccessKeyID and SecretAccessKey are a Volcengine account's access
	// key (TakesVolcAccessKey), what Ark tells its Coding or Agent Plan's
	// windows to (volcengine_usage.go), or a Tencent Cloud account's API
	// key, its SecretId and SecretKey (TakesTencentAccessKey), what TokenHub
	// tells Token Plan 企业版's usage to (tencent_usage.go), or an Alibaba
	// Cloud account's AccessKey ID and Secret (TakesAlibabaAccessKey), what
	// its console tells a Token Plan's usage to (alibaba_usage.go); not the plan's
	// inference key in Key. On Amazon Bedrock they are an AWS access key,
	// which signs its requests (SigV4) in place of a Bedrock API key
	// (SignsWithAccessKey, #7687), with SessionToken a temporary one's.
	// They are kept, backed up and synced as the keys are: the Secret and
	// the token are never sent to the GUI, and a backup without keys has none.
	AccessKeyID     string `json:"accessKeyID,omitempty"`
	SecretAccessKey string `json:"secretAccessKey,omitempty"`
	SessionToken    string `json:"sessionToken,omitempty"`
	// KeyAccessKeys is, by KeyID, the Volcengine access key of the account
	// a key belongs to, where it isn't AccessKeyID's (keys of several
	// accounts in one provider): that key's plan is read with it, on a
	// card of its own (see key_access_key.go). A key not in it is read
	// with the provider's. Kept, backed up and synced as AccessKeyID is.
	KeyAccessKeys map[string]KeyAccessKey `json:"keyAccessKeys,omitempty"`

	// KeyName names the key in use, and Keys are the provider's other
	// accounts: keys saved to switch to (see keys.go).
	KeyName string       `json:"keyName,omitempty"`
	Keys    []KeyAccount `json:"keys,omitempty"`
	// KeyProtocol, when set, is the one protocol the first key is good
	// for: a relay that hands out one key for Anthropic and another for
	// OpenAI (see KeyAccount.Protocol).
	KeyProtocol Protocol `json:"keyProtocol,omitempty"`
	// KeyWeight is the first key's weight (see KeyAccount.Weight).
	KeyWeight int `json:"keyWeight,omitempty"`
	// KeyPlan is the first key's plan (see KeyAccount.Plan).
	KeyPlan string `json:"keyPlan,omitempty"`

	// Base URLs, one per protocol the vendor serves natively. magpie appends
	// the usual paths: chat/responses bases end in /v1 (OpenAI style),
	// the Anthropic base is the root (what ANTHROPIC_BASE_URL takes).
	Chat      string `json:"chat,omitempty"`
	Responses string `json:"responses,omitempty"`
	Anthropic string `json:"anthropic,omitempty"`
	// Gemini is the base of Google's Gemini API, or of one that answers as
	// it does (…/v1beta): models/{model}:streamGenerateContent is asked
	// under it, with the key in x-goog-api-key, and models under it lists
	// them (#1346). A relay's, at a host that isn't Google's, is given the
	// model in the body too and the key as a Bearer token when it refuses
	// x-goog-api-key (GeminiRelay, gemini_relay.go, #9764).
	Gemini string `json:"gemini,omitempty"`
	// GeminiFilled is that magpie filled Gemini in once, for a provider
	// at AI Studio's OpenAI-compatible URL (aiStudioNative): a Gemini URL
	// the user cleared after that stays empty.
	GeminiFilled bool `json:"geminiFilled,omitempty"`
	// Decide is the base of a decision API (TypeSafe's System One, which
	// Jev answers), for routing groups' choices of model and effort. The
	// provider may also serve conversations on the other endpoints.
	Decide string `json:"decide,omitempty"`
	// BaseAPI is the API the user gave a custom provider's Base URL as,
	// in its editor: "chat", "responses", "anthropic", "gemini" or "decide". The
	// editor shows that pick again, where it would otherwise show the
	// first API with a URL (01huadalang: Responses picked and saved came
	// back as OpenAI compatible). Requests go by which URLs are set.
	BaseAPI string `json:"baseAPI,omitempty"`

	// Fallback is where a request goes when this provider can't take it —
	// out of quota, rate limited, overloaded or down — before any of the
	// reply has been sent: models as agents pick them (provider/model),
	// tried in order.
	Fallback []string `json:"fallback,omitempty"`
	// alone is set on the copy the gateway routes a request that must stay
	// on this provider (Alone): no fallback, its own or settings', is
	// tried for it
	alone bool

	// Routing is how requests spread over the keys or accounts it has on:
	// "" smart, the first while it has quota to spare, then whichever has
	// the most; "order" in order, the next one only when the one before
	// can't take it; "rotate" each in turn; "usage" the least used first;
	// "pace" the one with the most remaining allowance per hour until
	// its window resets first, so less allowance is lost at reset.
	// The window can be shorter than a week. "weight" by each key's
	// weight, a key with 3 taking three requests to one with 1's.
	// "drain" one until it is used up, then the next, which keeps them
	// when an earlier one renews (routes.Drain). "pace-drain" picks as
	// "pace" does and then stays on it as "drain" does until it is used
	// up (routes.PaceDrain). Whichever it is, one out
	// of credit, out of quota, rate limited or failing is passed over for
	// as long as that lasts.
	Routing string `json:"routing,omitempty"`

	// Sink sends a key or account that a 429 rate limited while it still
	// had quota to the back of the order Routing gives (01huadalang): it
	// is tried again only after every one not rate limited since — so the
	// load goes round, rather than back to the first each time its rest
	// ends. Off, the default, it keeps its place. Not for "rotate", which
	// goes round already. See gateway.sink.
	Sink bool `json:"sink,omitempty"`

	// UseFirst puts its keys or accounts ahead of the other providers'
	// where Smart weighs them together: a group of several providers'
	// models (hzh_1119 on Discord: an OpenAI API key's monthly credit
	// spent before the ChatGPT subscription serving the same models). One
	// resting after a failure, out of credit or out of quota (a 429
	// insufficient_quota) is passed over as ever, and one all but used up
	// goes with the others that are. Off, the default, Smart goes as it
	// always has (routes.Seat.Lead).
	UseFirst bool `json:"useFirst,omitempty"`

	// NoStandIn keeps another model's request off it (sonnnnnnnnnnnna on
	// X): a request that went first to a provider not so marked, such as
	// a local uncensored model that is down or out of room, is never sent
	// on to it as a fallback or a routing group's next member, so text
	// written for that model can't get a vendor's account banned. One
	// that goes first to it, or to another provider so marked, still
	// moves on as ever. Off, the default, it stands in for any. See
	// gateway.standInsOut.
	NoStandIn bool `json:"noStandIn,omitempty"`

	// Affinity is how long a conversation stays with the key or account
	// that answered it, so the vendor's prompt cache it filled is read
	// again rather than lost (see Affinities): "" auto, "session",
	// "turn", "off", "strict".
	Affinity string `json:"affinity,omitempty"`

	// KeepLogin, on Codex's or Claude Code's subscription, keeps the agent
	// signed in to the account the user made first: magpie doesn't sign it
	// in to another when that one runs low or out (#524). The gateway still
	// spreads its requests over the accounts that are on, as Routing says.
	KeepLogin bool `json:"keepLogin,omitempty"`
	// KeepLoginAs, with KeepLogin, is the account the agent is kept signed
	// in to whichever is first in the order the gateway tries them: the one
	// the user uses the agent as, while the first is only the one whose
	// allowance is spent first (#524). Empty, it is the first.
	KeepLoginAs string `json:"keepLoginAs,omitempty"`
	// SwitchOnly, on Codex's subscription, has magpie only move Codex's
	// own sign-in (auth.json) to the next account with room and back:
	// Codex's requests then go straight to OpenAI, never through the
	// gateway for account failover, however many of its accounts are on
	// (#1907). On Claude's subscription it keeps the accounts to Claude
	// Code's own sign-in, which magpie still moves: the gateway serves no
	// request on them (KeptToAgent; myduso on Discord).
	SwitchOnly bool `json:"switchOnly,omitempty"`
	// RestartApp, on Codex's subscription, has magpie restart the Codex
	// app's own app-server for a change it makes by itself that the app
	// works without: the switch back once the account it moved off has
	// room (SwitchWhenSpent), and giving Codex its account back at the
	// reset. The ChatGPT app shows an ended app-server as an error and
	// relaunches (#4550), so it is off unless the user turns it on
	// (atom0964 on Discord); the app then stays on its account until it
	// is restarted, from the switch notice or by hand. A switch the user
	// makes, a Connect or Disconnect, and whatever leaves the app on a
	// used-up account (a switch off it, becoming its provider for it)
	// restart it either way: the app greys Send there (8b0132b3d).
	RestartApp bool `json:"restartApp,omitempty"`
	// AutoSwitch, under SwitchOnly, has magpie move Codex's own sign-in to
	// the next account with room (NextLogin), or sign agy in with
	// SwitchAgyWhenSpent. Codex defaults on for a configuration saved
	// before the choice existed; agy defaults off (#1908, #8542).
	AutoSwitch bool `json:"autoSwitch,omitempty"`
	// AutoSwitchSet distinguishes an explicit AutoSwitch choice from the
	// old Codex configuration that had no such choice. It is kept on this
	// computer with SwitchOnly, and lets false stay off after a restart.
	AutoSwitchSet bool `json:"autoSwitchSet,omitempty"`
	// KeepSelf, on a Remote magpie that turned out to be this magpie
	// (SelfAnswered), keeps it in routing anyway: left alone, such a
	// provider is left out (SelfLeftOut). It is this computer's own, as
	// sync's copy of the provider on the other computer points at a
	// magpie that is not that one (hanslin1666 on Discord).
	KeepSelf bool `json:"keepSelf,omitempty"`
	// ThisDevice keeps the provider on this computer: sync never sends it
	// out, and what another computer's sync brings neither replaces nor
	// removes it. For a local model that exists only here (treydtw on X).
	// A provider served on this computer's loopback is kept here without
	// it, unless SyncLocal (OnThisDevice).
	ThisDevice bool `json:"thisDevice,omitempty"`
	// SyncLocal syncs a provider served on loopback all the same: the user
	// turned Only on this device off for it (OnThisDevice).
	SyncLocal bool `json:"syncLocal,omitempty"`

	// MaxConcurrency is how many requests may be out at the vendor at once
	// on each of its keys or accounts (Discord, Lemon: a Codex account is
	// risk-controlled past five or six at once); the rest wait their turn,
	// in the order they came (see Concurrency). nil follows what a
	// plugin's provider says it takes, else none; 0 is no limit.
	MaxConcurrency *int `json:"maxConcurrency,omitempty"`
	// MaxAccounts is how many of its accounts or keys take requests at
	// the same time (01huadalang on Discord: ZCode's firewall blocks the
	// address that three of its accounts ask from at once, and two are
	// fine). Routing goes over the first that many it would ask, in its
	// order and not resting; the others wait as reserves until one of
	// those rests (out of quota, rate limited, failing). nil follows what
	// a plugin's provider says, else none; 0 is no limit (see AtOnce).
	MaxAccounts *int `json:"maxAccounts,omitempty"`
	// AccountConcurrency is, for one account or key, its own limit over
	// MaxConcurrency (#892): an account by its name in lower case, a key
	// by its KeyID; 0 there is no limit for it. One not in it takes the
	// provider's (see LaneLimit).
	AccountConcurrency map[string]int `json:"accountConcurrency,omitempty"`
	// AccountWeights is, for a subscription, each account's weight under
	// Weighted routing, by its name in lower case (rubbzha on X: a Max
	// account and a Pro one shared by how much more one allows); one not
	// in it weighs 1. A key's weight is its own (KeyAccount.Weight).
	AccountWeights map[string]int `json:"accountWeights,omitempty"`
	// QueueLimit is how many requests may wait for a slot of each key or
	// account at once (#892); one more is turned away as the queue being
	// full. 0 is no bound.
	QueueLimit int `json:"queueLimit,omitempty"`
	// QueueWait is how long, in seconds, a request waits for a slot before
	// it is turned away as having waited too long (#892). 0 waits as long
	// as it takes.
	QueueWait int `json:"queueWait,omitempty"`
	// NoQueue skips a full concurrency lane immediately. QueueLimit and
	// QueueWait are kept for when queueing is enabled again.
	NoQueue bool `json:"noQueue,omitempty"`
	// MaxRPM is how many requests a minute each of its keys or accounts
	// sends the vendor, over a rolling 60 seconds (coeo91 on Discord:
	// OpenRouter's free models take 20 a minute, which a limit at once
	// can't keep to); one more waits for room (see RPMLimit). 0 is no
	// limit.
	MaxRPM int `json:"maxRPM,omitempty"`
	// MaxSessions is how many conversations each of its keys or accounts
	// serves at once (gakiclin1 on X): one active there (a request in the
	// last 30 minutes) goes on, and a new one past it goes to another of
	// its accounts, or the model's fallbacks, refused when none can take
	// it (see SessionLimit). 0 is no limit.
	MaxSessions int `json:"maxSessions,omitempty"`
	// MaxImages is the most images one request to it may carry, by the
	// user's word: by model id, "*" for all its models (100milionseek's
	// and Coarena's APIs take 8 a request and refuse the ninth with 400,
	// #6849). The count is over the whole conversation, tool results
	// included. Past it the oldest images are left out, each replaced by
	// a line of text saying so, the latest user message's kept whole
	// (gateway.withinImageCap). None set leaves it to what a refusal that
	// names its cap teaches (gateway.imageCaps). See ImageCapOf.
	MaxImages map[string]int `json:"maxImages,omitempty"`
	// QuotaRest is how many minutes one of its keys sits out once the
	// vendor says it is out of its allowance without saying when it is
	// back (#1772: Ollama Cloud's weekly limit); 0 is the gateway's own
	// quarter of an hour. A time the vendor names stands over it.
	QuotaRest int `json:"quotaRest,omitempty"`
	// QuotaResetAt is the time of day a key of it out of its allowance is
	// back, when its vendor refuses for a day's allowance without saying
	// when (#2008: a free tier's "today's free-model token quota"): "08:00"
	// on this computer's clock, or "00:00+08:00" on the vendor's. Set, it
	// stands over QuotaRest; a time the vendor names stands over both.
	QuotaResetAt string `json:"quotaResetAt,omitempty"`
	// RestCap is the most, in minutes, one of its keys or accounts sits
	// out while it keeps failing or keeps being rate limited as soon as
	// its rest is over (#2008); 0 is the gateway's own, 10 minutes for a
	// failure and 30 for a rate limit. The vendor's own "try again in"
	// still stands over it. RestCapOff (-1): no rest at all after a
	// failure that says nothing of why, a rate limit's as the gateway's own.
	RestCap int `json:"restCap,omitempty"`
	// LimitRestOff keeps its keys and accounts asked when the vendor says
	// they are out of quota or answers 429 (zoecats on Discord: a local
	// aggregator says "quota exhausted" for a moment while it switches
	// upstreams, and a rest of half an hour held every request back until
	// magpie restarted). Off by default: such a refusal rests it as ever.
	LimitRestOff bool `json:"limitRestOff,omitempty"`
	// LimitRestCap is the most, in minutes, one of its keys or accounts
	// sits out once the vendor says it is out of quota or credit or rate
	// limited, a time the vendor names included: a relay's "resets in 7
	// days" on a key it serves again within the hour. 0, the default,
	// leaves it to what the vendor says and the gateway's own guesses.
	// RestCap is the most for a key that keeps failing; LimitRestOff no
	// rest for a limit at all.
	LimitRestCap int `json:"limitRestCap,omitempty"`
	// RetryInPlaceOff: a key or account of it that fails in a way that
	// may pass a moment later (a 429, a busy vendor, a dropped
	// connection) while nothing else is left to ask isn't asked again in
	// place after a pause, nor in the rounds of a group's patience: the
	// agent is told, or the group's other members are asked, for an agent
	// that retries or fails over by itself. Off, the default, it is asked
	// again as before.
	RetryInPlaceOff bool `json:"retryInPlaceOff,omitempty"`

	// PriceRate is what the provider charges against the official price
	// (ITea312, #819): a relay that bills 0.8× or 1.5× of it. It scales the
	// provider's list price, else its maker's, wherever a cost is counted;
	// a price the user set for one of its models stands as set. 0 is the
	// price as listed; at most three decimals (PriceRateOK).
	PriceRate float64 `json:"priceRate,omitempty"`
	// CountFree is the user's word that the provider costs them nothing
	// (jiabubu on Discord: ModelScope's free daily quota): every model of
	// it counts as free where routing weighs that, as a model its vendor
	// lists free does (FreeModel: Free first spends it first, Cheapest
	// weighs it at nothing). Prices and the costs Usage counts stay as
	// listed: it says what to spend first, not what a call cost.
	CountFree bool `json:"countFree,omitempty"`
	// Billing is the user's word on how the provider bills: BillingPlan
	// or BillingPAYG (EV_John_Liu on X); "" has magpie read it
	// (BillingKind). It only marks the provider on Providers and Routing.
	Billing string `json:"billing,omitempty"`
	// RateWindows are the time-of-day windows it bills at its own rate
	// (#2463): a peak at 2× or 3×, a discount off peak. The first window
	// that holds a call's time multiplies the price again, on top of
	// PriceRate; outside every window the price rate alone counts. At
	// most RateWindowsMax of them (CheckRateWindows).
	RateWindows []RateWindow `json:"rateWindows,omitempty"`

	// Headers are extra HTTP request headers sent to the vendor, as the user
	// typed them but for ${sessionId} and ${threadId} in a value, the
	// request's conversation ids (SentHeaders, conversation.go). They ride on every request magpie makes to a plain
	// key+URL provider — forwarded calls, connectivity tests, and model-list
	// fetches — applied after the auth headers, so the user can override those
	// when a gateway insists on a private scheme. Signed-in agent accounts
	// ignore them: their auth is the agent's own.
	Headers map[string]string `json:"headers,omitempty"`

	// ExtraBody are JSON fields added to the body of every request to the
	// vendor (#1604), filling in what the body lacks, or replacing it for a
	// name written "!name"; ${sessionId} and ${threadId} in a value are the
	// conversation's ids (extrabody.go, conversation.go). Signed-in agent accounts ignore it, as Headers.
	ExtraBody ExtraBody `json:"extraBody,omitempty"`

	// ReplyHeaders are headers of the vendor's reply passed on to the
	// agent, beside DefaultReplyHeaders, whatever their case (#4145): a
	// relay's own request id (X-Oneapi-Request-Id), for the agent's side
	// to match with the relay's logs. Streamed or whole, an error too, on
	// every API, translated or not; only the reply the agent is given
	// has its headers passed on. One magpie writes itself, or that would
	// act on magpie's address, never is (ReplyHeaderPassable).
	ReplyHeaders []string `json:"replyHeaders,omitempty"`

	// PassHeaders are headers of the agent's request passed on to the
	// vendor as it sent them, whatever their case (3jRzfF52Qx on X): a
	// value that changes per request or per client, which a fixed Header
	// can't give. The client's stands over a Header of the same name;
	// with none sent the Header goes. Every API, count_tokens, a group's
	// member, a plugin's fetch; a signed-in account's signing has the
	// last word. One that carries magpie's key or the connection's own
	// never is (RequestHeaderPassable).
	PassHeaders []string `json:"passHeaders,omitempty"`

	// Searches says the vendor answers a web search tool offered on its
	// Anthropic or Responses API by itself (web_search_20250305,
	// web_search): a relay in front of Anthropic's or OpenAI's API, which
	// magpie can't tell from its host. A request offering one then goes to
	// it as the client sent it, rather than given magpie's search (#359).
	Searches bool `json:"searches,omitempty"`

	// CodexAsSent has a request Codex sends on the Responses API go to it
	// as Codex sent it, its model name alone swapped: a relay that checks
	// it is Codex's own (#1758: "Codex 客户端请求特征无效", 10014), which
	// the shape magpie fits it to for another backend (Responses Lite's
	// additional_tools lifted into tools, the tool search as a function,
	// OpenAI-only fields left out) fails. Off, the default, keeps that
	// fitting, which a backend that isn't OpenAI's needs (#350).
	CodexAsSent bool `json:"codexAsSent,omitempty"`

	// ImageFilesOff, `image-files=off`, has DeepSeek's own API sent an
	// agent's inline images inline on every turn. By default each goes up
	// once through DeepSeek's Files API, for a day, and the turns name it
	// by its file id (gateway's deepseek_files.go, #5407).
	ImageFilesOff bool `json:"imageFilesOff,omitempty"`

	// Flex, `flex=on`, asks Volcengine Ark's pay as you go at its Flex
	// tier (在线推理（低优）, ArkFlexTier): service_tier "flex" goes in
	// every Chat, Responses and Messages request a key of it sends to
	// /api/v3, unless the request names a tier of its own. Its Coding and
	// Agent Plan keys go as before; they don't serve it (ark_flex.go,
	// gateway's ark_flex.go).
	Flex bool `json:"flex,omitempty"`

	// UpstreamProviders, on a Remote magpie, `upstream-providers=on`, names each
	// of its models in the agents' lists by the provider serving it on
	// the other magpie, the first in a chain of them: "Claude Sonnet 5 ·
	// Office › RelayA", whatever that magpie's own Provider in model names
	// is, so one model from two of its providers is told apart here
	// (lcc580 on X). Off, the default, names each as that magpie's list
	// does. The ids stay as they are: office/relaya/claude-sonnet-5.
	UpstreamProviders bool `json:"upstreamProviders,omitempty"`

	// PromptAsWritten, on Antigravity's subscription, has the system prompt
	// go to Google exactly as the agent wrote it. By default the few lines
	// Google answers with a 429 "Resource has been exhausted" whatever
	// quota is left (Claude Code's billing line, the Claude Agent SDK's
	// identity line, Codex's GPT-5 identity lines, Hermes Agent's earlier
	// default persona, oh-my-pi's RFC 2119 line) go reworded with the same
	// meaning, the billing line left out, which Google lets through and the
	// model reads the same (gateway's antigravityCloak). Set with `magpie provider set antigravity
	// prompt=as-written`; prompt=default turns it back.
	PromptAsWritten bool `json:"promptAsWritten,omitempty"`

	// AdditionalTools says the provider's Responses API takes an
	// additional_tools input item, as OpenAI's does: a deferred tool an
	// Anthropic client's tool search loaded goes to it in such an item
	// where the search loaded it, not in the top-level tools, which keeps
	// the prompt's cached prefix (#2660). OpenAI's own API and a ChatGPT
	// (Codex) account are sent one without it (#4738: the ChatGPT backend
	// takes the item where it was loaded, and its cache is kept); another
	// vendor isn't unless this is set, since xAI's turns the item away
	// (#350).
	AdditionalTools bool `json:"additionalTools,omitempty"`
	// AdditionalToolsOff, `additional-tools=off`, sends a loaded tool in
	// the top-level tools even where magpie's default would send the item.
	AdditionalToolsOff bool `json:"additionalToolsOff,omitempty"`

	// PassErrors, `errors=pass`, is the user's word that the client, not
	// magpie, deals with what the provider's errors say (ne9ko9 on
	// Discord): a request to it is asked once, its error goes to the
	// agent as it came (its status, and its body as written where the
	// agent's API is the provider's own, else in the agent's shape with
	// the vendor's type, code and words), nothing about it is inferred
	// (a prompt too long, a busy relay), it is not asked again in place
	// or of a fallback or a group's next member, and none of its keys
	// rests for it. Off, the default, magpie handles them. Only a provider
	// of a key takes it (TakesPassErrors).
	PassErrors bool `json:"passErrors,omitempty"`

	// StreamOff, `stream=off`, has magpie ask the provider for every reply
	// whole (Gemini's generateContent, `"stream": false` on the other
	// APIs), never streamed, and stream it to an agent that asked for a
	// stream itself (Jacknam23118929 on X: a relay's Gemini API answered
	// generateContent in 8.7s and left streamGenerateContent hanging with
	// nothing). Off, the default, a reply is asked streamed. Only a
	// provider of a key takes it (TakesStreamOff, AsksWhole). It is not
	// detected yet (#8226).
	StreamOff bool `json:"streamOff,omitempty"`

	// Patience is how many seconds more a request to this provider alone,
	// not through a group, may be kept once it has failed in a way that
	// passes (overloaded, unavailable, rate limited for a moment) and the
	// same-one retries are spent, as a group's Patience is (zoecats on
	// Discord): 0 keeps it PatienceDefault, PatienceOff hands the agent
	// the error at once, and it is at most PatienceLongest. Set with
	// `magpie provider set <id> patience=`; a group it is in keeps the
	// group's own.
	Patience int `json:"patience,omitempty"`

	// FirstToken is how many seconds a streamed reply of this provider
	// may take to its first content (text, reasoning or a tool call)
	// before its next key or account, or a routing group's next member,
	// is asked instead, nothing of it having reached the agent (GoForceX
	// on X), as a group's FirstToken does: from 1 to FirstTokenLongest, 0
	// for none of its own, which leaves its tries timed as before, by the
	// group they go through or not at all. Set, it is what its tries are
	// timed by in any group. The last one left is let go once and asked
	// again on a new connection, then waited for.
	FirstToken int `json:"firstToken,omitempty"`

	// Socket has a Responses API provider's turns go over the Responses
	// WebSocket magpie speaks to chatgpt.com (#5781, matrix0487 on
	// Discord): SocketAuto tries it and falls back to HTTP, and leaves the
	// host to HTTP for a while once it refuses the handshake, as
	// chatgpt.com is; SocketOn tries it every time and falls back without
	// that; SocketOff is HTTP alone. "", the default, is auto for ChatGPT
	// and OpenAI's HTTPS API, HTTP alone elsewhere (SocketMode). A provider
	// of a key with a Responses URL can opt in (TakesSocket).
	Socket string `json:"socket,omitempty"`

	// NativeCompaction has Codex's compaction_trigger go to the provider
	// as Codex sent it, and the compaction the provider writes back go to
	// Codex as it came (#1099), where magpie otherwise asks the model for
	// a summary and hands Codex that (its "magpie1:" compaction). Only a
	// provider whose wire carries it takes it (CarriesCompaction): a
	// Responses API (Sub2API, a remote magpie), a ChatGPT account, GitHub
	// Copilot's GPT models. Such a compaction is sealed by the key or
	// account that wrote it, so its conversation stays there, or is
	// refused, never sent elsewhere to be dropped. Off, the default,
	// keeps magpie's summary.
	NativeCompaction bool `json:"nativeCompaction,omitempty"`

	// MagpieUserAgent has every request go to the vendor with magpie's own
	// User-Agent (magpie/<version>). Off, the default, a key+URL provider is
	// sent the User-Agent the agent gave (pi, opencode, Claude Code…) as it
	// gave it (#1851, nb5p on Discord): a coding plan that serves only
	// agents it names, or the user's own gateway behind magpie, knows them
	// by it. One the agent didn't give, and magpie's own requests, go as
	// magpie either way. A signed-in account, a plugin's and one that goes
	// as a client of its vendor's own keep the identity their signing
	// gives (see PassesUserAgent). The opt-in "passUserAgent" it replaces
	// is the default now, so a file that still says it reads the same.
	MagpieUserAgent bool `json:"magpieUserAgent,omitempty"`

	// PinUpstream, on the Cline API, has its DeepSeek models answered only
	// by DeepSeek's own API (White Immortal on Discord) and its GLM models
	// only by Z.ai's (sdytman on Discord): Cline routes a model through an
	// AI gateway that may serve it from any host, and the maker's own
	// keeps its prompt cache. Since 2026-11-06 Cline refuses the
	// providerOptions field that pinned all but glm-5.3-flash, so only
	// that model is pinned now (#5442); the saved value is kept as set.
	// See ClinePin.
	PinUpstream bool `json:"pinUpstream,omitempty"`

	// AuthHeader is which header the key goes in on a third-party
	// Anthropic API, which is sent both x-api-key and Authorization:
	// Bearer by default (AuthBoth). A vendor that refuses the two together
	// (Aloha on Discord: "x-api-key 和 Authorization 不可以同时存在") is
	// sent one, AuthXAPIKey or AuthBearer: picked in the editor, or
	// learned from that refusal (RetryOneAuth). Anthropic's, Bedrock's and
	// Azure's own APIs, which take x-api-key alone, ignore it.
	AuthHeader string `json:"authHeader,omitempty"`

	// Unredacted has requests to a provider go as the agent wrote them,
	// unmasked by Settings' redaction, which keeps secrets from vendors:
	// for a model on this machine or the local network (Ollama, LM Studio,
	// a vLLM box; lc on Discord). It is the user's word, not the
	// address's (AcMilan on Discord), on a subscription or a plugin's
	// provider too (isee1_1 on Discord): the editor cautions while it is
	// on for one not local, and a relay run locally, or Ollama's cloud
	// models, pass a request on to a vendor whatever the address. A
	// signed-in account keeps it with its model picks (withPicks). See
	// SkipsRedaction.
	Unredacted bool `json:"unredacted,omitempty"`

	// InsecureTLS has magpie take the certificate of the provider's own
	// HTTPS host as it is, unchecked (#2383, fangzhengjin: a vLLM on the
	// LAN, Ollama behind a self-signed cert). Only a provider the user
	// added takes it (TakesInsecureTLS), and only for the hosts of its own
	// base URLs (UncheckedHosts); see Via.
	InsecureTLS bool `json:"insecureTLS,omitempty"`

	// HTTP1 has magpie speak HTTP/1.1 to the provider's own hosts, never
	// HTTP/2 (kepner_53726 on Discord: a company gateway whose HTTP/2
	// connections broke mid-reply with "tls: bad record MAC" while
	// HTTP/1.1 to it held). A provider the user added and Remote magpie
	// take it (TakesHTTP1), for the hosts of their own base URLs
	// (UncheckedHosts); see Via.
	HTTP1 bool `json:"http1,omitempty"`

	// ClientCert and ClientKey are the PEM files of a client certificate
	// magpie shows the provider's own HTTPS hosts when they ask for one,
	// and ServerCA a PEM CA their certificate may be signed by beside the
	// system's roots (#5596, clxsh, and hhdaxia on X: Remote magpie to a
	// magpie at home behind an Nginx that requires a client certificate,
	// or one with `magpie mtls` on). Only a provider the user added, and
	// Remote magpie, takes them (TakesClientCert), for the hosts of its
	// own base URLs (UncheckedHosts), on every request made for it:
	// models, the connection test, requests, quotas; see Via.
	ClientCert string `json:"clientCert,omitempty"`
	ClientKey  string `json:"clientKey,omitempty"`
	ServerCA   string `json:"serverCA,omitempty"`

	// ServerPin is the SHA-256 (lower-case hex) of the one server
	// certificate its own HTTPS hosts are taken with, trusted as it is
	// (Zhangzhangi on X: a magpie at home on a domain of its own with a
	// self-signed certificate, which macOS calls not standards
	// compliant): the certificate's chain, name and dates aren't checked
	// there, and any other certificate is refused. "" checks them as
	// usual. Taken where TakesClientCert is; see Via and PeekServerCert.
	ServerPin string `json:"serverPin,omitempty"`

	// Resolve connects a host name of the provider's own base URLs to
	// the places listed, as curl's --resolve does (quantum_lsfc on X: a
	// managed network sends some domains to an internal L4 SNI gateway,
	// an IP in the base URL fails, and /etc/hosts can't be edited): only
	// the TCP connection moves, the URL's name stays for TLS and Host. A
	// place is an IP address (with a port if it has its own) or
	// "dns:<name>", looked up at each connection; they are tried in
	// order, and when none connects the name is dialled as usual. Not
	// used through a proxy, which connects to the name itself. Taken where
	// TakesResolve is; a plugin's requests are made by its host, which has
	// no way to be told. See netproxy.WithResolve and CheckResolve.
	Resolve map[string][]string `json:"resolve,omitempty"`
	// Addresses are the provider's other addresses: a Remote magpie's,
	// the same computer's magpie reached another way (evjohnicu on X: at
	// home its LAN address, from outside through Tailscale or EasyTier),
	// and those of one the user added with a base URL of their own, its
	// backup base URLs (acezan on Discord). A request goes to the one that
	// last answered first, and to the next when it takes no connection; an
	// answer, a refusal or a 5xx too, is the provider's own. A Remote
	// magpie's are each a root as the base URL is (remoteMagpieEndpoints);
	// a custom provider's are kept as typed and mapped onto its URLs when
	// asked (customRoots). Taken where TakesAddresses is. See
	// netproxy.WithFailover.
	Addresses []string `json:"addresses,omitempty"`

	// Proxy is the proxy magpie's requests to this provider go through
	// (#237: Codex through one, a vendor at home without): "" follows
	// the global one (Settings' Proxy, the environment's, the system's),
	// "direct" none, anything else the proxy's address (http://, https://,
	// socks5://; host:port means http). Signed-in accounts keep it too.
	Proxy string `json:"proxy,omitempty"`
	// AccountProxies is, for a provider holding several accounts or keys
	// (Codex's accounts, a relay's keys…), the proxy of each one that has
	// one of its own, as Proxy takes one: an account by its name in lower
	// case, a key by its KeyID. One not in it follows Proxy (see
	// ProxyChoice).
	AccountProxies map[string]string `json:"accountProxies,omitempty"`
	// AccountModels is, for a provider holding several accounts or keys,
	// the models each one the user narrowed serves, and no others (#474):
	// an account by its name in lower case, a key by its KeyID. One not in
	// it serves every model the provider does (see account_models.go).
	AccountModels map[string][]string `json:"accountModels,omitempty"`
	// AccountModelsAll is the keys, by KeyID, the user set back to every
	// model (All models, or `accountmodels` with none): a Fetch models
	// that ticks a key's own list for it (key_models_refresh.go) leaves
	// these as the user set them.
	AccountModelsAll map[string]bool `json:"accountModelsAll,omitempty"`
	// AccountModelsSeen is, for each account or key in AccountModels, the
	// models the provider listed when the user saved that list: what its
	// picker offered. A model in neither is one the vendor added since,
	// which the list never left out on purpose (see AccountServes). A list
	// saved before it was kept has none, and is read by release date.
	AccountModelsSeen map[string][]string `json:"accountModelsSeen,omitempty"`
	// AccountCaps is, for a subscription, the share (0.1–99.9, one decimal
	// place at most) of its usage windows each account the user capped is
	// used to at most, by its name in lower case: past it, routing takes
	// the account for used up until the window renews (see
	// account_caps.go). One not in it has no cap.
	AccountCaps map[string]float64 `json:"accountCaps,omitempty"`
	// AccountWindowCaps is, for a subscription, the share of each usage
	// window an account is used to at most where the user set one for that
	// window apart (willz on Discord), by the account's name in lower case
	// and then the window's WindowCapID: 0.1–99.9, or 100 for none on it. A
	// window not in it takes the account's AccountCaps.
	AccountWindowCaps map[string]map[string]float64 `json:"accountWindowCaps,omitempty"`
	// AccountWindowAmounts is, for a subscription, the fixed amount of a
	// window's own unit (credits, requests, tokens) an account is used to
	// at most where the user set one in place of a share (9won_25273 on
	// Discord), by account and window as AccountWindowCaps. A window has
	// one or the other.
	AccountWindowAmounts map[string]map[string]float64 `json:"accountWindowAmounts,omitempty"`
	// CapStop, for a subscription whose accounts are capped, ends there
	// (plugins#349): while every account is held at its cap, a request is
	// answered 429, as the vendor would, rather than sent on to Fallback.
	// Off, the default, a fallback takes it. See gateway.Server.plan.
	CapStop bool `json:"capStop,omitempty"`
	// CapCareful is a capped account's usage read again before a request
	// is sent near its cap, and the account held while its usage can't be
	// told (plugins#349): unknown is not spent. Off, the default, routing
	// goes by the last reading, read again each minute. See
	// gateway.carefulDoubt.
	CapCareful bool `json:"capCareful,omitempty"`
	// CapsPassed: the request being routed isn't held by the usage caps
	// the user set on accounts and keys (CapsOf is none), as Claude Code's
	// auto mode check isn't (gateway.capsPass): set by the gateway on the
	// copy it routes, and on the accounts and keys taken from it, never
	// saved. Credits and extra usage set not to be spent still hold.
	CapsPassed bool `json:"-"`
	// AccountNames is, for a subscription, the name the user gave each
	// account they named (#1515: a team's seats told apart by who holds
	// them, not by a masked email), by the account's name in lower case.
	// It is magpie's own: the vendor's or plugin's sign-in never sees it
	// (see account_names.go).
	AccountNames map[string]string `json:"accountNames,omitempty"`
	// KeySpendCaps is, for a provider of API keys, how much each key the
	// user capped may spend, in USD as the Usage page prices its calls (or
	// typed in yuan, its USD worked out at the rate then), a day, a month
	// or in all, by its KeyID: past it, routing takes the key for used up
	// until the period renews (see key_spend.go).
	KeySpendCaps map[string]SpendCap `json:"keySpendCaps,omitempty"`
	// Budgets is, for a provider of API keys, how much the whole provider
	// may spend a day, a week or a month, at most one a period, as the
	// Usage page prices its calls (#1410): past one, routing takes the
	// provider for used up until that period renews (see budget.go).
	Budgets []SpendCap `json:"budgets,omitempty"`
	// KeyOwnBalances is, for a provider of API keys whose vendor tells no
	// balance, what the user typed is left on each key, by its KeyID: the
	// key's card shows it less what magpie priced its calls at since
	// (see key_balance_own.go).
	KeyOwnBalances map[string]OwnBalance `json:"keyOwnBalances,omitempty"`
	// KeyPriceRates is, for a provider of API keys, the price rate of each
	// key that bills at its own (@tnt12231 on X: one relay, keys in groups
	// at 0.5× and 1.2×), by its KeyID. A key not in it bills at PriceRate
	// (see key_rate.go).
	KeyPriceRates map[string]float64 `json:"keyPriceRates,omitempty"`
	// TopUpRate is, for a relay built on sub2api, what one of its dollars
	// cost the user (@YIXIE233 on X: ¥7 for $100 is 0.07): each key's
	// group rate is read from the relay (key_rate_read.go) and the key
	// bills at that times this, unless it has a rate in KeyPriceRates.
	// 0 is none: no group rate is read.
	TopUpRate float64 `json:"topUpRate,omitempty"`
	// RateReadHours is, for a provider with a TopUpRate, how many hours a
	// key's read group rate stands before it is read again (@YIXIE233 on
	// X asked for 3), 1 to 168; 0 is the default, six.
	RateReadHours int `json:"rateReadHours,omitempty"`
	// KeyRateFactors is, for a provider with a TopUpRate, what each key's
	// read rate is multiplied by, by its KeyID (@YIXIE233 on X: groups of
	// one relay whose upstream caches differ cost 2-3x apart at the same
	// group rate). A key not in it has 1; a rate in KeyPriceRates is
	// never multiplied (see key_rate.go).
	KeyRateFactors map[string]float64 `json:"keyRateFactors,omitempty"`
	// EndpointPriceRates is, for a provider of API keys with two or more
	// APIs, the price rate calls on each API bill at, by the API (chat,
	// responses, anthropic, gemini; @iXerol on X: one router's key, its
	// OpenAI models on one rate and Google's on another). A key's own
	// rate in KeyPriceRates stands over it; an API not in it bills at the
	// key's read rate or PriceRate (see endpoint_rate.go).
	EndpointPriceRates map[string]float64 `json:"endpointPriceRates,omitempty"`
	// AgentAccounts is the account or key, by its id (AccountIDs), each
	// agent set to one uses alone, by the agent's id (nb5p on Discord: one
	// relay key for Claude Code, another for Codex); an agent not in it
	// uses every one (agent_accounts.go)
	AgentAccounts map[string]string `json:"agentAccounts,omitempty"`
	// zeroRate marks a PriceRate of 0 that is a rate, a free group's, not
	// the price as listed; set by atKeyRate alone
	zeroRate bool
	// keyPeak is the peak hours read with the key's rate (#7286), set by
	// atKeyRate alone when it prices at that rate
	keyPeak *keyRatePeak

	// BalanceURL, when set, is where the vendor tells what is left on a
	// key, asked with the key the way a chat request carries it; BalancePath
	// picks the amount out of the JSON reply (see balance.go). The vendors
	// magpie knows need neither.
	BalanceURL  string `json:"balanceURL,omitempty"`
	BalancePath string `json:"balancePath,omitempty"`
	// BalanceMethod is how BalanceURL is asked: "" (or GET), or POST with
	// no body, for an endpoint that answers only a POST (#2368). Any other
	// is refused when the balance is read (balanceMethodOf).
	BalanceMethod string `json:"balanceMethod,omitempty"`
	// QuotaGroups are the allowances the user named, each read from the
	// Balance URL's reply or a URL of its own and shown on the provider's
	// card as a window of its own (quota_groups.go): a month's total and
	// the overseas models' share of it, apart.
	QuotaGroups []QuotaGroup `json:"quotaGroups,omitempty"`
	// NoBalanceProbe turns off the look for a balance query on a relay
	// added with no Balance URL (balance_probe.go).
	NoBalanceProbe bool `json:"noBalanceProbe,omitempty"`
	// BalanceToken is what a vendor tells the whole account's balance to,
	// where a key is told only what is left on itself: AiHubMix's system
	// access token, or a new-api relay's for its /api/user/self named in
	// BalanceURL (see TakesBalanceToken). It is asked with nothing else but
	// the provider's headers, when the endpoint is one named.
	BalanceToken string `json:"balanceToken,omitempty"`
	// KeyBalanceAuth is, by KeyID, the access token and user id of the
	// account a key belongs to, where it isn't BalanceToken's (keys of two
	// accounts at one relay): that key's balance is asked with them (see
	// key_balance_auth.go). A key not in it is asked as the provider says.
	KeyBalanceAuth map[string]KeyBalanceAuth `json:"keyBalanceAuth,omitempty"`
	// ZhipuTeam, for a Zhipu or Z.ai key on a team's GLM Coding Plan, is
	// the team's organization and project, from the BigModel console: the
	// team's windows are told to the key only with them (see
	// zhipuKeyTeamWindows). nil for a key of the user's own plan.
	ZhipuTeam *ZhipuTeam `json:"zhipuTeam,omitempty"`
	// Vertex, for a Google Vertex AI provider, is the project and location
	// its requests go to and the Google credentials that sign them, in
	// place of a key (see vertex.go).
	Vertex *Vertex `json:"vertex,omitempty"`

	// ModelsURL, when set, is where the vendor lists its models, for one
	// that lists them away from the base URL requests go to (Xiaomi MiMo's
	// plans are served at their own hosts, the list at api.xiaomimimo.com).
	ModelsURL string `json:"modelsURL,omitempty"`
	// MediaURL, when set, is the root the vendor's images and videos APIs
	// are under, for one that serves them away from its chat URL (a relay
	// with chat at /v1 and Volcengine Ark's images and video tasks at /v3;
	// chenxiang on Discord): <MediaURL>/images/generations, and
	// <MediaURL>/contents/generations/tasks or <MediaURL>/videos. Empty,
	// they are under the chat URL, as before (MediaBase).
	MediaURL string `json:"mediaURL,omitempty"`
	// MediaAPI is the format images and videos are asked in: "" for
	// auto (Volcengine Ark's at an ark.*.volces.com host, else OpenAI's),
	// MediaOpenAI or MediaArk as the user picked. A relay's host never
	// makes it Ark.
	MediaAPI string `json:"mediaAPI,omitempty"`
	// ListOff is the editor's Fetch the model list unticked (axelburks on
	// Discord): the vendor's list is never asked for, by a Fetch, a
	// Refresh, a test or a schedule, and the models served are the ids the
	// user added alone, not models.dev's nor a list fetched before. For a
	// vendor whose list names models by ids that can't be asked for
	// (Volcengine Ark's, where each is asked by an endpoint id the user
	// made). A key's provider only (ListsOff).
	ListOff bool `json:"listOff,omitempty"`

	// Models the user chose to expose. Empty means "the preset's picks, or
	// everything the vendor lists when that list is short" — unless NoModels.
	Models []string `json:"models,omitempty"`
	// NoModels is the user's Select none (#1818): with no Models picked,
	// none of its models are served — not to agents, not to any routing
	// group, not by a "provider/model" id — while its balance and usage
	// are still read and shown. Without it, no picks is the vendor's list
	// as ever, so a file saved before it reads as it did. A pick clears it.
	NoModels bool `json:"noModels,omitempty"`
	// BestInFamily is the editor's Best in family (Steven on Discord): with
	// no Models picked, of the vendor's list only the newest model of each
	// family is served (catalog.BestInFamily), so Opus 5.6, once listed,
	// takes Opus 5.5's place by itself. A request that names another of its
	// models is still served: no box was left unticked (Unticked). A
	// pick or Select none clears it (normalize); a file without it reads as
	// the vendor's list, as before.
	BestInFamily bool `json:"bestInFamily,omitempty"`
	// FreeOnly is the editor's Free only (niuniu_8964 on X): with no
	// Models picked, of the vendor's list only the models it marks free are
	// served (ListsFree: the editor's FREE badge), every one of them, so a
	// model OpenRouter lists as :free later is served, and one it stops
	// giving away leaves, with nothing saved; its list is fetched again
	// every LiveFilterEvery unless the user set a RefreshEvery. A pick,
	// Select none or Best in family clears it (normalize); a file without
	// it reads as the vendor's list, as before.
	FreeOnly bool `json:"freeOnly,omitempty"`
	// PickedFrom are the models the vendor listed when Models were saved: one
	// listed since is served beside picks that held every one listed then
	// (withNewlyListed), and one listed then and left unpicked stays out.
	PickedFrom []string `json:"pickedFrom,omitempty"`
	// Delisted are picks the provider's list stopped listing (dropGonePicks):
	// out of Models, so not served, until a list has them again, when they
	// go back among the picks (relistPicks). A plugin's list shrinks for a
	// while and comes back (多喝热水 on Discord: Our Free Model lists its
	// account channels' models only once its service has read them after a
	// restart, and a free pool it finds down leaves its list until it is
	// up), and the user's picks came back with it no more. Every save keeps
	// it but for what it picks again; Select none clears it.
	Delisted []string `json:"delisted,omitempty"`
	// DelistedAt is when the list left out the last pick still in Models,
	// so that every pick is in Delisted: none is served until then and
	// pickWait after it (waitsForPicks), and the list is served as if none
	// were picked from then on. A vendor takes a model off for good too:
	// WorkBuddy AI's free deepseek-v4.1-flash, a Free plan account's one
	// pick, left its list for hy3, and the account was served none
	// (maxleebeta on Discord). Zero, while some pick is still in Models, or
	// for picks set aside before it was kept.
	DelistedAt time.Time `json:"delistedAt,omitzero"`
	// RefreshEvery, for a provider of the user's own, is how often the
	// gateway fetches its model list by itself ("6h", "1d"; none, only when
	// asked), as Fetch models does (#2135). See autolist.go.
	RefreshEvery string `json:"refreshEvery,omitempty"`
	// AutoInclude are patterns over a model's id (a glob with *, or a
	// regular expression after "re:"): a model a fetch newly lists that one
	// matches joins Models, beside the picks already there (#2135).
	AutoInclude []string `json:"autoInclude,omitempty"`
	// Unlisted keeps the provider's own models out of the list agents see:
	// it serves only through the routing groups it is in, and by its
	// "provider/model" ids.
	Unlisted bool `json:"unlisted,omitempty"`
	// HiddenDrawers are the provider's image models the user unticked in
	// its editor (321sssrt on X: an OpenAI key lists a dozen): left out of
	// every list one is picked from (Settings › Models › Images, another magpie's
	// list, Aside's) and of Automatic's choice, as an unticked chat model
	// is left out of the agents' lists. A deny list beside Models, not in
	// it: Models is what agents chat with, empty meaning the vendor's list,
	// so an image model put there would be offered to chat with, and
	// hiding one would mean picking every chat model. A request that names
	// one still draws with it, and so does the one Settings › Models › Images
	// names: a hidden pick is shown as picked, and said to be hidden.
	HiddenDrawers []string `json:"hiddenDrawers,omitempty"`
	// HiddenVideomakers are its video models unticked in its editor, as
	// HiddenDrawers are its image models (axelburks on Discord: a
	// Volcengine Ark key lists a dozen Seedance models): left out of
	// what lists video models to pick from (generate_video's, another
	// magpie's, /v1/models' ?kind=video) and of Automatic's choice. A
	// request that names one still makes its video.
	HiddenVideomakers []string `json:"hiddenVideomakers,omitempty"`
	// HiddenAPIModels are its embedding, rerank, speech-to-text and
	// text-to-speech models unticked in its editor, as HiddenDrawers are
	// its image models (南京最清纯 on Discord: Qwen (China)'s embedding
	// models looked unticked and couldn't be ticked): left out of what
	// lists them to pick from (/v1/models' ?kind=embedding, rerank,
	// speech and transcription, another magpie's, Settings › Models ›
	// Speech) and of Speech's Automatic. A request that names one is
	// still served. One list for the four kinds: a model id is of one.
	HiddenAPIModels []string `json:"hiddenApiModels,omitempty"`
	// Off switches the provider off without removing it: its keys and
	// settings stay, but agents aren't given its models, no request,
	// routing group or fallback goes to it, and its balance isn't asked,
	// until it is switched on again (#163) — for a key out of quota.
	Off bool `json:"off,omitempty"`
	// Contexts is how long a request the user says a model takes, in
	// tokens, over what the vendor or models.dev says: by model id, "*"
	// for all the provider's models. Agents are told it.
	Contexts map[string]int `json:"contexts,omitempty"`
	// Family is a tag the provider's models go by in which agents are
	// shown them (settings' Visible), with the provider's id.
	Family string `json:"family,omitempty"`

	Catalog string `json:"catalog,omitempty"` // models.dev id, for names and reasoning levels
	Website string `json:"website,omitempty"`
	KeysURL string `json:"keysUrl,omitempty"`

	// IconURL is a picture the vendor named in an import link, to be fetched
	// once the user confirms. It is only a carrier between parsing and that
	// fetch: Save drops it, so it never reaches providers.json.
	IconURL string `json:"iconUrl,omitempty"`

	// Hidden is set on an account the user removed from magpie; the
	// agent stays signed in, magpie just leaves it alone.
	Hidden bool `json:"hidden,omitempty"`
	// Quiet is set on a removed account whose "Add it back" line the user
	// dismissed: it is offered again only from the Add sheet (#116).
	Quiet bool `json:"quiet,omitempty"`
	// Tucked is set on a quiet one the user hid from the Add sheet too:
	// it is listed there only behind "Show N hidden", or when searched
	// for by name (#116).
	Tucked bool `json:"tucked,omitempty"`
	// Forgot is set on a removed account the user signed out of magpie
	// while its agent stays signed in, which magpie never signs out
	// (Claude Code): it is no longer listed among the removed, and stays
	// hidden until it is added back by a new sign-in (ikunbots on X).
	Forgot bool `json:"forgot,omitempty"`

	// Account is set when the provider is an agent the user signed in to
	// (see account.go); it is derived, never stored.
	Account *Account `json:"-"`

	// keyView is set on p.WithKey(k): p as that one key is asked with,
	// at its plan, whose keys no longer tell plans apart (plansMixed)
	keyView bool
}

type file struct {
	Providers []Provider `json:"providers"`
	Groups    []Group    `json:"groups,omitempty"`
	// Searches are the web search APIs a model's search goes to when no
	// provider can search (see search_api.go).
	Searches []SearchAPI `json:"searches,omitempty"`
	// SearchesSet: Searches has held a search API, so an empty one is the
	// user's (they removed the last); magpie adds none of its own then
	// (AdoptSignedInSearch). Kept from the read on, whatever is stored.
	SearchesSet bool `json:"searchesSet,omitempty"`
	// SearchesCarried are the withdrawn plugins' search APIs whose
	// successor's API magpie put beside them once (carrySearch), so one
	// the user removes after that stays removed.
	SearchesCarried []string `json:"searchesCarried,omitempty"`
	// QuietSearchesDropped: the search APIs of a provider that acts only
	// when asked that magpie had put on the list itself were taken off,
	// once (dropQuietSearches); one the user adds after stays.
	QuietSearchesDropped bool `json:"quietSearchesDropped,omitempty"`
	// AutoGroups: the user turned on the groups magpie finds on its own
	// (SetAutoGroups). Off, as it is unless set, only the groups they made
	// or changed are there.
	AutoGroups bool `json:"autoGroups,omitempty"`
	// AutoGroupSkip are the providers, by id, the user keeps out of the
	// groups magpie finds (SetAutoGroupSkip; chenxiang0010 on Discord):
	// their models are in none, so a model only one other provider serves
	// is no group. The groups the user made or changed keep them.
	AutoGroupSkip []string `json:"autoGroupSkip,omitempty"`
	// AutoGroupsOfOne: the user asked for a group of a model only one
	// provider serves too (SetAutoGroupsOfOne; realLemonawa on X), so
	// auto/<model> is there before a second provider lists it and stays
	// when one goes. Off, as it is unless set, a found group is a model
	// two or more providers serve.
	AutoGroupsOfOne bool `json:"autoGroupsOfOne,omitempty"`
	// Order is the order the user put the providers in on the Providers
	// tab (#499), by id; one not in it follows those that are, in the
	// order it was added (see SetOrder).
	Order []string `json:"order,omitempty"`
	// GroupOrder is the order the user put the routing groups in on the
	// Routing page (#779), by id, found ones among them; one not in it
	// follows those that are (see SetGroupOrder).
	GroupOrder []string `json:"groupOrder,omitempty"`
	// PluginLeft are the picks of a removed plugin's providers, set aside
	// when it was removed and put back when it is added again (#2057; see
	// plugin_left.go).
	PluginLeft []LeftRecord `json:"pluginLeft,omitempty"`
	// Deleted are the providers the user deleted, so the calls made to
	// one stay its own when another is added under its id (Renames).
	Deleted []Deleted `json:"deleted,omitempty"`
}

// accountIDs are the ids of the subscriptions magpie can list (account.go).
var accountIDs = []string{"antigravity", "claude", "codex", CommandCodePlanID, "copilot", "cursor", "devin", "factory", "gemini", "grok", "kiro", MiMoID, ChatGPTAPIID, "qoder", QoderCNID, "workbuddy", workbuddy.AIID, "zcode", "zed"}

// keyOptional is true for a server on this computer or on the user's own
// network — a local model, a company's internal relay at a LAN address —
// which often takes no key. A keyless Codex relay at 192.168.x.x:8080 was
// left out of a CC Switch import ("it has no API key") and couldn't be
// saved by hand, while the same server at 127.0.0.1 could.
func keyOptional(p Provider) bool {
	if pr := Preset(p.Preset); pr != nil && pr.NoKey {
		return true
	}
	// Bedrock signed with an AWS access key in place of its API key (#7687)
	if p.SignsWithAccessKey() {
		return true
	}
	h := p.Host()
	if strings.HasPrefix(h, "localhost") || strings.HasPrefix(h, "127.0.0.1") || strings.HasPrefix(h, "0.0.0.0") {
		return true
	}
	return ownNetwork(h)
}

// cgnat is carrier-grade NAT's 100.64/10, where Tailscale puts its peers.
var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// ownNetwork is a host[:port] on the user's own network, read from the
// name alone (no lookup: Ready asks it often): a private, link-local,
// loopback or carrier-grade NAT address, or a .local name — what
// netproxy's onLAN sends around a proxy, without resolving names.
func ownNetwork(hostport string) bool {
	h := hostport
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		h = host
	}
	h = strings.ToLower(strings.TrimSuffix(strings.Trim(h, "[]"), "."))
	if strings.HasSuffix(h, ".local") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || cgnat.Contains(ip))
}

// Catalogs are the models.dev ids the provider's models are looked up in,
// first match wins: a gateway that resells several vendors names them all
// ("openai, deepseek").
func (p Provider) Catalogs() []string {
	return cleanList(strings.FieldsFunc(strings.ToLower(p.Catalog), func(r rune) bool { return r == ',' || r == ' ' }))
}

// Mask hides all but the ends of a secret.
func Mask(s string) string {
	if len(s) <= 8 {
		return strings.Repeat("•", len(s))
	}
	return s[:4] + "…" + s[len(s)-4:]
}

// Ready reports whether the provider can be used: it has a key, needs
// none, is a signed-in agent, or is Vertex AI at a project (whose
// credentials are read when a request is signed).
func (p Provider) Ready() bool {
	if p.IsVertex() {
		// signed with a Google token, at the address its project makes
		return p.vertexBase() != ""
	}
	return p.Account != nil || p.Key != "" || keyOptional(p)
}

// On is whether the provider takes requests: ready, not switched off,
// not kept to its agent's own sign-in (KeptToAgent) and not a Remote
// magpie that is this magpie (SelfLeftOut).
func (p Provider) On() bool { return p.Ready() && !p.Off && !p.KeptToAgent() && !p.SelfLeftOut() }

// KeptToAgent is whether the provider is Claude's subscription with
// SwitchOnly on: its accounts are Claude Code's own sign-in alone, which
// magpie moves to the next account with room and back, and the gateway
// sends no request to them, so none goes through Claude Code's SDK run,
// which spends more of the allowance than Claude Code's own sessions
// (myduso on Discord). Antigravity CLI's is the same (#1908): its
// accounts are agy's own sign-in, which magpie switches in the keyring
// (agy_switch.go). Codex's SwitchOnly only keeps failover out of its
// config.
func (p Provider) KeptToAgent() bool {
	if !p.SwitchOnly || p.Account == nil {
		return false
	}
	return p.ID == "claude" && p.Account.Agent == "claude" || p.ID == antigravity.CLIID && p.IsPlugin()
}

// KeptAgentName is the agent whose own sign-in a provider KeptToAgent is
// kept to, as a message names it.
func (p Provider) KeptAgentName() string {
	if p.ID == antigravity.CLIID {
		return "agy"
	}
	return "Claude Code"
}

// SetOff switches a provider off, or on again (see Provider.Off). Saving
// it brings the model lists written into agents' files up to date.
func SetOff(id string, off bool) error {
	p, err := Find(id)
	if err != nil {
		return err
	}
	p.Off = off
	return Save(*p)
}

// SwitchedOff is the provider switched off in magpie that a model id
// names: as "provider/model", or a model only switched-off providers list.
// A request for it is refused as that, not as a model magpie doesn't know.
func SwitchedOff(id string) (Provider, bool) {
	id = strings.TrimSuffix(strings.TrimSpace(id), "[1m]")
	if pid, _, ok := strings.Cut(id, "/"); ok {
		if p, err := Find(pid); err == nil && (p.Off || p.KeptToAgent() || p.SelfLeftOut()) {
			return *p, true
		}
	}
	for _, p := range All() {
		if !p.Off && !p.KeptToAgent() && !p.SelfLeftOut() || !p.Ready() {
			continue
		}
		if slices.ContainsFunc(p.Exposed(), func(m catalog.Model) bool { return m.ID == id }) {
			return p, true
		}
	}
	return Provider{}, false
}
