package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/usage"
)

// providerRequest is what POST /api/provider/{action} is sent: the
// provider, and beside it what a save changes only when it is sent.
type providerRequest struct {
	provider.Provider
	// Proxy is the proxy its requests go through (#237), "" to
	// follow the global one; a save that leaves it out keeps it
	Proxy *string `json:"proxy"`
	// InsecureTLS is whether the certificate of its own HTTPS
	// host is taken unchecked (#2383); a save that leaves it out
	// keeps it
	InsecureTLS *bool `json:"insecureTLS"`
	// ClientCert, ClientKey and ServerCA are the PEM files of a
	// client certificate it shows and a CA its server may be
	// signed by (#5596, provider.ClientCert); a save that leaves
	// them out keeps them
	ClientCert *string `json:"clientCert"`
	ClientKey  *string `json:"clientKey"`
	ServerCA   *string `json:"serverCA"`
	// ServerPin is the SHA-256 of the server certificate its own
	// hosts are taken with alone (provider.ServerPin), "" to check
	// them as usual; a save that leaves it out keeps it
	ServerPin *string `json:"serverPin"`
	// Resolve is the connect addresses of its hosts
	// (provider.Resolve); left out keeps what it had
	Resolve *map[string][]string `json:"resolve"`
	// Addresses are a Remote magpie's other addresses, or a
	// custom provider's backup base URLs (provider.Addresses);
	// left out keeps what it had
	Addresses *[]string `json:"addresses"`
	// HTTP1 is whether its own hosts are spoken HTTP/1.1 to; a
	// save that leaves it out keeps it
	HTTP1 *bool `json:"http1"`
	// Socket is how its Responses turns go over the Responses
	// WebSocket (#5781): auto, on, off, or "" for its default; a save
	// that leaves it out keeps it
	Socket *string `json:"socket"`
	// LimitRestOff is whether a quota refusal or a 429 leaves it
	// asked as usual; a save that leaves it out keeps it
	LimitRestOff *bool `json:"limitRestOff"`
	// A save that leaves either out keeps the provider's setting.
	LimitRestCap    *int  `json:"limitRestCap"`
	RetryInPlaceOff *bool `json:"retryInPlaceOff"`
	// NoBalanceProbe turns off the look for a relay's balance query;
	// a save that leaves it out keeps it
	NoBalanceProbe *bool `json:"noBalanceProbe"`
	// UpstreamProviders, on a Remote magpie, names its models by the
	// provider serving each there; a save that leaves it out keeps it
	UpstreamProviders *bool `json:"upstreamProviders"`
	// ImageFilesOff is whether DeepSeek's own API is sent an
	// agent's images inline (#5407); a save that leaves it out
	// keeps it, as `magpie provider set <id> image-files=off` set it
	ImageFilesOff *bool `json:"imageFilesOff"`
	// Flex is whether Ark's pay as you go is asked at its Flex
	// tier; a save that leaves it out keeps it, as `magpie
	// provider set <id> flex=on` set it
	Flex *bool `json:"flex"`
	// PassErrors is whether its errors go to the agent as the
	// vendor sent them (ne9ko9); a save that leaves it out keeps
	// it, as `magpie provider set <id> errors=pass` set it
	PassErrors *bool `json:"passErrors"`
	// StreamOff is whether its replies are asked whole; a save
	// that leaves it out keeps it, as `magpie provider set <id>
	// stream=off` set it
	StreamOff *bool `json:"streamOff"`
	// MaxConcurrency is how many requests each of its keys or
	// accounts has out at once: a number (0 none), null for what
	// its plugin says or none; a save that leaves it out keeps it
	MaxConcurrency json.RawMessage `json:"maxConcurrency"`
	// MaxAccounts is how many of its keys or accounts take
	// requests at once: a number (0 none), null for what its
	// plugin says or none; a save that leaves it out keeps it
	MaxAccounts json.RawMessage `json:"maxAccounts"`
	// QueueLimit and QueueWait are how many may wait for each key
	// or account and for how many seconds (#892): numbers, 0 or
	// null for no bound; a save that leaves them out keeps them
	QueueLimit json.RawMessage `json:"queueLimit"`
	QueueWait  json.RawMessage `json:"queueWait"`
	NoQueue    *bool           `json:"noQueue"` // omitted keeps the saved value
	// FirstToken is how many seconds its streamed replies may
	// take to begin (provider.Provider.FirstToken): a number, 0
	// or null for none of its own; a save that leaves it out
	// keeps it
	FirstToken json.RawMessage `json:"firstToken"`
	// MaxRPM is how many requests each key or account sends the
	// vendor in any minute: a number, 0 or null for no limit; a
	// save that leaves it out keeps it
	MaxRPM json.RawMessage `json:"maxRPM"`
	// MaxSessions is how many conversations each key or account
	// serves at once: a number, 0 or null for no limit; a save
	// that leaves it out keeps it
	MaxSessions json.RawMessage `json:"maxSessions"`
	// Limit, for accountconcurrency: the account's or key's own
	// limit, 0 for none, null for the provider's (#892)
	Limit *int `json:"limit"`
	// RateWindows are the time-of-day windows it bills at its own
	// rate (#2463); a list as checked (CheckRateWindows), null or
	// [] for none; left out, they are kept
	RateWindows json.RawMessage `json:"rateWindows"`
	// PriceRate is what it charges against the official price
	// (#819): a number, null or 0 for none; left out, it is kept
	PriceRate json.RawMessage `json:"priceRate"`
	// TopUpRate is what one of a sub2api relay's dollars cost
	// (@YIXIE233 on X): a number, null or 0 for none; left out,
	// it is kept
	TopUpRate json.RawMessage `json:"topUpRate"`
	// RateReadHours is how often, in hours, its keys' group rates
	// are read (@YIXIE233 on X): 1 to 168, null or 0 for the
	// default six; left out, it is kept
	RateReadHours json.RawMessage `json:"rateReadHours"`
	AccountOrder  []string        `json:"accountOrder"`
	// New is set by the editor's Add: the provider is one more, never
	// one replacing the provider that has its id or name
	New bool `json:"new"`
	// ClearBalanceToken drops the saved balance token, which a
	// blank one in the form otherwise keeps
	ClearBalanceToken bool `json:"clearBalanceToken"`
	// PresetBalance: a preset's editor drew its Balance URL and
	// field, so they are saved as sent, an emptied one cleared; a
	// save without it keeps the saved ones
	PresetBalance bool `json:"presetBalance"`
	// AccessKeyID is a Volcengine access key's ID or a Tencent
	// Cloud SecretId, "" for none; a save that leaves it out keeps
	// it. Its Secret (SecretAccessKey, a Tencent SecretKey) is kept
	// when sent blank, unless ClearAccessKey drops it.
	AccessKeyID    *string `json:"accessKeyID"`
	ClearAccessKey bool    `json:"clearAccessKey"`
	// ClearSessionToken drops an AWS access key's session token
	// (SessionToken), which a blank one keeps while the key's ID
	// is the same (#7687)
	ClearSessionToken bool `json:"clearSessionToken"`
	// From is the id the provider had: another is a rename
	From string `json:"from"`
	// MediaURL and MediaAPI are a custom provider's Image and
	// video URL and its format (moreurls.js), sent once changed;
	// left out, they are kept
	MediaURL *string `json:"mediaURL"`
	MediaAPI *string `json:"mediaAPI"`
	// QuotaGroups are a custom provider's named allowances
	// (quotagroups.js), [] for none; left out, they are kept
	QuotaGroups *[]provider.QuotaGroup `json:"quotaGroups"`
	// CopyOf, with New, is the provider the new one is a copy of
	// (#268): its key and what else the form doesn't carry are
	// taken from it when left out
	CopyOf string `json:"copyOf"`
	// Model and ModelName, for name: the name the user gives one
	// of its models, "" for its own again
	Model     string `json:"model"`
	ModelName string `json:"modelName"`
	// Efforts, for efforts: the reasoning levels it offers, none
	// for all it has
	Efforts []string `json:"efforts"`
	// Images, for images: whether the model takes images. Nil
	// gives the vendor's answer back.
	Images *bool `json:"images"`
	// ModelPrefs, for save: the names, levels and images the
	// editor's Model settings changed, by model id, made with the
	// rest of the Save and not a click at a time
	ModelPrefs map[string]provider.ModelPref `json:"modelPrefs"`
	// Outputs, for save: the reply limits the editor's Max output
	// says, by model id, "*" for all (provider.SetModelOutputs); a
	// save that leaves it out keeps them
	Outputs map[string]int `json:"outputs"`
	// Compacts, for save: the thresholds the editor's Compact at
	// says, by model id, "*" for all (provider.SetModelCompacts,
	// #876); a save that leaves it out keeps them
	Compacts map[string]int `json:"compacts"`
	// Routing and Affinity, for route, affinity and save: how
	// requests spread over its keys or accounts, and how long a
	// conversation stays with the one that answered it. The
	// editor's Save sends them only when picked there, a save
	// that leaves them out keeping them: the Routing page's Stays
	// was lost at each Save of the provider's editor, which never
	// sent it.
	Routing  *string `json:"routing"`
	Affinity *string `json:"affinity"`
	// Sink, for sink and save: whether one rate limited with
	// quota left goes to the back (provider.Provider.Sink); a
	// save that leaves it out keeps it
	Sink *bool `json:"sink"`
	// NativeCompaction, for save: Codex's compaction asked of it
	// as Codex sent it (provider.Provider.NativeCompaction); a save
	// that leaves it out keeps it
	NativeCompaction *bool `json:"nativeCompaction"`
	// PassUserAgent, for save: the editor's Send the agent's own
	// User-Agent (provider.Provider.MagpieUserAgent off); a save
	// that leaves it out keeps it
	PassUserAgent *bool `json:"passUserAgent"`
	// AuthHeader, for save: which header the key goes in on a
	// third-party Anthropic API (provider.Provider.AuthHeader); a
	// save that leaves it out keeps it, one learned too
	AuthHeader *string `json:"authHeader"`
	// Test, for test: models to send a request each, in place of
	// one per endpoint
	Test []string `json:"test"`
	// Every, for test with Test: each model asked on every key that
	// is on (provider.TestEveryKey), answered by key
	Every bool `json:"every"`
	// As, for test: the agent the request is asked as
	// (provider.TestAs: "codex", "claude-code"), "" as magpie
	As string `json:"as"`
	// Run, for test and teststop: the window's name for one
	// test, which its Stop ends (testRuns)
	Run string `json:"run"`
	// DetectModels, for detect: models to ask on each API, each
	// answered on its own, in place of Model
	DetectModels []string `json:"detectModels"`
	// Picked, for detect with no Model: the models the form has
	// picked and not saved yet, one of which each API is asked
	// for before the saved picks or the vendor's list (#1545)
	Picked []string `json:"picked"`
	// Account and Allow, for accountmodels: the account (its name)
	// or key (its id) and the models it alone serves, none for all
	// the provider's (#474)
	Account string   `json:"account"`
	Allow   []string `json:"allow"`
	// Offered, for accountmodels: every model the picker showed,
	// kept as what the list was picked from (AccountModelsSeen)
	Offered []string `json:"offered"`
	// Agent, for agentaccount: the agent Account is set for, ""
	// for every one (nb5p on Discord)
	Agent string `json:"agent"`
	// AllKeys, for key: every key the provider holds, one a line,
	// for Copy all keys (provider.AllKeys)
	AllKeys bool `json:"allKeys"`
	// Cap, for accountcap: the share (0.1–99.9, one decimal place
	// at most) of its windows the account is used to at most, 0 for
	// no cap; for windowcap, the share of Window alone (0.1–99.9, 100
	// for none on it), 0 to have it follow the account's cap
	Cap    float64 `json:"cap"`
	Window string  `json:"window"`
	// Windows, for windowcap, in place of Window: a family's
	// windows, which the GUI shows as one meter
	Windows []string `json:"windows"`
	// Amount, for windowcap in place of Cap: a fixed amount of the
	// window's own unit the account is used to at most, 0 to lift it
	// (provider.AccountWindowAmounts)
	Amount *float64 `json:"amount"`
	// Weight, for accountweight: the account's share under By
	// weight routing, 1 to provider.MaxKeyWeight (0 or 1: none)
	Weight int `json:"weight"`
	// Spend, for keyspendcap: the spend cap set on the key Account
	// (its id), in USD a day, a month or in all (or in CNY, its USD
	// worked out when it is saved); none, or an amount of 0, takes
	// it off
	Spend *provider.SpendCap `json:"spend"`
	// Period, for budget: the budget's period (day, week or month)
	// that Spend sets, none or an amount of 0 taking it off
	Period string `json:"period"`
	// Balance, for keyownbalance: the balance typed for the key
	// Account (its id), counted from now, in USD or, with Currency
	// "cny", in yuan; none takes it off
	Balance  *float64 `json:"balance"`
	Currency string   `json:"currency"`
	// Refill, for keybalancerefill: when the key's balance typed
	// is whole again; none for never
	Refill *provider.Refill `json:"refill"`
	// Expiring, for keyexpiring: a grant of credit that expires
	// on the key's balance typed, {amount, until}, added beside
	// the others; with Remove, the grant {at} (or every one
	// {until}) taken off; none takes every grant off
	Expiring *provider.Expiring `json:"expiring"`
	Remove   bool               `json:"remove"`
	// Alias, for accountname: the account's name of the user's
	// own, "" to take it off (#1515)
	Alias string `json:"alias"`
	// Typed, for test and models: the request carries the editor's
	// form, which is tried as it stands before a Save (see typed)
	Typed bool `json:"typed"`
	// Base, for detect: the base URL typed, asked as each API
	// takes it where the form has no URL of that API's own
	Base string `json:"base"`
	// NoModels, for save: the editor's Select none, kept with no
	// model picked (#1818); a save that leaves it out keeps it
	NoModels *bool `json:"noModels"`
	// BestInFamily, for save: the editor's Best in family, kept
	// with no model picked; a save that leaves it out keeps it
	BestInFamily *bool `json:"bestInFamily"`
	// FreeOnly, for save: the editor's Free only, kept with no
	// model picked; a save that leaves it out keeps it
	FreeOnly *bool `json:"freeOnly"`
	// ListOff, for save: Fetch the model list unticked; a save
	// that leaves it out keeps it
	ListOff *bool `json:"listOff"`
}

// providerAction is POST /api/provider/{action}: one change to a saved
// provider, or a test of one being set up, named by the action.
func providerAction(rw http.ResponseWriter, r *http.Request) {
	pa := &providerTurn{rw: rw, r: r}
	if pa.read() {
		return
	}
	var agyMoved []provider.ImportedAccount
	defer func() {
		if pa.readRatesSoon {
			provider.ReadKeyRatesSoon()
		}
	}()
	switch r.PathValue("action") {
	case "show":
		// a signed-in account the user removed, back with its picks
		if err := provider.ShowAccount(pa.in.ID); err != nil {
			fail(rw, err)
			return
		}
	case "move":
		// a built-in subscription's accounts onto its community plugin,
		// with the models the editor has picked kept first: a failed
		// move says to untick one the plugin doesn't serve, and the
		// editor's Try again is pressed with it unticked but not saved
		// (noting_ever on X: deep-model unticked, and the move failed
		// on it all the same)
		if pa.in.Models != nil && !pa.in.NoModels {
			var err error
			if pa.moved, err = reseat(func() error { return provider.SetModels(pa.in.ID, pa.in.Models) }); err != nil {
				fail(rw, err)
				return
			}
		}
		ctx, cancel := moveContext(r)
		defer cancel()
		if err := moveProvider(ctx, pa.in.ID); err != nil {
			failMove(rw, err)
			return
		}
	case "adopt":
		// a built-in subscription not signed in to, onto its plugin
		// first: the plugin installed, and its sign-in the plugin's
		ctx, cancel := moveContext(r)
		defer cancel()
		if err := adoptProvider(ctx, pa.in.ID); err != nil {
			failMove(rw, err)
			return
		}
	case "toagy":
		// the retired Antigravity plugin's accounts onto Antigravity
		// (local agy CLI), which signs in with the same Google client
		// (@tongzhenbao on X)
		ctx, cancel := moveContext(r)
		defer cancel()
		var err error
		if agyMoved, err = moveToAgy(ctx); err != nil {
			failMove(rw, err)
			return
		}
	case "moveback":
		// the built-ins are retired: there is no going back to one
		fail(rw, errRetired)
		return
	case "quiet":
		// a removed account's "Add it back" line, dismissed (#116)
		if err := provider.QuietAccount(pa.in.ID); err != nil {
			fail(rw, err)
			return
		}
	case "tuck", "untuck":
		// a removed account hidden from the Add sheet's "Removed from
		// magpie" too, or listed there again (#116)
		if err := provider.TuckAccount(pa.in.ID, r.PathValue("action") == "tuck"); err != nil {
			fail(rw, err)
			return
		}
	case "forget":
		// a removed account signed out for good: adding it back
		// later signs in afresh rather than bringing it back (#694)
		if err := provider.ForgetAccount(pa.in.ID); err != nil {
			fail(rw, err)
			return
		}
	case "save":
		if pa.save() {
			return
		}
	case "key":
		if pa.key() {
			return
		}
	case "name", "efforts", "images", "arrange", "accountmodels", "agentaccount", "keylisted", "accountcap", "accountname", "windowcap", "accountconcurrency", "keyspendcap", "budget", "keyownbalance", "keybalancerefill", "keyexpiring", "accountweight", "route", "off", "on", "keeplogin", "switchonly", "restartapp", "autoswitch", "keepself", "thisdevice", "capstop", "capcareful", "affinity", "sink", "usefirst", "standin":
		if pa.setting() {
			return
		}
	case "delete":
		var err error
		if pa.moved, err = reseat(func() error { return provider.Delete(pa.in.ID) }); err != nil {
			fail(rw, err)
			return
		}
	case "teststop":
		if stop, ok := testRuns.LoadAndDelete(pa.req.Run); ok && pa.req.Run != "" {
			stop.(context.CancelFunc)()
		}
		rw.WriteHeader(http.StatusNoContent)
		return
	case "test":
		if pa.test() {
			return
		}
	case "detect":
		if pa.detect() {
			return
		}
	case "balance":
		if pa.balance() {
			return
		}
	case "unfetch":
		// the vendor's list, forgotten until the next Refresh
		if err := catalog.SaveLive(pa.in.ID, "", nil); err != nil {
			fail(rw, err)
			return
		}
	case "peekcert":
		if pa.peekcert() {
			return
		}
	case "list":
		if pa.list() {
			return
		}
	case "models":
		if pa.models() {
			return
		}
	default:
		http.NotFound(rw, r)
		return
	}
	st := providersState()
	st.Moved = pa.moved
	st.AgyMoved = agyMoved
	st.Placed = pa.placed
	writeJSON(rw, st)
	// the tray panel's account switch draws the kept list: a change
	// made here is in it at once
	keepProviders(st)
}

// providerTurn is one POST /api/provider/{action}: what it was sent, the
// provider it acts on, and what a change has to tell in the answer.
type providerTurn struct {
	// what providerAction was given
	rw http.ResponseWriter
	r  *http.Request

	// set by read
	req providerRequest
	in  provider.Provider

	// set by the change
	moved  []struct{}
	placed string // the name of the region a saved provider was moved to, its key being that place's
	// a save that changed how its keys' rates are read has them read
	// again once it is answered
	readRatesSoon bool
}

// read decodes the request into the provider it acts on, with the
// editor's switches set on it where they were sent.
func (pa *providerTurn) read() bool {
	rw, r := pa.rw, pa.r
	if err := json.NewDecoder(r.Body).Decode(&pa.req); err != nil {
		fail(rw, err)
		return true
	}
	pa.in = pa.req.Provider
	if !provider.BillingOK(pa.in.Billing) {
		fail(rw, fmt.Errorf("billing is plan, payg or empty, not %q", pa.in.Billing))
		return true
	}
	if pa.req.NoModels != nil {
		pa.in.NoModels = *pa.req.NoModels
	}
	if pa.req.BestInFamily != nil {
		pa.in.BestInFamily = *pa.req.BestInFamily
	}
	if pa.req.FreeOnly != nil {
		pa.in.FreeOnly = *pa.req.FreeOnly
	}
	if pa.req.ListOff != nil {
		pa.in.ListOff = *pa.req.ListOff
	}
	if pa.req.Routing != nil {
		pa.in.Routing = *pa.req.Routing
	}
	if pa.req.Affinity != nil {
		pa.in.Affinity = *pa.req.Affinity
	}
	if pa.req.Sink != nil {
		pa.in.Sink = *pa.req.Sink
	}
	if pa.req.NativeCompaction != nil {
		pa.in.NativeCompaction = *pa.req.NativeCompaction
	}
	if pa.req.PassUserAgent != nil {
		pa.in.MagpieUserAgent = !*pa.req.PassUserAgent
	}
	if pa.req.AuthHeader != nil {
		pa.in.AuthHeader = *pa.req.AuthHeader
	}
	return false
}

// save is the editor's Save: the provider added, or changed with what the
// form leaves out kept as it was, then its picks, keys, model settings
// and list.
func (pa *providerTurn) save() bool {
	sv := &providerSave{pa: pa}
	sv.rw, sv.r = pa.rw, pa.r
	// a socket= it doesn't know is refused, not saved as the default
	if pa.req.Socket != nil {
		mode, ok := provider.ParseSocket(*pa.req.Socket)
		if !ok {
			fail(sv.rw, fmt.Errorf("socket=auto|on|off|default, not %q", *pa.req.Socket))
			return true
		}
		*pa.req.Socket = mode
	}
	if sv.fill() {
		return sv.r0
	}
	if sv.limits() {
		return sv.r0
	}
	if ks := provider.SplitKeys(pa.in.Key); len(ks) > 1 {
		saved := pa.req.From
		if saved == "" {
			saved = pa.in.ID
		}
		if o, err := provider.Find(saved); pa.req.New || err != nil || o.Key != pa.in.Key {
			pa.in.Key, sv.moreKeys = ks[0], ks[1:]
		}
	}
	if pa.req.AccessKeyID != nil {
		pa.in.AccessKeyID = strings.TrimSpace(*pa.req.AccessKeyID)
	}
	if pa.req.MediaURL != nil {
		pa.in.MediaURL = *pa.req.MediaURL
	}
	if pa.req.MediaAPI != nil {
		pa.in.MediaAPI = *pa.req.MediaAPI
	}
	if pa.req.QuotaGroups != nil {
		pa.in.QuotaGroups = *pa.req.QuotaGroups
	}
	pa.in.SecretAccessKey = strings.TrimSpace(pa.in.SecretAccessKey)
	pa.in.SessionToken = strings.TrimSpace(pa.in.SessionToken)
	if pa.req.New && pa.in.NativeCompaction && !pa.in.CarriesCompaction() {
		fail(sv.rw, fmt.Errorf("%s can't carry Codex's native compaction: only a provider with a Responses API, a ChatGPT account or GitHub Copilot can", cmp.Or(pa.in.Name, pa.in.ID)))
		return true
	}
	if pa.req.New {
		// a second one of a preset, or a name already in use, is
		// added beside the first under the next free id
		if pa.req.Proxy != nil {
			pa.in.Proxy = *pa.req.Proxy
		}
		if pa.req.InsecureTLS != nil {
			pa.in.InsecureTLS = *pa.req.InsecureTLS
		}
		pa.in = withCerts(pa.in, nil, pa.req.ClientCert, pa.req.ClientKey, pa.req.ServerCA, pa.req.ServerPin, pa.req.Resolve, pa.req.Addresses)
		if pa.req.HTTP1 != nil {
			pa.in.HTTP1 = *pa.req.HTTP1
		}
		if pa.req.Socket != nil {
			pa.in.Socket, _ = provider.ParseSocket(*pa.req.Socket)
		}
		if pa.req.LimitRestOff != nil {
			pa.in.LimitRestOff = *pa.req.LimitRestOff
		}
		if pa.req.LimitRestCap != nil {
			pa.in.LimitRestCap = *pa.req.LimitRestCap
		}
		if pa.req.RetryInPlaceOff != nil {
			pa.in.RetryInPlaceOff = *pa.req.RetryInPlaceOff
		}
		if pa.req.NoBalanceProbe != nil {
			pa.in.NoBalanceProbe = *pa.req.NoBalanceProbe
		}
		if pa.req.UpstreamProviders != nil {
			pa.in.UpstreamProviders = *pa.req.UpstreamProviders && pa.in.IsRemoteMagpie()
		}
		if pa.req.ImageFilesOff != nil {
			pa.in.ImageFilesOff = *pa.req.ImageFilesOff
		}
		if pa.req.Flex != nil {
			pa.in.Flex = *pa.req.Flex
		}
		if pa.req.PassErrors != nil {
			pa.in.PassErrors = *pa.req.PassErrors
		}
		if pa.req.StreamOff != nil {
			pa.in.StreamOff = *pa.req.StreamOff
		}
		add := provider.Add
		if pa.req.CopyOf != "" {
			add = func(p provider.Provider) (string, error) { return provider.AddCopy(p, pa.req.CopyOf) }
		}
		id, err := add(pa.in)
		if err != nil {
			fail(sv.rw, err)
			return true
		}
		pa.in.ID = id
	} else {
		// a rename saves the rest under the id it had, then moves it
		to := strings.ToLower(strings.TrimSpace(pa.in.ID))
		rename := pa.req.From != "" && pa.req.From != to
		if rename {
			if to == "" || to != provider.Slug(to) {
				fail(sv.rw, fmt.Errorf("a provider's id must be lowercase letters, digits and dashes, not %q", pa.in.ID))
				return true
			}
			pa.in.ID = pa.req.From
		}
		sv.old, _ = provider.Find(pa.in.ID)
		sv.keepSaved()
		sv.keepTold()
		sv.keepKeys()
		// the Base URL's API, as picked in the editor; a save that
		// doesn't say keeps it
		if pa.in.BaseAPI == "" && sv.old != nil {
			pa.in.BaseAPI = sv.old.BaseAPI
		}
		// a save that doesn't say keeps the icon, and where it came from
		if pa.in.Icon == "" && sv.old != nil && pa.in.Preset == "" {
			pa.in.Icon, pa.in.IconFrom = sv.old.Icon, sv.old.IconFrom
		}
		// native compaction only where the wire carries it: a
		// signed-in account is told by the one saved
		if pa.in.NativeCompaction && !pa.in.CarriesCompaction() && (sv.old == nil || sv.old.Account == nil || !sv.old.CarriesCompaction()) {
			fail(sv.rw, fmt.Errorf("%s can't carry Codex's native compaction: only a provider with a Responses API, a ChatGPT account or GitHub Copilot can", cmp.Or(pa.in.Name, pa.in.ID)))
			return true
		}
		// the editor's picks are made from the list it shows: a
		// model listed since, served beside the picks and unticked
		// there, stays out (provider.SavePicks)
		if err := provider.SavePicks(pa.in); err != nil {
			fail(sv.rw, err)
			return true
		}
		if rename {
			if err := provider.Rename(pa.in.ID, to); err != nil {
				fail(sv.rw, err)
				return true
			}
			pa.in.ID = to
		}
	}
	if sv.finish() {
		return sv.r0
	}
	return false
}

// providerSave is one Save of the provider editor: the limits read from
// the form, each kept as saved when left out, and the provider saved
// before.
type providerSave struct {
	// what save was given
	pa *providerTurn

	// what it returns, once a step ends it (answer)
	r0 bool

	// set by save as it starts
	rw http.ResponseWriter
	r  *http.Request

	// set by limits: whether each was left out, to keep the saved one
	keepCC       bool
	keepMA       bool
	keepQL       bool
	keepQW       bool
	keepFT       bool
	keepRPM      bool
	keepSessions bool
	keepRate     bool
	keepTopUp    bool
	keepEvery    bool
	keepWins     bool

	// set by save: many keys pasted into the key field (361 on Discord:
	// a provider added with hundreds): the first is the key, the others
	// its accounts, as Paste several adds them
	moreKeys []string
	old      *provider.Provider // the provider as saved, for one changed
}

// answer ends the Save, as its return did.
func (sv *providerSave) answer(r0 bool) bool {
	sv.r0 = r0
	return true
}

// fill fills a preset's addresses in, and refuses the body fields and
// headers the provider can't be given.
func (sv *providerSave) fill() bool {
	pa := sv.pa
	rw := sv.rw
	// a preset needs nothing but the key; a saved provider keeps
	// its key when the form left it blank
	if pr, err := provider.FromPreset(pa.in.Preset); err == nil && pa.in.Chat == "" && pa.in.Responses == "" && pa.in.Anthropic == "" && pa.in.Gemini == "" {
		pr.Key, pr.Models, pr.Fallback, pr.Headers, pr.BalanceToken, pr.Contexts = pa.in.Key, pa.in.Models, pa.in.Fallback, pa.in.Headers, pa.in.BalanceToken, pa.in.Contexts
		pr.MaxImages = pa.in.MaxImages
		pr.ZhipuTeam = pa.in.ZhipuTeam
		pr.NoModels = pa.in.NoModels
		pr.BestInFamily = pa.in.BestInFamily
		pr.FreeOnly = pa.in.FreeOnly
		pr.ListOff = pa.in.ListOff
		pr.ExtraBody = pa.in.ExtraBody
		pr.ReplyHeaders = pa.in.ReplyHeaders
		pr.PassHeaders = pa.in.PassHeaders
		pr.SecretAccessKey = pa.in.SecretAccessKey
		pr.SessionToken = pa.in.SessionToken
		pr.Vertex = pa.in.Vertex
		pr.Searches = pa.in.Searches
		pr.PinUpstream = pa.in.PinUpstream
		pr.Unredacted = pa.in.Unredacted
		pr.CountFree = pa.in.CountFree
		pr.Billing = pa.in.Billing
		pr.NativeCompaction = pa.in.NativeCompaction
		pr.MagpieUserAgent = pa.in.MagpieUserAgent
		pr.AuthHeader = pa.in.AuthHeader
		// and what its editor sets beside them: how requests spread
		// over its keys, how long a conversation stays, the one
		// rate limited to the back, Unlisted and each key's proxy.
		// A decision-only preset (TypeSafe Jev) has no chat URL, so
		// every save of its editor came here, and In order went
		// back to Smart (fflake33 on Discord)
		pr.Routing, pr.Affinity, pr.Sink = pa.in.Routing, pa.in.Affinity, pa.in.Sink
		pr.Unlisted = pa.in.Unlisted
		// the models unticked in its editor; a body that leaves a
		// kind out (its editor drew without modelorder.js, whose
		// mediaHidden sends them) keeps it, and [] clears it
		for _, h := range []struct{ to, in *[]string }{{&pr.HiddenDrawers, &pa.in.HiddenDrawers}, {&pr.HiddenVideomakers, &pa.in.HiddenVideomakers}, {&pr.HiddenAPIModels, &pa.in.HiddenAPIModels}} {
			if *h.in != nil {
				*h.to = *h.in
			}
		}
		pr.AccountProxies = pa.in.AccountProxies
		if pa.in.Name != "" {
			pr.Name = pa.in.Name
		}
		if pa.in.ID != "" {
			pr.ID = pa.in.ID
		}
		// a decision API's address the user gave, such as the
		// Cloudflare one naming the account
		if d := strings.TrimSpace(pa.in.Decide); d != "" && pr.Decide != "" {
			pr.Decide = d
		}
		pa.in = pr
	}
	// fields the body can't be given are refused, not dropped
	// unseen (#1604)
	if why := provider.ExtraBodyOK(pa.in.ExtraBody); why != "" {
		fail(rw, errors.New(why))
		return sv.answer(true)
	}
	// and reply headers magpie never passes on (#4145)
	if why := provider.ReplyHeadersOK(pa.in.ReplyHeaders); why != "" {
		fail(rw, errors.New(why))
		return sv.answer(true)
	}
	// and request headers that carry magpie's key or the
	// connection's own
	if why := provider.RequestHeadersOK(pa.in.PassHeaders); why != "" {
		fail(rw, errors.New(why))
		return sv.answer(true)
	}
	return false
}

// limits reads the editor's limits and rates onto the provider, each with
// whether it was left out, to keep the saved one.
func (sv *providerSave) limits() bool {
	pa := sv.pa
	rw := sv.rw
	var cc *int
	var err error
	cc, sv.keepCC, err = concurrencyOf(pa.req.MaxConcurrency)
	if err != nil {
		fail(rw, err)
		return sv.answer(true)
	}
	pa.in.MaxConcurrency = cc
	var ma *int
	ma, sv.keepMA, err = limitOf(pa.req.MaxAccounts, "accounts at once")
	if err != nil {
		fail(rw, err)
		return sv.answer(true)
	}
	pa.in.MaxAccounts = ma
	var ql int
	ql, sv.keepQL, err = queueOf(pa.req.QueueLimit, "queue length")
	if err != nil {
		fail(rw, err)
		return sv.answer(true)
	}
	var qw int
	qw, sv.keepQW, err = queueOf(pa.req.QueueWait, "queue wait")
	if err != nil {
		fail(rw, err)
		return sv.answer(true)
	}
	if err := provider.CheckQueue(ql, qw); err != nil {
		fail(rw, err)
		return sv.answer(true)
	}
	pa.in.QueueLimit, pa.in.QueueWait = ql, qw
	if pa.req.NoQueue != nil {
		pa.in.NoQueue = *pa.req.NoQueue
	}
	var ft int
	ft, sv.keepFT, err = queueOf(pa.req.FirstToken, "first token wait")
	if err != nil {
		fail(rw, err)
		return sv.answer(true)
	}
	if ft < 0 || ft > provider.FirstTokenLongest {
		fail(rw, fmt.Errorf("a reply is given from 1 to %d seconds to begin, or 0 for none of its own, not %d", provider.FirstTokenLongest, ft))
		return sv.answer(true)
	}
	pa.in.FirstToken = ft
	var rpm int
	rpm, sv.keepRPM, err = queueOf(pa.req.MaxRPM, "requests a minute")
	if err != nil {
		fail(rw, err)
		return sv.answer(true)
	}
	if err := provider.CheckRPM(rpm); err != nil {
		fail(rw, err)
		return sv.answer(true)
	}
	pa.in.MaxRPM = rpm
	var sessions int
	sessions, sv.keepSessions, err = queueOf(pa.req.MaxSessions, "conversations at once")
	if err != nil {
		fail(rw, err)
		return sv.answer(true)
	}
	if err := provider.CheckSessions(sessions); err != nil {
		fail(rw, err)
		return sv.answer(true)
	}
	pa.in.MaxSessions = sessions
	var rate float64
	rate, sv.keepRate, err = priceRateOf(pa.req.PriceRate)
	if err != nil {
		fail(rw, err)
		return sv.answer(true)
	}
	pa.in.PriceRate = rate
	var topUp float64
	topUp, sv.keepTopUp, err = topUpRateOf(pa.req.TopUpRate)
	if err != nil {
		fail(rw, err)
		return sv.answer(true)
	}
	pa.in.TopUpRate = topUp
	var every int
	every, sv.keepEvery, err = rateReadHoursOf(pa.req.RateReadHours)
	if err != nil {
		fail(rw, err)
		return sv.answer(true)
	}
	pa.in.RateReadHours = every
	// each key's own rate, by its id (@tnt12231 on X): {} takes
	// them all off, left out they are kept
	for k, r := range pa.in.KeyPriceRates {
		if bad := provider.KeyPriceRateOK(r); bad != "" {
			fail(rw, fmt.Errorf("%s, not %v (key %s)", bad, r, k))
			return sv.answer(true)
		}
	}
	// each key's factor on its read rate (@YIXIE233 on X): {}
	// takes them all off, left out they are kept
	for k, f := range pa.in.KeyRateFactors {
		if bad := provider.KeyRateFactorOK(f); bad != "" {
			fail(rw, fmt.Errorf("%s, not %v (key %s)", bad, f, k))
			return sv.answer(true)
		}
	}
	// each API's own rate (@iXerol on X): {} takes them all off,
	// left out they are kept
	for k, r := range pa.in.EndpointPriceRates {
		if ep, err := provider.ParseEndpoint(k); err != nil || string(ep) != k {
			fail(rw, fmt.Errorf("an API is chat, responses, anthropic or gemini, not %q", k))
			return sv.answer(true)
		}
		if bad := provider.KeyPriceRateOK(r); bad != "" {
			fail(rw, fmt.Errorf("%s, not %v (%s)", bad, r, k))
			return sv.answer(true)
		}
	}
	var wins []provider.RateWindow
	wins, sv.keepWins, err = rateWindowsOf(pa.req.RateWindows)
	if err != nil {
		fail(rw, err)
		return sv.answer(true)
	}
	if !sv.keepWins {
		pa.in.RateWindows = wins
	}
	return false
}

// keepSaved keeps what the form leaves out of the saved provider: its
// connection, switches, limits and rates.
func (sv *providerSave) keepSaved() {
	pa := sv.pa
	keepCC, keepMA, keepQL := sv.keepCC, sv.keepMA, sv.keepQL
	keepQW, keepFT, keepRPM := sv.keepQW, sv.keepFT, sv.keepRPM
	keepSessions, keepRate := sv.keepSessions, sv.keepRate
	keepTopUp, keepEvery := sv.keepTopUp, sv.keepEvery
	keepWins := sv.keepWins
	if pa.req.Proxy != nil {
		pa.in.Proxy = *pa.req.Proxy
	} else if sv.old != nil {
		pa.in.Proxy = sv.old.Proxy
	}
	if pa.req.InsecureTLS != nil {
		pa.in.InsecureTLS = *pa.req.InsecureTLS
	} else if sv.old != nil {
		pa.in.InsecureTLS = sv.old.InsecureTLS
	}
	pa.in = withCerts(pa.in, sv.old, pa.req.ClientCert, pa.req.ClientKey, pa.req.ServerCA, pa.req.ServerPin, pa.req.Resolve, pa.req.Addresses)
	if pa.req.HTTP1 != nil {
		pa.in.HTTP1 = *pa.req.HTTP1
	} else if sv.old != nil {
		pa.in.HTTP1 = sv.old.HTTP1
	}
	if pa.req.Socket != nil {
		pa.in.Socket, _ = provider.ParseSocket(*pa.req.Socket)
	} else if sv.old != nil {
		pa.in.Socket = sv.old.Socket
	}
	if pa.req.LimitRestOff != nil {
		pa.in.LimitRestOff = *pa.req.LimitRestOff
	} else if sv.old != nil {
		pa.in.LimitRestOff = sv.old.LimitRestOff
	}
	if pa.req.LimitRestCap != nil {
		pa.in.LimitRestCap = *pa.req.LimitRestCap
	} else if sv.old != nil {
		pa.in.LimitRestCap = sv.old.LimitRestCap
	}
	if pa.req.RetryInPlaceOff != nil {
		pa.in.RetryInPlaceOff = *pa.req.RetryInPlaceOff
	} else if sv.old != nil {
		pa.in.RetryInPlaceOff = sv.old.RetryInPlaceOff
	}
	if pa.req.NoBalanceProbe != nil {
		pa.in.NoBalanceProbe = *pa.req.NoBalanceProbe
	} else if sv.old != nil {
		pa.in.NoBalanceProbe = sv.old.NoBalanceProbe
	}
	if pa.req.UpstreamProviders != nil {
		pa.in.UpstreamProviders = *pa.req.UpstreamProviders && pa.in.IsRemoteMagpie()
	} else if sv.old != nil {
		pa.in.UpstreamProviders = sv.old.UpstreamProviders
	}
	// DeepSeek's images sent inline, set here or with `magpie
	// provider set <id> image-files=off` (#5407)
	if pa.req.ImageFilesOff != nil {
		pa.in.ImageFilesOff = *pa.req.ImageFilesOff
	} else if sv.old != nil {
		pa.in.ImageFilesOff = sv.old.ImageFilesOff
	}
	// Ark's Flex, set here or with `magpie provider set <id>
	// flex=on`
	if pa.req.Flex != nil {
		pa.in.Flex = *pa.req.Flex
	} else if sv.old != nil {
		pa.in.Flex = sv.old.Flex
	}
	if pa.req.PassErrors != nil {
		pa.in.PassErrors = *pa.req.PassErrors
	} else if sv.old != nil {
		pa.in.PassErrors = sv.old.PassErrors
	}
	if pa.req.StreamOff != nil {
		pa.in.StreamOff = *pa.req.StreamOff
	} else if sv.old != nil {
		pa.in.StreamOff = sv.old.StreamOff
	}
	if keepCC && sv.old != nil {
		pa.in.MaxConcurrency = sv.old.MaxConcurrency
	}
	if keepMA && sv.old != nil {
		pa.in.MaxAccounts = sv.old.MaxAccounts
	}
	if keepQL && sv.old != nil {
		pa.in.QueueLimit = sv.old.QueueLimit
	}
	if keepQW && sv.old != nil {
		pa.in.QueueWait = sv.old.QueueWait
	}
	if pa.req.NoQueue == nil && sv.old != nil {
		pa.in.NoQueue = sv.old.NoQueue
	}
	if keepFT && sv.old != nil {
		pa.in.FirstToken = sv.old.FirstToken
	}
	if keepRPM && sv.old != nil {
		pa.in.MaxRPM = sv.old.MaxRPM
	}
	if keepSessions && sv.old != nil {
		pa.in.MaxSessions = sv.old.MaxSessions
	}
	if keepRate && sv.old != nil {
		pa.in.PriceRate = sv.old.PriceRate
	}
	if keepTopUp && sv.old != nil {
		pa.in.TopUpRate = sv.old.TopUpRate
	}
	if keepEvery && sv.old != nil {
		pa.in.RateReadHours = sv.old.RateReadHours
	}
	if pa.in.TopUpRate > 0 && (sv.old == nil || sv.old.TopUpRate != pa.in.TopUpRate || sv.old.RateReadHours != pa.in.RateReadHours) {
		pa.readRatesSoon = true
	}
	if pa.in.KeyPriceRates == nil && sv.old != nil {
		pa.in.KeyPriceRates = sv.old.KeyPriceRates
	}
	if pa.in.KeyRateFactors == nil && sv.old != nil {
		pa.in.KeyRateFactors = sv.old.KeyRateFactors
	}
	if pa.in.EndpointPriceRates == nil && sv.old != nil {
		pa.in.EndpointPriceRates = sv.old.EndpointPriceRates
	}
	if keepWins && sv.old != nil {
		pa.in.RateWindows = sv.old.RateWindows
	}
}

// keepTold keeps what is set apart from the form: by a command, by the
// editor's other switches, on its accounts and models, and its access
// keys and tokens.
func (sv *providerSave) keepTold() {
	pa := sv.pa
	// how long its keys rest out of quota is set in
	// providers.json or with `magpie provider quota-rest`,
	// which the form doesn't show: kept as it was (#1772)
	if pa.in.QuotaRest == 0 && sv.old != nil {
		pa.in.QuotaRest = sv.old.QuotaRest
	}
	// and the time of day they are back, set with `magpie
	// provider quota-rest <id> until 08:00` (#2008)
	if pa.in.QuotaResetAt == "" && sv.old != nil {
		pa.in.QuotaResetAt = sv.old.QuotaResetAt
	}
	// and the most they sit out while they keep failing, set
	// with `magpie provider rest-cap` (#2008)
	if pa.in.RestCap == 0 && sv.old != nil {
		pa.in.RestCap = sv.old.RestCap
	}
	// and Codex's requests as sent, set with `magpie provider
	// set <id> codex=as-sent` (#1758)
	if !pa.in.CodexAsSent && sv.old != nil {
		pa.in.CodexAsSent = sv.old.CodexAsSent
	}
	// and Antigravity's prompt as written, set with `magpie
	// provider set antigravity prompt=as-written`
	if !pa.in.PromptAsWritten && sv.old != nil {
		pa.in.PromptAsWritten = sv.old.PromptAsWritten
	}
	// and that magpie filled the Gemini URL in once, which the
	// form doesn't send: a URL cleared in it stays cleared
	if !pa.in.GeminiFilled && sv.old != nil {
		pa.in.GeminiFilled = sv.old.GeminiFilled
	}
	// and additional_tools taken, set with `magpie provider
	// set <id> additional-tools=on` (#2660)
	if !pa.in.AdditionalTools && sv.old != nil {
		pa.in.AdditionalTools = sv.old.AdditionalTools
	}
	if !pa.in.AdditionalToolsOff && sv.old != nil {
		pa.in.AdditionalToolsOff = sv.old.AdditionalToolsOff
	}
	// and how long a request to it alone is kept while it is
	// busy, set with `magpie provider set <id> patience=`
	if pa.in.Patience == 0 && sv.old != nil {
		pa.in.Patience = sv.old.Patience
	}
	// each account's own proxy likewise: {} clears them
	if pa.in.AccountProxies == nil && sv.old != nil {
		pa.in.AccountProxies = sv.old.AccountProxies
	}
	// each account's own models are set on their own, with
	// accountmodels
	if sv.old != nil {
		pa.in.AccountModels, pa.in.AccountModelsAll, pa.in.AccountModelsSeen = sv.old.AccountModels, sv.old.AccountModelsAll, sv.old.AccountModelsSeen
	}
	// and their usage caps, with accountcap and windowcap, their
	// limits on requests at once, with accountconcurrency, and
	// their weights, with accountweight
	if sv.old != nil {
		pa.in.AccountCaps, pa.in.AccountWindowCaps, pa.in.AccountWindowAmounts = sv.old.AccountCaps, sv.old.AccountWindowCaps, sv.old.AccountWindowAmounts
		pa.in.AccountConcurrency = sv.old.AccountConcurrency
		pa.in.AccountWeights = sv.old.AccountWeights
		pa.in.AccountNames = sv.old.AccountNames     // with accountname
		pa.in.AgentAccounts = sv.old.AgentAccounts   // with agentaccount
		pa.in.KeySpendCaps = sv.old.KeySpendCaps     // with keyspendcap
		pa.in.Budgets = sv.old.Budgets               // with budget
		pa.in.KeyOwnBalances = sv.old.KeyOwnBalances // with keyownbalance
		pa.in.KeyBalanceAuth = sv.old.KeyBalanceAuth // with keys/balance
		pa.in.KeyAccessKeys = sv.old.KeyAccessKeys   // with keys/accesskey
	}
	// the image models unticked in its editor likewise: []
	// shows them all (321sssrt on X)
	if pa.in.HiddenDrawers == nil && sv.old != nil {
		pa.in.HiddenDrawers = sv.old.HiddenDrawers
	}
	if pa.in.HiddenVideomakers == nil && sv.old != nil {
		pa.in.HiddenVideomakers = sv.old.HiddenVideomakers
	}
	if pa.in.HiddenAPIModels == nil && sv.old != nil {
		pa.in.HiddenAPIModels = sv.old.HiddenAPIModels
	}
	// a Zhipu key's team likewise: {} clears it
	if pa.in.ZhipuTeam == nil && sv.old != nil {
		pa.in.ZhipuTeam = sv.old.ZhipuTeam
	}
	// and its extra body fields: {} clears them
	if pa.in.ExtraBody == nil && sv.old != nil {
		pa.in.ExtraBody = sv.old.ExtraBody
	}
	// and the reply headers passed on: [] clears them
	if pa.in.ReplyHeaders == nil && sv.old != nil {
		pa.in.ReplyHeaders = sv.old.ReplyHeaders
	}
	if pa.in.PassHeaders == nil && sv.old != nil {
		pa.in.PassHeaders = sv.old.PassHeaders
	}
	// Select none likewise, while nothing is picked (#1818)
	if pa.req.NoModels == nil && sv.old != nil {
		pa.in.NoModels = sv.old.NoModels
	}
	// and Best in family (normalize drops it under a pick)
	if pa.req.BestInFamily == nil && sv.old != nil {
		pa.in.BestInFamily = sv.old.BestInFamily
	}
	// and Free only
	if pa.req.FreeOnly == nil && sv.old != nil {
		pa.in.FreeOnly = sv.old.FreeOnly
	}
	// and the list turned off
	if pa.req.ListOff == nil && sv.old != nil {
		pa.in.ListOff = sv.old.ListOff
	}
	// a Volcengine access key likewise: its ID kept when left
	// out or sent blank (an editor opened before the key was
	// given sends ""), its Secret when sent blank, unless the
	// form dropped it (#1821)
	if pa.in.AccessKeyID == "" && sv.old != nil && !pa.req.ClearAccessKey {
		pa.in.AccessKeyID = sv.old.AccessKeyID
	}
	if pa.in.SecretAccessKey == "" && sv.old != nil && !pa.req.ClearAccessKey {
		pa.in.SecretAccessKey = sv.old.SecretAccessKey
	}
	// an AWS access key's session token likewise, while the
	// key is the one it was given with: another key's would
	// only get its requests refused (#7687)
	if pa.in.SessionToken == "" && sv.old != nil && !pa.req.ClearAccessKey && !pa.req.ClearSessionToken && pa.in.AccessKeyID == sv.old.AccessKeyID {
		pa.in.SessionToken = sv.old.SessionToken
	}
	// and a Vertex AI provider's project and credentials
	if pa.in.Vertex == nil && sv.old != nil {
		pa.in.Vertex = sv.old.Vertex
	}
	if pa.in.Key == "" && sv.old != nil {
		pa.in.Key = sv.old.Key
	}
	if pa.in.BalanceToken == "" && sv.old != nil && !pa.req.ClearBalanceToken {
		pa.in.BalanceToken = sv.old.BalanceToken
	}
}

// keepKeys keeps the saved provider's other keys and accounts, and what
// the editor sets on them alone.
func (sv *providerSave) keepKeys() {
	pa := sv.pa
	if sv.old != nil {
		// the other keys are kept apart, in the Accounts list
		pa.in.Keys = sv.old.Keys
		// the editor's picks, or as they were
		if pa.req.Routing == nil {
			pa.in.Routing = sv.old.Routing
		}
		if pa.req.Affinity == nil {
			pa.in.Affinity = sv.old.Affinity
		}
		if pa.req.Sink == nil {
			pa.in.Sink = sv.old.Sink
		}
		if pa.req.NativeCompaction == nil {
			pa.in.NativeCompaction = sv.old.NativeCompaction
		}
		if pa.req.PassUserAgent == nil {
			pa.in.MagpieUserAgent = sv.old.MagpieUserAgent
		}
		if pa.req.AuthHeader == nil {
			pa.in.AuthHeader = sv.old.AuthHeader
		}
		// its list's schedule and rules are set on their own, from
		// the CLI (#2135)
		pa.in.RefreshEvery, pa.in.AutoInclude = sv.old.RefreshEvery, sv.old.AutoInclude
		pa.in.KeepLogin = sv.old.KeepLogin // set on its own, with keeplogin
		pa.in.KeepLoginAs = sv.old.KeepLoginAs
		pa.in.SwitchOnly, pa.in.RestartApp = sv.old.SwitchOnly, sv.old.RestartApp       // switchonly, restartapp
		pa.in.AutoSwitch, pa.in.AutoSwitchSet = sv.old.AutoSwitch, sv.old.AutoSwitchSet // autoswitch
		pa.in.KeepSelf = sv.old.KeepSelf                                                // keepself
		pa.in.ThisDevice, pa.in.SyncLocal = sv.old.ThisDevice, sv.old.SyncLocal         // thisdevice
		pa.in.CapStop, pa.in.CapCareful = sv.old.CapStop, sv.old.CapCareful             // capstop, capcareful
		pa.in.UseFirst = sv.old.UseFirst                                                // usefirst
		pa.in.NoStandIn = sv.old.NoStandIn                                              // standin
		pa.in.Off = sv.old.Off                                                          // and this with off and on
		if pa.in.Contexts == nil {
			pa.in.Contexts = sv.old.Contexts // a save that doesn't say
		}
		if pa.in.MaxImages == nil {
			pa.in.MaxImages = sv.old.MaxImages // likewise
		}
		if pa.in.Key == sv.old.Key {
			pa.in.KeyName, pa.in.KeyProtocol, pa.in.KeyWeight, pa.in.KeyPlan = sv.old.KeyName, sv.old.KeyProtocol, sv.old.KeyWeight, sv.old.KeyPlan
		}
		// what the editor doesn't show is kept: its tag, website
		// and key page, and on a preset's provider its Models URL
		// too, which only a custom one's editor has a field for,
		// and its Balance URL and field unless its editor drew
		// them (provider.TakesBalanceQuery)
		pa.in.Family = cmp.Or(pa.in.Family, sv.old.Family)
		pa.in.Website = cmp.Or(pa.in.Website, sv.old.Website)
		pa.in.KeysURL = cmp.Or(pa.in.KeysURL, sv.old.KeysURL)
		if provider.Preset(pa.in.Preset) != nil {
			if !pa.req.PresetBalance || !provider.TakesBalanceQuery(*sv.old) {
				pa.in.BalanceURL = cmp.Or(pa.in.BalanceURL, sv.old.BalanceURL)
				pa.in.BalancePath = cmp.Or(pa.in.BalancePath, sv.old.BalancePath)
				pa.in.BalanceMethod = cmp.Or(pa.in.BalanceMethod, sv.old.BalanceMethod)
			}
			pa.in.ModelsURL = cmp.Or(pa.in.ModelsURL, sv.old.ModelsURL)
		}
		if pa.req.MediaURL == nil {
			pa.in.MediaURL = sv.old.MediaURL
		}
		if pa.req.MediaAPI == nil {
			pa.in.MediaAPI = sv.old.MediaAPI
		}
		if pa.req.QuotaGroups == nil {
			pa.in.QuotaGroups = sv.old.QuotaGroups
		}
	}
}

// finish ticks the new picks for the agents, adds the keys pasted beside
// the key, sets the model preferences, fetches the list a new key may
// change, then the limits that name a model of it.
func (sv *providerSave) finish() bool {
	pa := sv.pa
	rw, r := sv.rw, sv.r
	// the models ticked here that weren't before are ticked for the
	// agents shown only their picks that take a provider's in
	// (eiyuuzaki2333 on X), so a model isn't ticked twice; before
	// the list is fetched, so a model its vendor adds stays out
	if p, err := provider.Find(pa.in.ID); err == nil {
		if _, err := provider.JoinPicks(*p, sv.old); err != nil {
			fail(rw, err)
			return sv.answer(true)
		}
	}
	if len(sv.moreKeys) > 0 {
		// those it has already are passed over, not an error
		if added, had, err := provider.AddKeys(pa.in.ID, sv.moreKeys, pa.in.KeyProtocol); err != nil && !(added == 0 && had > 0) {
			fail(rw, err)
			return sv.answer(true)
		}
	}
	if len(pa.req.ModelPrefs) > 0 {
		if err := provider.SetModelPrefs(pa.in.ID, pa.req.ModelPrefs); err != nil {
			fail(rw, err)
			return sv.answer(true)
		}
	}
	provider.ForgetBalances()
	if sv.old == nil || sv.old.AccessKeyID != pa.in.AccessKeyID || sv.old.SecretAccessKey != pa.in.SecretAccessKey {
		// the plan's windows are read afresh with the new access key
		provider.ForgetPlanQuotas()
	}
	// a new key means a new vendor list is worth a try; keep it short
	// (not for one switched off, which is asked nothing)
	if p, err := provider.Find(pa.in.ID); err == nil && p.Ready() && !p.Off {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		// and each key it didn't have before is given the models
		// its own list has, beside it (PrefillNewKeys)
		had := map[string]map[string]bool{pa.in.ID: {}}
		if sv.old != nil {
			for _, k := range sv.old.KeyList() {
				had[pa.in.ID][k.ID] = true
			}
		}
		var wg sync.WaitGroup
		wg.Go(func() { provider.PrefillNewKeys(ctx, had, pa.in.ID) })
		if sv.old == nil || sv.old.Key != p.Key {
			if _, err := p.Fetch(ctx); err != nil {
				// a key its vendor's other place keeps (Sidrune AI's
				// China key at Global): the provider moves there
				if q, at := provider.MoveToKeyPlace(ctx, *p, err); at != "" {
					pa.placed = at
					q.Fetch(ctx)
				}
			}
		}
		wg.Wait()
		cancel()
	}
	// after the list is fetched: a limit has to name a model it has
	if pa.req.Outputs != nil {
		if err := provider.SetModelOutputs(pa.in.ID, pa.req.Outputs); err != nil {
			fail(rw, err)
			return sv.answer(true)
		}
	}
	if pa.req.Compacts != nil {
		if err := provider.SetModelCompacts(pa.in.ID, pa.req.Compacts); err != nil {
			fail(rw, err)
			return sv.answer(true)
		}
	}
	return false
}

// key answers the saved key, one account's or every one, for the editor's
// Show and Copy.
func (pa *providerTurn) key() bool {
	rw := pa.rw
	// the saved key, for the editor's Show button; it never
	// leaves this machine (the panel is served on loopback).
	// With Account, the key of that id: each of several keys'
	// rows copies its own (#1480). With AllKeys, every one of
	// them, one a line, as Paste several takes them in another
	// magpie (@emilochen on X); never logged.
	if pa.req.AllKeys {
		keys, err := provider.AllKeys(pa.in.ID)
		if err != nil {
			fail(rw, err)
			return true
		}
		writeJSON(rw, map[string]any{"key": strings.Join(keys, "\n"), "count": len(keys)})
		return true
	}
	if pa.req.Account != "" {
		k, err := provider.KeyOf(pa.in.ID, pa.req.Account)
		if err != nil {
			fail(rw, err)
			return true
		}
		writeJSON(rw, map[string]string{"key": k})
		return true
	}
	p, err := provider.Find(pa.in.ID)
	if err != nil {
		fail(rw, err)
		return true
	}
	writeJSON(rw, map[string]string{"key": p.Key})
	return true
}

// setting sets one of the editor's switches or fields, each saved alone.
func (pa *providerTurn) setting() bool {
	rw, r := pa.rw, pa.r
	// one of the editor's switches or fields, set alone
	switch r.PathValue("action") {
	case "name":
		// the agents' own model lists follow, through catalog.Changed
		if err := provider.SetModelName(pa.in.ID+"/"+pa.req.Model, pa.req.ModelName); err != nil {
			fail(rw, err)
			return true
		}
	case "efforts":
		if err := provider.SetModelEfforts(pa.in.ID+"/"+pa.req.Model, pa.req.Efforts); err != nil {
			fail(rw, err)
			return true
		}
	case "images":
		if err := provider.SetModelImage(pa.in.ID+"/"+pa.req.Model, pa.req.Images); err != nil {
			fail(rw, err)
			return true
		}
	case "arrange":
		// Promoting the first row is the same account switch as Make first:
		// keep the agents' catalogs in sync with the new primary sign-in.
		var err error
		pa.moved, err = reseat(func() error { return provider.SetAccountOrder(pa.in.ID, pa.req.AccountOrder) })
		if err != nil {
			fail(rw, err)
			return true
		}
	case "accountmodels":
		if err := provider.SetAccountModels(pa.in.ID, pa.req.Account, pa.req.Allow, pa.req.Offered...); err != nil {
			fail(rw, err)
			return true
		}
	case "agentaccount":
		// the account or key Agent uses alone, "" for every one
		if err := provider.SetAgentAccount(pa.in.ID, usage.AgentOf(pa.req.Agent), pa.req.Account); err != nil {
			fail(rw, err)
			return true
		}
	case "keylisted":
		// the models the key Account's own fetched list has, for the
		// key picker's Select all available; nothing saved
		ms := provider.KeyListed(pa.in.ID, pa.req.Account)
		writeJSON(rw, map[string]any{"models": ms, "known": ms != nil})
		return true
	case "accountcap":
		if err := provider.SetAccountCap(pa.in.ID, pa.req.Account, pa.req.Cap); err != nil {
			fail(rw, err)
			return true
		}
	case "accountname":
		if err := provider.SetAccountName(pa.in.ID, pa.req.Account, pa.req.Alias); err != nil {
			fail(rw, err)
			return true
		}
	case "windowcap":
		if len(pa.req.Windows) == 0 {
			pa.req.Windows = []string{pa.req.Window}
		}
		set := func() error { return provider.SetWindowCaps(pa.in.ID, pa.req.Account, pa.req.Windows, pa.req.Cap) }
		if pa.req.Amount != nil {
			// a fixed amount of the window's unit, 0 to lift it
			set = func() error {
				return provider.SetWindowAmount(pa.in.ID, pa.req.Account, pa.req.Windows, *pa.req.Amount)
			}
		}
		if err := set(); err != nil {
			fail(rw, err)
			return true
		}
	case "accountconcurrency":
		if err := provider.SetAccountConcurrency(pa.in.ID, pa.req.Account, pa.req.Limit); err != nil {
			fail(rw, err)
			return true
		}
	case "keyspendcap":
		var c *provider.SpendCap
		if pa.req.Spend != nil && (pa.req.Spend.USD > 0 || pa.req.Spend.CNY != nil) {
			c = &provider.SpendCap{USD: pa.req.Spend.USD, CNY: pa.req.Spend.CNY, Period: pa.req.Spend.Period, Monthly: pa.req.Spend.Monthly}
		}
		if err := provider.SetKeySpendCap(pa.in.ID, pa.req.Account, c); err != nil {
			fail(rw, err)
			return true
		}
	case "budget":
		var c *provider.SpendCap
		// a spend given is a budget, checked: none (null) takes it
		// off, an amount of 0 or below is refused, never taken for off
		if pa.req.Spend != nil {
			c = &provider.SpendCap{USD: pa.req.Spend.USD, CNY: pa.req.Spend.CNY}
		}
		if err := provider.SetBudget(pa.in.ID, pa.req.Period, c); err != nil {
			fail(rw, err)
			return true
		}
	case "keyownbalance":
		var b *provider.OwnBalance
		switch {
		case pa.req.Balance == nil:
		case pa.req.Currency == "cny":
			b = &provider.OwnBalance{CNY: pa.req.Balance}
		case pa.req.Currency == "" || pa.req.Currency == "usd":
			b = &provider.OwnBalance{USD: *pa.req.Balance}
		default:
			fail(rw, fmt.Errorf("a balance is in usd or cny, not %q", pa.req.Currency))
			return true
		}
		if err := provider.SetKeyOwnBalance(pa.in.ID, pa.req.Account, b); err != nil {
			fail(rw, err)
			return true
		}
	case "keybalancerefill":
		if err := provider.SetKeyBalanceRefill(pa.in.ID, pa.req.Account, pa.req.Refill); err != nil {
			fail(rw, err)
			return true
		}
	case "keyexpiring":
		var err error
		switch {
		case pa.req.Expiring == nil:
			err = provider.ClearKeyExpiring(pa.in.ID, pa.req.Account)
		case pa.req.Remove:
			err = provider.RemoveKeyExpiring(pa.in.ID, pa.req.Account, *pa.req.Expiring)
		default:
			err = provider.AddKeyExpiring(pa.in.ID, pa.req.Account, *pa.req.Expiring)
		}
		if err != nil {
			fail(rw, err)
			return true
		}
	case "accountweight":
		if err := provider.SetAccountWeight(pa.in.ID, pa.req.Account, pa.req.Weight); err != nil {
			fail(rw, err)
			return true
		}
	case "route":
		if err := provider.SetRouting(pa.in.ID, pa.in.Routing); err != nil {
			fail(rw, err)
			return true
		}
	case "off", "on":
		// switched off, it stays with its keys, but agents are given
		// none of its models; the files they keep them in follow,
		// through catalog.Changed, and the agents on one of its models
		// are moved to another
		var err error
		if pa.moved, err = reseat(func() error {
			return provider.SetOff(pa.in.ID, r.PathValue("action") == "off")
		}); err != nil {
			fail(rw, err)
			return true
		}
		provider.ForgetBalances()
	case "keeplogin":
		// Codex or Claude Code stays signed in to the first account, or
		// to one of the user's choosing (keepLoginAs), which signs it in
		// to that one now, and back to the first when let go (#524)
		var err error
		pa.moved, err = reseat(func() error {
			if pa.in.KeepLogin && pa.in.KeepLoginAs != "" {
				return provider.SetKeepLoginAs(pa.in.ID, pa.in.KeepLoginAs)
			}
			return provider.SetKeepLogin(pa.in.ID, pa.in.KeepLogin)
		})
		if err != nil {
			fail(rw, err)
			return true
		}
	case "switchonly":
		// magpie only switches Codex's own sign-in, its requests going
		// straight to OpenAI, or routes them for failover again
		// (#1907); the agent's config follows at once
		if err := provider.SetSwitchOnly(pa.in.ID, pa.in.SwitchOnly); err != nil {
			fail(rw, err)
			return true
		}
	case "restartapp":
		// the Codex app's app-server restarted for an account change
		// magpie makes by itself, or left be (atom0964 on Discord)
		if err := provider.SetRestartApp(pa.in.ID, pa.in.RestartApp); err != nil {
			fail(rw, err)
			return true
		}
	case "autoswitch":
		// Codex or Claude Code moved to the next account by itself, or
		// left to the manual pick (#8542); agy keeps its off-by-default
		// switch (#1908)
		if err := provider.SetAutoSwitch(pa.in.ID, pa.in.AutoSwitch); err != nil {
			fail(rw, err)
			return true
		}
	case "keepself":
		// a Remote magpie that is this magpie, used anyway or left out
		// (hanslin1666 on Discord)
		if err := provider.SetKeepSelf(pa.in.ID, pa.in.KeepSelf); err != nil {
			fail(rw, err)
			return true
		}
	case "thisdevice":
		// kept on this computer: sync neither sends the provider out nor
		// lets another computer's copy replace or remove it (treydtw on X)
		if err := provider.SetThisDevice(pa.in.ID, pa.in.ThisDevice); err != nil {
			fail(rw, err)
			return true
		}
	case "capstop":
		// a request ends at the accounts' caps, 429, or goes on to the
		// fallbacks (plugins#349)
		if err := provider.SetCapStop(pa.in.ID, pa.in.CapStop); err != nil {
			fail(rw, err)
			return true
		}
	case "capcareful":
		// usage read again near a cap, an account held while it can't
		// be (plugins#349)
		if err := provider.SetCapCareful(pa.in.ID, pa.in.CapCareful); err != nil {
			fail(rw, err)
			return true
		}
	case "affinity":
		if err := provider.SetAffinity(pa.in.ID, pa.in.Affinity); err != nil {
			fail(rw, err)
			return true
		}
	case "sink":
		if err := provider.SetSink(pa.in.ID, pa.in.Sink); err != nil {
			fail(rw, err)
			return true
		}
	case "usefirst":
		// ahead of the other providers where Smart weighs them
		// together (hzh_1119 on Discord)
		if err := provider.SetUseFirst(pa.in.ID, pa.in.UseFirst); err != nil {
			fail(rw, err)
			return true
		}
	case "standin":
		// never a fallback for another model's request, so a local
		// model's request can't reach a vendor that bans for it
		// (sonnnnnnnnnnnna on X), or one again
		if err := provider.SetNoStandIn(pa.in.ID, pa.in.NoStandIn); err != nil {
			fail(rw, err)
			return true
		}
	}
	return false
}

// test asks the provider, saved or as the form has it, whether its models
// answer; nothing is kept.
func (pa *providerTurn) test() bool {
	rw, r := pa.rw, pa.r
	var p *provider.Provider
	if pa.req.New {
		// an Add form's provider before its Save, a copy's or a new
		// one's, as the form has it: asked, never kept
		q, err := unsavedProvider(pa.in, pa.req.CopyOf)
		if err != nil {
			fail(rw, err)
			return true
		}
		q = withCerts(typed(q, pa.in, pa.req.Proxy, pa.req.InsecureTLS, pa.req.HTTP1), &q, pa.req.ClientCert, pa.req.ClientKey, pa.req.ServerCA, pa.req.ServerPin, pa.req.Resolve, pa.req.Addresses)
		p, pa.req.Typed = &q, false
	} else {
		var err error
		if p, err = provider.Find(pa.in.ID); err != nil {
			fail(rw, err)
			return true
		}
	}
	// the account or key the test is pinned to (provider.TestOn;
	// tmr11235 on X: "Test on account…" was posted but never read)
	ctx := provider.TestOn(r.Context(), pa.req.Account)
	if pa.req.Run != "" {
		var stop context.CancelFunc
		ctx, stop = context.WithCancel(ctx)
		defer stop()
		testRuns.Store(pa.req.Run, stop)
		defer testRuns.Delete(pa.req.Run)
	}
	saved := *p
	if pa.req.Typed {
		q := withCerts(typed(*p, pa.in, pa.req.Proxy, pa.req.InsecureTLS, pa.req.HTTP1), p, pa.req.ClientCert, pa.req.ClientKey, pa.req.ServerCA, pa.req.ServerPin, pa.req.Resolve, pa.req.Addresses)
		p = &q
	}
	if len(pa.req.Test) > 0 {
		// an image model's test draws a picture, which takes longer;
		// every key's, a minute more a key, ten at most
		wait, every := 3*time.Minute, pa.req.Every && pa.req.Account == ""
		if every {
			wait = min(10*time.Minute, wait+time.Duration(len(p.KeysOn()))*time.Minute)
		}
		ctx, cancel := context.WithTimeout(provider.TestAs(ctx, pa.req.As), wait)
		defer cancel()
		if every {
			if ks := p.TestEveryKey(ctx, pa.req.Test); ks != nil {
				writeJSON(rw, map[string]any{"keys": ks})
				return true
			}
		}
		writeJSON(rw, map[string]any{"results": p.TestModels(ctx, pa.req.Test)})
		return true
	}
	ctx, cancel := context.WithTimeout(provider.TestAs(ctx, pa.req.As), 25*time.Second)
	defer cancel()
	if pa.req.New {
		// no saved provider to send back
		writeJSON(rw, map[string]any{"results": p.Test(ctx)})
		return true
	}
	writeJSON(rw, struct {
		Results  []provider.Result `json:"results"`
		Provider providerJSON      `json:"provider"`
	}{p.Test(ctx), providerInfo(saved)})
	return true
}

// detect finds which APIs answer at the URL typed; nothing is written.
func (pa *providerTurn) detect() bool {
	rw, r := pa.rw, pa.r
	// which APIs answer at the URL typed (Model, or one from the
	// list for each), the form as it stands: a new provider's,
	// or a saved one's with its key when none is typed — a copy
	// not saved yet with the key of the one it copies (CopyOf),
	// as its Add takes it. Nothing is written: the provider is
	// only asked, never kept, listed or routed to (#1545).
	var p provider.Provider
	from := pa.in.ID
	if from == "" && pa.req.New {
		from = pa.req.CopyOf
	}
	if from != "" {
		saved, err := provider.Find(from)
		if err != nil {
			fail(rw, err)
			return true
		}
		p = *saved
	}
	p = withCerts(typed(p, pa.in, pa.req.Proxy, pa.req.InsecureTLS, pa.req.HTTP1), &p, pa.req.ClientCert, pa.req.ClientKey, pa.req.ServerCA, pa.req.ServerPin, pa.req.Resolve, pa.req.Addresses)
	if strings.TrimSpace(pa.req.Base) != "" {
		// an API whose URL the form sent blank (the one the Base
		// URL is typed for, which the editor leaves out) is asked
		// at the URL typed, as a new provider's is: a saved one's
		// URL for it is what the form is changing. Kept, it was
		// asked whatever was typed (@roeaeor on X: every Detect
		// asked the saved …/v1/responses)
		for _, f := range []struct {
			to *string
			v  string
		}{{&p.Chat, pa.in.Chat}, {&p.Responses, pa.in.Responses}, {&p.Anthropic, pa.in.Anthropic}, {&p.Gemini, pa.in.Gemini}} {
			if strings.TrimSpace(f.v) == "" {
				*f.to = ""
			}
		}
	}
	if strings.TrimSpace(pa.in.Decide) != "" {
		// a decision API is asked its smallest question, at
		// POST …/systemone (#647)
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		writeJSON(rw, map[string]any{"results": []provider.Detection{p.DetectDecide(ctx, pa.req.Model)}})
		return true
	}
	if len(pa.req.DetectModels) > 0 {
		// model by model, a few at a time (01huadalang: 应该能
		// 看出来选择的模型支持情况)
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		each, sum, err := p.DetectModels(ctx, pa.req.Base, pa.req.DetectModels)
		if err != nil {
			fail(rw, err)
			return true
		}
		writeJSON(rw, map[string]any{"results": sum, "models": each})
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	got, err := p.Detect(ctx, pa.req.Base, pa.req.Model, pa.req.Picked...)
	if err != nil {
		fail(rw, err)
		return true
	}
	writeJSON(rw, map[string]any{"results": got})
	return true
}

// balance checks the balance as the form has it, before a Save.
func (pa *providerTurn) balance() bool {
	rw, r := pa.rw, pa.r
	// the editor's check of a balance as it stands in the form,
	// before a Save: the saved provider with the form's URL, field,
	// headers and token (a blank one keeping the saved)
	p, err := provider.Find(pa.in.ID)
	if err != nil {
		fail(rw, err)
		return true
	}
	q := *p
	q.BalanceURL, q.BalancePath = strings.TrimSpace(pa.in.BalanceURL), strings.TrimSpace(pa.in.BalancePath)
	q.BalanceMethod = pa.in.BalanceMethod
	if pa.req.NoBalanceProbe != nil {
		q.NoBalanceProbe = *pa.req.NoBalanceProbe
	}
	if q.BalanceURL == "" {
		// no URL named: the check looks for one again, whatever was
		// found before (provider.ForgetBalanceProbe)
		provider.ForgetBalanceProbe(q)
	}
	if pa.in.Headers != nil {
		q.Headers = pa.in.Headers
	}
	if pa.in.BalanceToken != "" {
		q.BalanceToken = pa.in.BalanceToken
	} else if pa.req.ClearBalanceToken {
		q.BalanceToken = ""
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if pa.req.QuotaGroups != nil {
		q.QuotaGroups = provider.NormalQuotaGroups(*pa.req.QuotaGroups)
	}
	amount, ok, groups, err := provider.BalanceWithGroups(ctx, q)
	out := map[string]any{"ok": ok, "amount": amount}
	if len(groups) > 0 {
		out["groups"] = groups
	}
	if err != nil {
		out["error"] = err.Error()
	}
	if u, field, looked := provider.BalanceFound(q); looked {
		// asked where relays tell a key its balance: where, or that
		// neither told it
		out["looked"], out["found"], out["foundField"] = true, u, field
		out["undetected"] = u == ""
	}
	writeJSON(rw, out)
	return true
}

// peekcert reads the certificate the form's HTTPS address shows, for the
// editor to offer it to be trusted.
func (pa *providerTurn) peekcert() bool {
	rw, r := pa.rw, pa.r
	// the certificate the form's HTTPS address shows, taken
	// unchecked, for its editor to offer it to be trusted
	// (provider.ServerPin, Zhangzhangi on X)
	var p provider.Provider
	if pr, err := provider.FromPreset(pa.in.Preset); err == nil {
		p = pr
	}
	if old, err := provider.Find(pa.in.ID); err == nil && pa.in.ID != "" {
		p = *old
	}
	p = withCerts(typed(p, pa.in, pa.req.Proxy, pa.req.InsecureTLS, pa.req.HTTP1), &p, pa.req.ClientCert, pa.req.ClientKey, pa.req.ServerCA, pa.req.ServerPin, pa.req.Resolve, pa.req.Addresses)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	seen, err := p.PeekServerCert(ctx)
	if err != nil {
		fail(rw, err)
		return true
	}
	writeJSON(rw, seen)
	return true
}

// list fetches the vendor's list for the form as it stands; nothing is
// saved.
func (pa *providerTurn) list() bool {
	rw, r := pa.rw, pa.r
	// the vendor's list for the form as it stands, nothing saved:
	// the add form's Fetch models, picked from before the provider
	// is (#578: 添加供应商的时候，希望添加可以获取全模型的按钮)
	var p provider.Provider
	if pr, err := provider.FromPreset(pa.in.Preset); err == nil {
		p = pr
	}
	if p.Name == "" {
		p.Name = cmp.Or(strings.TrimSpace(pa.in.Name), "the vendor")
	}
	p = withCerts(typed(p, pa.in, pa.req.Proxy, pa.req.InsecureTLS, pa.req.HTTP1), &p, pa.req.ClientCert, pa.req.ClientKey, pa.req.ServerCA, pa.req.ServerPin, pa.req.Resolve, pa.req.Addresses)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	all, err := p.ListAll(ctx)
	if err != nil {
		fail(rw, err)
		return true
	}
	type listed struct {
		ID   string `json:"id"`
		Name string `json:"name,omitempty"`
	}
	ms := catalog.Chat(all)
	out := make([]listed, 0, len(ms))
	for _, m := range ms {
		x := listed{ID: m.ID}
		if m.Name != m.ID {
			x.Name = m.Name
		}
		out = append(out, x)
	}
	// embedding and rerank models need no pick: they are served
	// on /v1/embeddings and /v1/rerank as listed (heatonz), and
	// the form lists them by kind, as a saved provider's editor
	// does (solider1394 on X: a count alone read as no models)
	var embed, rerank, transcribe, speech []string
	for _, m := range all {
		switch m.Serves {
		case catalog.ServesEmbedding:
			embed = append(embed, m.ID)
		case catalog.ServesRerank:
			rerank = append(rerank, m.ID)
		case catalog.ServesTranscription:
			transcribe = append(transcribe, m.ID)
		case catalog.ServesSpeech:
			speech = append(speech, m.ID)
		}
	}
	writeJSON(rw, map[string]any{"models": out, "embedIds": embed, "rerankIds": rerank, "transcribeIds": transcribe, "speechIds": speech, "apiModels": len(embed)+len(rerank)+len(transcribe)+len(speech) > 0})
	return true
}

// models fetches the saved provider's list again, as the user's own
// refresh does.
func (pa *providerTurn) models() bool {
	rw, r := pa.rw, pa.r
	p, err := provider.Find(pa.in.ID)
	if err != nil {
		fail(rw, err)
		return true
	}
	// as long as the plugins' host bounds one providers RPC itself
	// (30s, plugin.refreshDeadline): a plugin's Fetch models is one
	// listing of every provider, which may spend all of it (#4065)
	// the user's own refresh: a plugin that keeps its list asks
	// its vendor again (plugin.UserRefresh)
	ctx, cancel := context.WithTimeout(plugin.UserRefresh(r.Context()), 30*time.Second)
	defer cancel()
	ask := *p
	if pa.req.Typed {
		ask = withCerts(typed(*p, pa.in, pa.req.Proxy, pa.req.InsecureTLS, pa.req.HTTP1), p, pa.req.ClientCert, pa.req.ClientKey, pa.req.ServerCA, pa.req.ServerPin, pa.req.Resolve, pa.req.Addresses)
	}
	// the list before, for how the fetched one differs from it
	before, had := p.ListedIDs()
	ms, dropped, err := ask.Refetch(ctx)
	if err != nil {
		fail(rw, err)
		return true
	}
	// the picks the vendor's list no longer has are gone from
	// the saved provider: the editor takes them out of its draft
	// too, or its Save wrote them back
	if q, err := provider.Find(p.ID); err == nil {
		p = q
	}
	if p.IsRemoteMagpie() || p.IsPlugin() {
		// and those set aside before it: another magpie's list
		// is followed in the background, so an editor opened
		// before still holds a pick that list dropped, and its
		// Save put it back (CryptoSarom on X); so is a plugin's,
		// whose listing after a sign-out sets aside the models
		// only the removed account listed
		for _, m := range p.Delisted {
			if !slices.Contains(dropped, m) {
				dropped = append(dropped, m)
			}
		}
	}
	writeJSON(rw, struct {
		Count   int      `json:"count"`
		Dropped []string `json:"dropped,omitempty"`
		// Change is how the list differs from the one fetched
		// before it, none on a first fetch (chen on Discord)
		Change   *provider.ListChange `json:"change,omitempty"`
		Provider providerJSON         `json:"provider"`
	}{fetchedCount(*p, len(ms)), dropped, p.ListChangeSince(before, had), providerInfo(*p)})
	return true
}
