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

// providerAction is POST /api/provider/{action}: one change to a saved
// provider, or a test of one being set up, named by the action.
func providerAction(rw http.ResponseWriter, r *http.Request) {
	var req struct {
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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(rw, err)
		return
	}
	in := req.Provider
	if !provider.BillingOK(in.Billing) {
		fail(rw, fmt.Errorf("billing is plan, payg or empty, not %q", in.Billing))
		return
	}
	if req.NoModels != nil {
		in.NoModels = *req.NoModels
	}
	if req.BestInFamily != nil {
		in.BestInFamily = *req.BestInFamily
	}
	if req.FreeOnly != nil {
		in.FreeOnly = *req.FreeOnly
	}
	if req.ListOff != nil {
		in.ListOff = *req.ListOff
	}
	if req.Routing != nil {
		in.Routing = *req.Routing
	}
	if req.Affinity != nil {
		in.Affinity = *req.Affinity
	}
	if req.Sink != nil {
		in.Sink = *req.Sink
	}
	if req.NativeCompaction != nil {
		in.NativeCompaction = *req.NativeCompaction
	}
	if req.PassUserAgent != nil {
		in.MagpieUserAgent = !*req.PassUserAgent
	}
	if req.AuthHeader != nil {
		in.AuthHeader = *req.AuthHeader
	}
	var moved []struct{}
	var agyMoved []provider.ImportedAccount
	var placed string // the name of the region a saved provider was moved to, its key being that place's
	switch r.PathValue("action") {
	case "show":
		// a signed-in account the user removed, back with its picks
		if err := provider.ShowAccount(in.ID); err != nil {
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
		if in.Models != nil && !in.NoModels {
			var err error
			if moved, err = reseat(func() error { return provider.SetModels(in.ID, in.Models) }); err != nil {
				fail(rw, err)
				return
			}
		}
		ctx, cancel := moveContext(r)
		defer cancel()
		if err := moveProvider(ctx, in.ID); err != nil {
			failMove(rw, err)
			return
		}
	case "adopt":
		// a built-in subscription not signed in to, onto its plugin
		// first: the plugin installed, and its sign-in the plugin's
		ctx, cancel := moveContext(r)
		defer cancel()
		if err := adoptProvider(ctx, in.ID); err != nil {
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
		if err := provider.QuietAccount(in.ID); err != nil {
			fail(rw, err)
			return
		}
	case "tuck", "untuck":
		// a removed account hidden from the Add sheet's "Removed from
		// magpie" too, or listed there again (#116)
		if err := provider.TuckAccount(in.ID, r.PathValue("action") == "tuck"); err != nil {
			fail(rw, err)
			return
		}
	case "forget":
		// a removed account signed out for good: adding it back
		// later signs in afresh rather than bringing it back (#694)
		if err := provider.ForgetAccount(in.ID); err != nil {
			fail(rw, err)
			return
		}
	case "save":
		// a socket= it doesn't know is refused, not saved as the default
		if req.Socket != nil {
			mode, ok := provider.ParseSocket(*req.Socket)
			if !ok {
				fail(rw, fmt.Errorf("socket=auto|on|off|default, not %q", *req.Socket))
				return
			}
			*req.Socket = mode
		}
		// a preset needs nothing but the key; a saved provider keeps
		// its key when the form left it blank
		if pr, err := provider.FromPreset(in.Preset); err == nil && in.Chat == "" && in.Responses == "" && in.Anthropic == "" && in.Gemini == "" {
			pr.Key, pr.Models, pr.Fallback, pr.Headers, pr.BalanceToken, pr.Contexts = in.Key, in.Models, in.Fallback, in.Headers, in.BalanceToken, in.Contexts
			pr.MaxImages = in.MaxImages
			pr.ZhipuTeam = in.ZhipuTeam
			pr.NoModels = in.NoModels
			pr.BestInFamily = in.BestInFamily
			pr.FreeOnly = in.FreeOnly
			pr.ListOff = in.ListOff
			pr.ExtraBody = in.ExtraBody
			pr.ReplyHeaders = in.ReplyHeaders
			pr.PassHeaders = in.PassHeaders
			pr.SecretAccessKey = in.SecretAccessKey
			pr.SessionToken = in.SessionToken
			pr.Vertex = in.Vertex
			pr.Searches = in.Searches
			pr.PinUpstream = in.PinUpstream
			pr.Unredacted = in.Unredacted
			pr.CountFree = in.CountFree
			pr.Billing = in.Billing
			pr.NativeCompaction = in.NativeCompaction
			pr.MagpieUserAgent = in.MagpieUserAgent
			pr.AuthHeader = in.AuthHeader
			// and what its editor sets beside them: how requests spread
			// over its keys, how long a conversation stays, the one
			// rate limited to the back, Unlisted and each key's proxy.
			// A decision-only preset (TypeSafe Jev) has no chat URL, so
			// every save of its editor came here, and In order went
			// back to Smart (fflake33 on Discord)
			pr.Routing, pr.Affinity, pr.Sink = in.Routing, in.Affinity, in.Sink
			pr.Unlisted = in.Unlisted
			// the models unticked in its editor; a body that leaves a
			// kind out (its editor drew without modelorder.js, whose
			// mediaHidden sends them) keeps it, and [] clears it
			for _, h := range []struct{ to, in *[]string }{{&pr.HiddenDrawers, &in.HiddenDrawers}, {&pr.HiddenVideomakers, &in.HiddenVideomakers}, {&pr.HiddenAPIModels, &in.HiddenAPIModels}} {
				if *h.in != nil {
					*h.to = *h.in
				}
			}
			pr.AccountProxies = in.AccountProxies
			if in.Name != "" {
				pr.Name = in.Name
			}
			if in.ID != "" {
				pr.ID = in.ID
			}
			// a decision API's address the user gave, such as the
			// Cloudflare one naming the account
			if d := strings.TrimSpace(in.Decide); d != "" && pr.Decide != "" {
				pr.Decide = d
			}
			in = pr
		}
		// fields the body can't be given are refused, not dropped
		// unseen (#1604)
		if why := provider.ExtraBodyOK(in.ExtraBody); why != "" {
			fail(rw, errors.New(why))
			return
		}
		// and reply headers magpie never passes on (#4145)
		if why := provider.ReplyHeadersOK(in.ReplyHeaders); why != "" {
			fail(rw, errors.New(why))
			return
		}
		// and request headers that carry magpie's key or the
		// connection's own
		if why := provider.RequestHeadersOK(in.PassHeaders); why != "" {
			fail(rw, errors.New(why))
			return
		}
		cc, keepCC, err := concurrencyOf(req.MaxConcurrency)
		if err != nil {
			fail(rw, err)
			return
		}
		in.MaxConcurrency = cc
		ma, keepMA, err := limitOf(req.MaxAccounts, "accounts at once")
		if err != nil {
			fail(rw, err)
			return
		}
		in.MaxAccounts = ma
		ql, keepQL, err := queueOf(req.QueueLimit, "queue length")
		if err != nil {
			fail(rw, err)
			return
		}
		qw, keepQW, err := queueOf(req.QueueWait, "queue wait")
		if err != nil {
			fail(rw, err)
			return
		}
		if err := provider.CheckQueue(ql, qw); err != nil {
			fail(rw, err)
			return
		}
		in.QueueLimit, in.QueueWait = ql, qw
		if req.NoQueue != nil {
			in.NoQueue = *req.NoQueue
		}
		ft, keepFT, err := queueOf(req.FirstToken, "first token wait")
		if err != nil {
			fail(rw, err)
			return
		}
		if ft < 0 || ft > provider.FirstTokenLongest {
			fail(rw, fmt.Errorf("a reply is given from 1 to %d seconds to begin, or 0 for none of its own, not %d", provider.FirstTokenLongest, ft))
			return
		}
		in.FirstToken = ft
		rpm, keepRPM, err := queueOf(req.MaxRPM, "requests a minute")
		if err != nil {
			fail(rw, err)
			return
		}
		if err := provider.CheckRPM(rpm); err != nil {
			fail(rw, err)
			return
		}
		in.MaxRPM = rpm
		sessions, keepSessions, err := queueOf(req.MaxSessions, "conversations at once")
		if err != nil {
			fail(rw, err)
			return
		}
		if err := provider.CheckSessions(sessions); err != nil {
			fail(rw, err)
			return
		}
		in.MaxSessions = sessions
		rate, keepRate, err := priceRateOf(req.PriceRate)
		if err != nil {
			fail(rw, err)
			return
		}
		in.PriceRate = rate
		topUp, keepTopUp, err := topUpRateOf(req.TopUpRate)
		if err != nil {
			fail(rw, err)
			return
		}
		in.TopUpRate = topUp
		every, keepEvery, err := rateReadHoursOf(req.RateReadHours)
		if err != nil {
			fail(rw, err)
			return
		}
		in.RateReadHours = every
		// each key's own rate, by its id (@tnt12231 on X): {} takes
		// them all off, left out they are kept
		for k, r := range in.KeyPriceRates {
			if bad := provider.KeyPriceRateOK(r); bad != "" {
				fail(rw, fmt.Errorf("%s, not %v (key %s)", bad, r, k))
				return
			}
		}
		// each key's factor on its read rate (@YIXIE233 on X): {}
		// takes them all off, left out they are kept
		for k, f := range in.KeyRateFactors {
			if bad := provider.KeyRateFactorOK(f); bad != "" {
				fail(rw, fmt.Errorf("%s, not %v (key %s)", bad, f, k))
				return
			}
		}
		// each API's own rate (@iXerol on X): {} takes them all off,
		// left out they are kept
		for k, r := range in.EndpointPriceRates {
			if ep, err := provider.ParseEndpoint(k); err != nil || string(ep) != k {
				fail(rw, fmt.Errorf("an API is chat, responses, anthropic or gemini, not %q", k))
				return
			}
			if bad := provider.KeyPriceRateOK(r); bad != "" {
				fail(rw, fmt.Errorf("%s, not %v (%s)", bad, r, k))
				return
			}
		}
		wins, keepWins, err := rateWindowsOf(req.RateWindows)
		if err != nil {
			fail(rw, err)
			return
		}
		if !keepWins {
			in.RateWindows = wins
		}
		// many keys pasted into the key field (361 on Discord: a provider
		// added with hundreds): the first is the key, the others its
		// accounts, as Paste several adds them
		var moreKeys []string
		if ks := provider.SplitKeys(in.Key); len(ks) > 1 {
			saved := req.From
			if saved == "" {
				saved = in.ID
			}
			if o, err := provider.Find(saved); req.New || err != nil || o.Key != in.Key {
				in.Key, moreKeys = ks[0], ks[1:]
			}
		}
		if req.AccessKeyID != nil {
			in.AccessKeyID = strings.TrimSpace(*req.AccessKeyID)
		}
		if req.MediaURL != nil {
			in.MediaURL = *req.MediaURL
		}
		if req.MediaAPI != nil {
			in.MediaAPI = *req.MediaAPI
		}
		if req.QuotaGroups != nil {
			in.QuotaGroups = *req.QuotaGroups
		}
		in.SecretAccessKey = strings.TrimSpace(in.SecretAccessKey)
		in.SessionToken = strings.TrimSpace(in.SessionToken)
		var old *provider.Provider
		if req.New && in.NativeCompaction && !in.CarriesCompaction() {
			fail(rw, fmt.Errorf("%s can't carry Codex's native compaction: only a provider with a Responses API, a ChatGPT account or GitHub Copilot can", cmp.Or(in.Name, in.ID)))
			return
		}
		if req.New {
			// a second one of a preset, or a name already in use, is
			// added beside the first under the next free id
			if req.Proxy != nil {
				in.Proxy = *req.Proxy
			}
			if req.InsecureTLS != nil {
				in.InsecureTLS = *req.InsecureTLS
			}
			in = withCerts(in, nil, req.ClientCert, req.ClientKey, req.ServerCA, req.ServerPin, req.Resolve, req.Addresses)
			if req.HTTP1 != nil {
				in.HTTP1 = *req.HTTP1
			}
			if req.Socket != nil {
				in.Socket, _ = provider.ParseSocket(*req.Socket)
			}
			if req.LimitRestOff != nil {
				in.LimitRestOff = *req.LimitRestOff
			}
			if req.LimitRestCap != nil {
				in.LimitRestCap = *req.LimitRestCap
			}
			if req.RetryInPlaceOff != nil {
				in.RetryInPlaceOff = *req.RetryInPlaceOff
			}
			if req.NoBalanceProbe != nil {
				in.NoBalanceProbe = *req.NoBalanceProbe
			}
			if req.UpstreamProviders != nil {
				in.UpstreamProviders = *req.UpstreamProviders && in.IsRemoteMagpie()
			}
			if req.ImageFilesOff != nil {
				in.ImageFilesOff = *req.ImageFilesOff
			}
			if req.Flex != nil {
				in.Flex = *req.Flex
			}
			if req.PassErrors != nil {
				in.PassErrors = *req.PassErrors
			}
			if req.StreamOff != nil {
				in.StreamOff = *req.StreamOff
			}
			add := provider.Add
			if req.CopyOf != "" {
				add = func(p provider.Provider) (string, error) { return provider.AddCopy(p, req.CopyOf) }
			}
			id, err := add(in)
			if err != nil {
				fail(rw, err)
				return
			}
			in.ID = id
		} else {
			// a rename saves the rest under the id it had, then moves it
			to := strings.ToLower(strings.TrimSpace(in.ID))
			rename := req.From != "" && req.From != to
			if rename {
				if to == "" || to != provider.Slug(to) {
					fail(rw, fmt.Errorf("a provider's id must be lowercase letters, digits and dashes, not %q", in.ID))
					return
				}
				in.ID = req.From
			}
			old, _ = provider.Find(in.ID)
			if req.Proxy != nil {
				in.Proxy = *req.Proxy
			} else if old != nil {
				in.Proxy = old.Proxy
			}
			if req.InsecureTLS != nil {
				in.InsecureTLS = *req.InsecureTLS
			} else if old != nil {
				in.InsecureTLS = old.InsecureTLS
			}
			in = withCerts(in, old, req.ClientCert, req.ClientKey, req.ServerCA, req.ServerPin, req.Resolve, req.Addresses)
			if req.HTTP1 != nil {
				in.HTTP1 = *req.HTTP1
			} else if old != nil {
				in.HTTP1 = old.HTTP1
			}
			if req.Socket != nil {
				in.Socket, _ = provider.ParseSocket(*req.Socket)
			} else if old != nil {
				in.Socket = old.Socket
			}
			if req.LimitRestOff != nil {
				in.LimitRestOff = *req.LimitRestOff
			} else if old != nil {
				in.LimitRestOff = old.LimitRestOff
			}
			if req.LimitRestCap != nil {
				in.LimitRestCap = *req.LimitRestCap
			} else if old != nil {
				in.LimitRestCap = old.LimitRestCap
			}
			if req.RetryInPlaceOff != nil {
				in.RetryInPlaceOff = *req.RetryInPlaceOff
			} else if old != nil {
				in.RetryInPlaceOff = old.RetryInPlaceOff
			}
			if req.NoBalanceProbe != nil {
				in.NoBalanceProbe = *req.NoBalanceProbe
			} else if old != nil {
				in.NoBalanceProbe = old.NoBalanceProbe
			}
			if req.UpstreamProviders != nil {
				in.UpstreamProviders = *req.UpstreamProviders && in.IsRemoteMagpie()
			} else if old != nil {
				in.UpstreamProviders = old.UpstreamProviders
			}
			// DeepSeek's images sent inline, set here or with `magpie
			// provider set <id> image-files=off` (#5407)
			if req.ImageFilesOff != nil {
				in.ImageFilesOff = *req.ImageFilesOff
			} else if old != nil {
				in.ImageFilesOff = old.ImageFilesOff
			}
			// Ark's Flex, set here or with `magpie provider set <id>
			// flex=on`
			if req.Flex != nil {
				in.Flex = *req.Flex
			} else if old != nil {
				in.Flex = old.Flex
			}
			if req.PassErrors != nil {
				in.PassErrors = *req.PassErrors
			} else if old != nil {
				in.PassErrors = old.PassErrors
			}
			if req.StreamOff != nil {
				in.StreamOff = *req.StreamOff
			} else if old != nil {
				in.StreamOff = old.StreamOff
			}
			if keepCC && old != nil {
				in.MaxConcurrency = old.MaxConcurrency
			}
			if keepMA && old != nil {
				in.MaxAccounts = old.MaxAccounts
			}
			if keepQL && old != nil {
				in.QueueLimit = old.QueueLimit
			}
			if keepQW && old != nil {
				in.QueueWait = old.QueueWait
			}
			if req.NoQueue == nil && old != nil {
				in.NoQueue = old.NoQueue
			}
			if keepFT && old != nil {
				in.FirstToken = old.FirstToken
			}
			if keepRPM && old != nil {
				in.MaxRPM = old.MaxRPM
			}
			if keepSessions && old != nil {
				in.MaxSessions = old.MaxSessions
			}
			if keepRate && old != nil {
				in.PriceRate = old.PriceRate
			}
			if keepTopUp && old != nil {
				in.TopUpRate = old.TopUpRate
			}
			if keepEvery && old != nil {
				in.RateReadHours = old.RateReadHours
			}
			if in.TopUpRate > 0 && (old == nil || old.TopUpRate != in.TopUpRate || old.RateReadHours != in.RateReadHours) {
				defer provider.ReadKeyRatesSoon()
			}
			if in.KeyPriceRates == nil && old != nil {
				in.KeyPriceRates = old.KeyPriceRates
			}
			if in.KeyRateFactors == nil && old != nil {
				in.KeyRateFactors = old.KeyRateFactors
			}
			if in.EndpointPriceRates == nil && old != nil {
				in.EndpointPriceRates = old.EndpointPriceRates
			}
			if keepWins && old != nil {
				in.RateWindows = old.RateWindows
			}
			// how long its keys rest out of quota is set in
			// providers.json or with `magpie provider quota-rest`,
			// which the form doesn't show: kept as it was (#1772)
			if in.QuotaRest == 0 && old != nil {
				in.QuotaRest = old.QuotaRest
			}
			// and the time of day they are back, set with `magpie
			// provider quota-rest <id> until 08:00` (#2008)
			if in.QuotaResetAt == "" && old != nil {
				in.QuotaResetAt = old.QuotaResetAt
			}
			// and the most they sit out while they keep failing, set
			// with `magpie provider rest-cap` (#2008)
			if in.RestCap == 0 && old != nil {
				in.RestCap = old.RestCap
			}
			// and Codex's requests as sent, set with `magpie provider
			// set <id> codex=as-sent` (#1758)
			if !in.CodexAsSent && old != nil {
				in.CodexAsSent = old.CodexAsSent
			}
			// and Antigravity's prompt as written, set with `magpie
			// provider set antigravity prompt=as-written`
			if !in.PromptAsWritten && old != nil {
				in.PromptAsWritten = old.PromptAsWritten
			}
			// and that magpie filled the Gemini URL in once, which the
			// form doesn't send: a URL cleared in it stays cleared
			if !in.GeminiFilled && old != nil {
				in.GeminiFilled = old.GeminiFilled
			}
			// and additional_tools taken, set with `magpie provider
			// set <id> additional-tools=on` (#2660)
			if !in.AdditionalTools && old != nil {
				in.AdditionalTools = old.AdditionalTools
			}
			if !in.AdditionalToolsOff && old != nil {
				in.AdditionalToolsOff = old.AdditionalToolsOff
			}
			// and how long a request to it alone is kept while it is
			// busy, set with `magpie provider set <id> patience=`
			if in.Patience == 0 && old != nil {
				in.Patience = old.Patience
			}
			// each account's own proxy likewise: {} clears them
			if in.AccountProxies == nil && old != nil {
				in.AccountProxies = old.AccountProxies
			}
			// each account's own models are set on their own, with
			// accountmodels
			if old != nil {
				in.AccountModels, in.AccountModelsAll, in.AccountModelsSeen = old.AccountModels, old.AccountModelsAll, old.AccountModelsSeen
			}
			// and their usage caps, with accountcap and windowcap, their
			// limits on requests at once, with accountconcurrency, and
			// their weights, with accountweight
			if old != nil {
				in.AccountCaps, in.AccountWindowCaps, in.AccountWindowAmounts = old.AccountCaps, old.AccountWindowCaps, old.AccountWindowAmounts
				in.AccountConcurrency = old.AccountConcurrency
				in.AccountWeights = old.AccountWeights
				in.AccountNames = old.AccountNames     // with accountname
				in.AgentAccounts = old.AgentAccounts   // with agentaccount
				in.KeySpendCaps = old.KeySpendCaps     // with keyspendcap
				in.Budgets = old.Budgets               // with budget
				in.KeyOwnBalances = old.KeyOwnBalances // with keyownbalance
				in.KeyBalanceAuth = old.KeyBalanceAuth // with keys/balance
				in.KeyAccessKeys = old.KeyAccessKeys   // with keys/accesskey
			}
			// the image models unticked in its editor likewise: []
			// shows them all (321sssrt on X)
			if in.HiddenDrawers == nil && old != nil {
				in.HiddenDrawers = old.HiddenDrawers
			}
			if in.HiddenVideomakers == nil && old != nil {
				in.HiddenVideomakers = old.HiddenVideomakers
			}
			if in.HiddenAPIModels == nil && old != nil {
				in.HiddenAPIModels = old.HiddenAPIModels
			}
			// a Zhipu key's team likewise: {} clears it
			if in.ZhipuTeam == nil && old != nil {
				in.ZhipuTeam = old.ZhipuTeam
			}
			// and its extra body fields: {} clears them
			if in.ExtraBody == nil && old != nil {
				in.ExtraBody = old.ExtraBody
			}
			// and the reply headers passed on: [] clears them
			if in.ReplyHeaders == nil && old != nil {
				in.ReplyHeaders = old.ReplyHeaders
			}
			if in.PassHeaders == nil && old != nil {
				in.PassHeaders = old.PassHeaders
			}
			// Select none likewise, while nothing is picked (#1818)
			if req.NoModels == nil && old != nil {
				in.NoModels = old.NoModels
			}
			// and Best in family (normalize drops it under a pick)
			if req.BestInFamily == nil && old != nil {
				in.BestInFamily = old.BestInFamily
			}
			// and Free only
			if req.FreeOnly == nil && old != nil {
				in.FreeOnly = old.FreeOnly
			}
			// and the list turned off
			if req.ListOff == nil && old != nil {
				in.ListOff = old.ListOff
			}
			// a Volcengine access key likewise: its ID kept when left
			// out or sent blank (an editor opened before the key was
			// given sends ""), its Secret when sent blank, unless the
			// form dropped it (#1821)
			if in.AccessKeyID == "" && old != nil && !req.ClearAccessKey {
				in.AccessKeyID = old.AccessKeyID
			}
			if in.SecretAccessKey == "" && old != nil && !req.ClearAccessKey {
				in.SecretAccessKey = old.SecretAccessKey
			}
			// an AWS access key's session token likewise, while the
			// key is the one it was given with: another key's would
			// only get its requests refused (#7687)
			if in.SessionToken == "" && old != nil && !req.ClearAccessKey && !req.ClearSessionToken && in.AccessKeyID == old.AccessKeyID {
				in.SessionToken = old.SessionToken
			}
			// and a Vertex AI provider's project and credentials
			if in.Vertex == nil && old != nil {
				in.Vertex = old.Vertex
			}
			if in.Key == "" && old != nil {
				in.Key = old.Key
			}
			if in.BalanceToken == "" && old != nil && !req.ClearBalanceToken {
				in.BalanceToken = old.BalanceToken
			}
			if old != nil {
				// the other keys are kept apart, in the Accounts list
				in.Keys = old.Keys
				// the editor's picks, or as they were
				if req.Routing == nil {
					in.Routing = old.Routing
				}
				if req.Affinity == nil {
					in.Affinity = old.Affinity
				}
				if req.Sink == nil {
					in.Sink = old.Sink
				}
				if req.NativeCompaction == nil {
					in.NativeCompaction = old.NativeCompaction
				}
				if req.PassUserAgent == nil {
					in.MagpieUserAgent = old.MagpieUserAgent
				}
				if req.AuthHeader == nil {
					in.AuthHeader = old.AuthHeader
				}
				// its list's schedule and rules are set on their own, from
				// the CLI (#2135)
				in.RefreshEvery, in.AutoInclude = old.RefreshEvery, old.AutoInclude
				in.KeepLogin = old.KeepLogin // set on its own, with keeplogin
				in.KeepLoginAs = old.KeepLoginAs
				in.SwitchOnly, in.RestartApp = old.SwitchOnly, old.RestartApp       // switchonly, restartapp
				in.AutoSwitch, in.AutoSwitchSet = old.AutoSwitch, old.AutoSwitchSet // autoswitch
				in.KeepSelf = old.KeepSelf                                          // keepself
				in.ThisDevice, in.SyncLocal = old.ThisDevice, old.SyncLocal         // thisdevice
				in.CapStop, in.CapCareful = old.CapStop, old.CapCareful             // capstop, capcareful
				in.UseFirst = old.UseFirst                                          // usefirst
				in.NoStandIn = old.NoStandIn                                        // standin
				in.Off = old.Off                                                    // and this with off and on
				if in.Contexts == nil {
					in.Contexts = old.Contexts // a save that doesn't say
				}
				if in.MaxImages == nil {
					in.MaxImages = old.MaxImages // likewise
				}
				if in.Key == old.Key {
					in.KeyName, in.KeyProtocol, in.KeyWeight, in.KeyPlan = old.KeyName, old.KeyProtocol, old.KeyWeight, old.KeyPlan
				}
				// what the editor doesn't show is kept: its tag, website
				// and key page, and on a preset's provider its Models URL
				// too, which only a custom one's editor has a field for,
				// and its Balance URL and field unless its editor drew
				// them (provider.TakesBalanceQuery)
				in.Family = cmp.Or(in.Family, old.Family)
				in.Website = cmp.Or(in.Website, old.Website)
				in.KeysURL = cmp.Or(in.KeysURL, old.KeysURL)
				if provider.Preset(in.Preset) != nil {
					if !req.PresetBalance || !provider.TakesBalanceQuery(*old) {
						in.BalanceURL = cmp.Or(in.BalanceURL, old.BalanceURL)
						in.BalancePath = cmp.Or(in.BalancePath, old.BalancePath)
						in.BalanceMethod = cmp.Or(in.BalanceMethod, old.BalanceMethod)
					}
					in.ModelsURL = cmp.Or(in.ModelsURL, old.ModelsURL)
				}
				if req.MediaURL == nil {
					in.MediaURL = old.MediaURL
				}
				if req.MediaAPI == nil {
					in.MediaAPI = old.MediaAPI
				}
				if req.QuotaGroups == nil {
					in.QuotaGroups = old.QuotaGroups
				}
			}
			// the Base URL's API, as picked in the editor; a save that
			// doesn't say keeps it
			if in.BaseAPI == "" && old != nil {
				in.BaseAPI = old.BaseAPI
			}
			// a save that doesn't say keeps the icon, and where it came from
			if in.Icon == "" && old != nil && in.Preset == "" {
				in.Icon, in.IconFrom = old.Icon, old.IconFrom
			}
			// native compaction only where the wire carries it: a
			// signed-in account is told by the one saved
			if in.NativeCompaction && !in.CarriesCompaction() && (old == nil || old.Account == nil || !old.CarriesCompaction()) {
				fail(rw, fmt.Errorf("%s can't carry Codex's native compaction: only a provider with a Responses API, a ChatGPT account or GitHub Copilot can", cmp.Or(in.Name, in.ID)))
				return
			}
			// the editor's picks are made from the list it shows: a
			// model listed since, served beside the picks and unticked
			// there, stays out (provider.SavePicks)
			if err := provider.SavePicks(in); err != nil {
				fail(rw, err)
				return
			}
			if rename {
				if err := provider.Rename(in.ID, to); err != nil {
					fail(rw, err)
					return
				}
				in.ID = to
			}
		}
		// the models ticked here that weren't before are ticked for the
		// agents shown only their picks that take a provider's in
		// (eiyuuzaki2333 on X), so a model isn't ticked twice; before
		// the list is fetched, so a model its vendor adds stays out
		if p, err := provider.Find(in.ID); err == nil {
			if _, err := provider.JoinPicks(*p, old); err != nil {
				fail(rw, err)
				return
			}
		}
		if len(moreKeys) > 0 {
			// those it has already are passed over, not an error
			if added, had, err := provider.AddKeys(in.ID, moreKeys, in.KeyProtocol); err != nil && !(added == 0 && had > 0) {
				fail(rw, err)
				return
			}
		}
		if len(req.ModelPrefs) > 0 {
			if err := provider.SetModelPrefs(in.ID, req.ModelPrefs); err != nil {
				fail(rw, err)
				return
			}
		}
		provider.ForgetBalances()
		if old == nil || old.AccessKeyID != in.AccessKeyID || old.SecretAccessKey != in.SecretAccessKey {
			// the plan's windows are read afresh with the new access key
			provider.ForgetPlanQuotas()
		}
		// a new key means a new vendor list is worth a try; keep it short
		// (not for one switched off, which is asked nothing)
		if p, err := provider.Find(in.ID); err == nil && p.Ready() && !p.Off {
			ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			// and each key it didn't have before is given the models
			// its own list has, beside it (PrefillNewKeys)
			had := map[string]map[string]bool{in.ID: {}}
			if old != nil {
				for _, k := range old.KeyList() {
					had[in.ID][k.ID] = true
				}
			}
			var wg sync.WaitGroup
			wg.Go(func() { provider.PrefillNewKeys(ctx, had, in.ID) })
			if old == nil || old.Key != p.Key {
				if _, err := p.Fetch(ctx); err != nil {
					// a key its vendor's other place keeps (Sidrune AI's
					// China key at Global): the provider moves there
					if q, at := provider.MoveToKeyPlace(ctx, *p, err); at != "" {
						placed = at
						q.Fetch(ctx)
					}
				}
			}
			wg.Wait()
			cancel()
		}
		// after the list is fetched: a limit has to name a model it has
		if req.Outputs != nil {
			if err := provider.SetModelOutputs(in.ID, req.Outputs); err != nil {
				fail(rw, err)
				return
			}
		}
		if req.Compacts != nil {
			if err := provider.SetModelCompacts(in.ID, req.Compacts); err != nil {
				fail(rw, err)
				return
			}
		}
	case "key":
		// the saved key, for the editor's Show button; it never
		// leaves this machine (the panel is served on loopback).
		// With Account, the key of that id: each of several keys'
		// rows copies its own (#1480). With AllKeys, every one of
		// them, one a line, as Paste several takes them in another
		// magpie (@emilochen on X); never logged.
		if req.AllKeys {
			keys, err := provider.AllKeys(in.ID)
			if err != nil {
				fail(rw, err)
				return
			}
			writeJSON(rw, map[string]any{"key": strings.Join(keys, "\n"), "count": len(keys)})
			return
		}
		if req.Account != "" {
			k, err := provider.KeyOf(in.ID, req.Account)
			if err != nil {
				fail(rw, err)
				return
			}
			writeJSON(rw, map[string]string{"key": k})
			return
		}
		p, err := provider.Find(in.ID)
		if err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, map[string]string{"key": p.Key})
		return
	case "name":
		// the agents' own model lists follow, through catalog.Changed
		if err := provider.SetModelName(in.ID+"/"+req.Model, req.ModelName); err != nil {
			fail(rw, err)
			return
		}
	case "efforts":
		if err := provider.SetModelEfforts(in.ID+"/"+req.Model, req.Efforts); err != nil {
			fail(rw, err)
			return
		}
	case "images":
		if err := provider.SetModelImage(in.ID+"/"+req.Model, req.Images); err != nil {
			fail(rw, err)
			return
		}
	case "arrange":
		// Promoting the first row is the same account switch as Make first:
		// keep the agents' catalogs in sync with the new primary sign-in.
		var err error
		moved, err = reseat(func() error { return provider.SetAccountOrder(in.ID, req.AccountOrder) })
		if err != nil {
			fail(rw, err)
			return
		}
	case "accountmodels":
		if err := provider.SetAccountModels(in.ID, req.Account, req.Allow, req.Offered...); err != nil {
			fail(rw, err)
			return
		}
	case "agentaccount":
		// the account or key Agent uses alone, "" for every one
		if err := provider.SetAgentAccount(in.ID, usage.AgentOf(req.Agent), req.Account); err != nil {
			fail(rw, err)
			return
		}
	case "keylisted":
		// the models the key Account's own fetched list has, for the
		// key picker's Select all available; nothing saved
		ms := provider.KeyListed(in.ID, req.Account)
		writeJSON(rw, map[string]any{"models": ms, "known": ms != nil})
		return
	case "accountcap":
		if err := provider.SetAccountCap(in.ID, req.Account, req.Cap); err != nil {
			fail(rw, err)
			return
		}
	case "accountname":
		if err := provider.SetAccountName(in.ID, req.Account, req.Alias); err != nil {
			fail(rw, err)
			return
		}
	case "windowcap":
		if len(req.Windows) == 0 {
			req.Windows = []string{req.Window}
		}
		set := func() error { return provider.SetWindowCaps(in.ID, req.Account, req.Windows, req.Cap) }
		if req.Amount != nil {
			// a fixed amount of the window's unit, 0 to lift it
			set = func() error { return provider.SetWindowAmount(in.ID, req.Account, req.Windows, *req.Amount) }
		}
		if err := set(); err != nil {
			fail(rw, err)
			return
		}
	case "accountconcurrency":
		if err := provider.SetAccountConcurrency(in.ID, req.Account, req.Limit); err != nil {
			fail(rw, err)
			return
		}
	case "keyspendcap":
		var c *provider.SpendCap
		if req.Spend != nil && (req.Spend.USD > 0 || req.Spend.CNY != nil) {
			c = &provider.SpendCap{USD: req.Spend.USD, CNY: req.Spend.CNY, Period: req.Spend.Period, Monthly: req.Spend.Monthly}
		}
		if err := provider.SetKeySpendCap(in.ID, req.Account, c); err != nil {
			fail(rw, err)
			return
		}
	case "budget":
		var c *provider.SpendCap
		// a spend given is a budget, checked: none (null) takes it
		// off, an amount of 0 or below is refused, never taken for off
		if req.Spend != nil {
			c = &provider.SpendCap{USD: req.Spend.USD, CNY: req.Spend.CNY}
		}
		if err := provider.SetBudget(in.ID, req.Period, c); err != nil {
			fail(rw, err)
			return
		}
	case "keyownbalance":
		var b *provider.OwnBalance
		switch {
		case req.Balance == nil:
		case req.Currency == "cny":
			b = &provider.OwnBalance{CNY: req.Balance}
		case req.Currency == "" || req.Currency == "usd":
			b = &provider.OwnBalance{USD: *req.Balance}
		default:
			fail(rw, fmt.Errorf("a balance is in usd or cny, not %q", req.Currency))
			return
		}
		if err := provider.SetKeyOwnBalance(in.ID, req.Account, b); err != nil {
			fail(rw, err)
			return
		}
	case "keybalancerefill":
		if err := provider.SetKeyBalanceRefill(in.ID, req.Account, req.Refill); err != nil {
			fail(rw, err)
			return
		}
	case "keyexpiring":
		var err error
		switch {
		case req.Expiring == nil:
			err = provider.ClearKeyExpiring(in.ID, req.Account)
		case req.Remove:
			err = provider.RemoveKeyExpiring(in.ID, req.Account, *req.Expiring)
		default:
			err = provider.AddKeyExpiring(in.ID, req.Account, *req.Expiring)
		}
		if err != nil {
			fail(rw, err)
			return
		}
	case "accountweight":
		if err := provider.SetAccountWeight(in.ID, req.Account, req.Weight); err != nil {
			fail(rw, err)
			return
		}
	case "route":
		if err := provider.SetRouting(in.ID, in.Routing); err != nil {
			fail(rw, err)
			return
		}
	case "off", "on":
		// switched off, it stays with its keys, but agents are given
		// none of its models; the files they keep them in follow,
		// through catalog.Changed, and the agents on one of its models
		// are moved to another
		var err error
		if moved, err = reseat(func() error {
			return provider.SetOff(in.ID, r.PathValue("action") == "off")
		}); err != nil {
			fail(rw, err)
			return
		}
		provider.ForgetBalances()
	case "keeplogin":
		// Codex or Claude Code stays signed in to the first account, or
		// to one of the user's choosing (keepLoginAs), which signs it in
		// to that one now, and back to the first when let go (#524)
		var err error
		moved, err = reseat(func() error {
			if in.KeepLogin && in.KeepLoginAs != "" {
				return provider.SetKeepLoginAs(in.ID, in.KeepLoginAs)
			}
			return provider.SetKeepLogin(in.ID, in.KeepLogin)
		})
		if err != nil {
			fail(rw, err)
			return
		}
	case "switchonly":
		// magpie only switches Codex's own sign-in, its requests going
		// straight to OpenAI, or routes them for failover again
		// (#1907); the agent's config follows at once
		if err := provider.SetSwitchOnly(in.ID, in.SwitchOnly); err != nil {
			fail(rw, err)
			return
		}
	case "restartapp":
		// the Codex app's app-server restarted for an account change
		// magpie makes by itself, or left be (atom0964 on Discord)
		if err := provider.SetRestartApp(in.ID, in.RestartApp); err != nil {
			fail(rw, err)
			return
		}
	case "autoswitch":
		// Codex or Claude Code moved to the next account by itself, or
		// left to the manual pick (#8542); agy keeps its off-by-default
		// switch (#1908)
		if err := provider.SetAutoSwitch(in.ID, in.AutoSwitch); err != nil {
			fail(rw, err)
			return
		}
	case "keepself":
		// a Remote magpie that is this magpie, used anyway or left out
		// (hanslin1666 on Discord)
		if err := provider.SetKeepSelf(in.ID, in.KeepSelf); err != nil {
			fail(rw, err)
			return
		}
	case "thisdevice":
		// kept on this computer: sync neither sends the provider out nor
		// lets another computer's copy replace or remove it (treydtw on X)
		if err := provider.SetThisDevice(in.ID, in.ThisDevice); err != nil {
			fail(rw, err)
			return
		}
	case "capstop":
		// a request ends at the accounts' caps, 429, or goes on to the
		// fallbacks (plugins#349)
		if err := provider.SetCapStop(in.ID, in.CapStop); err != nil {
			fail(rw, err)
			return
		}
	case "capcareful":
		// usage read again near a cap, an account held while it can't
		// be (plugins#349)
		if err := provider.SetCapCareful(in.ID, in.CapCareful); err != nil {
			fail(rw, err)
			return
		}
	case "affinity":
		if err := provider.SetAffinity(in.ID, in.Affinity); err != nil {
			fail(rw, err)
			return
		}
	case "sink":
		if err := provider.SetSink(in.ID, in.Sink); err != nil {
			fail(rw, err)
			return
		}
	case "usefirst":
		// ahead of the other providers where Smart weighs them
		// together (hzh_1119 on Discord)
		if err := provider.SetUseFirst(in.ID, in.UseFirst); err != nil {
			fail(rw, err)
			return
		}
	case "standin":
		// never a fallback for another model's request, so a local
		// model's request can't reach a vendor that bans for it
		// (sonnnnnnnnnnnna on X), or one again
		if err := provider.SetNoStandIn(in.ID, in.NoStandIn); err != nil {
			fail(rw, err)
			return
		}
	case "delete":
		var err error
		if moved, err = reseat(func() error { return provider.Delete(in.ID) }); err != nil {
			fail(rw, err)
			return
		}
	case "teststop":
		if stop, ok := testRuns.LoadAndDelete(req.Run); ok && req.Run != "" {
			stop.(context.CancelFunc)()
		}
		rw.WriteHeader(http.StatusNoContent)
		return
	case "test":
		var p *provider.Provider
		if req.New {
			// an Add form's provider before its Save, a copy's or a new
			// one's, as the form has it: asked, never kept
			q, err := unsavedProvider(in, req.CopyOf)
			if err != nil {
				fail(rw, err)
				return
			}
			q = withCerts(typed(q, in, req.Proxy, req.InsecureTLS, req.HTTP1), &q, req.ClientCert, req.ClientKey, req.ServerCA, req.ServerPin, req.Resolve, req.Addresses)
			p, req.Typed = &q, false
		} else {
			var err error
			if p, err = provider.Find(in.ID); err != nil {
				fail(rw, err)
				return
			}
		}
		// the account or key the test is pinned to (provider.TestOn;
		// tmr11235 on X: "Test on account…" was posted but never read)
		ctx := provider.TestOn(r.Context(), req.Account)
		if req.Run != "" {
			var stop context.CancelFunc
			ctx, stop = context.WithCancel(ctx)
			defer stop()
			testRuns.Store(req.Run, stop)
			defer testRuns.Delete(req.Run)
		}
		saved := *p
		if req.Typed {
			q := withCerts(typed(*p, in, req.Proxy, req.InsecureTLS, req.HTTP1), p, req.ClientCert, req.ClientKey, req.ServerCA, req.ServerPin, req.Resolve, req.Addresses)
			p = &q
		}
		if len(req.Test) > 0 {
			// an image model's test draws a picture, which takes longer;
			// every key's, a minute more a key, ten at most
			wait, every := 3*time.Minute, req.Every && req.Account == ""
			if every {
				wait = min(10*time.Minute, wait+time.Duration(len(p.KeysOn()))*time.Minute)
			}
			ctx, cancel := context.WithTimeout(provider.TestAs(ctx, req.As), wait)
			defer cancel()
			if every {
				if ks := p.TestEveryKey(ctx, req.Test); ks != nil {
					writeJSON(rw, map[string]any{"keys": ks})
					return
				}
			}
			writeJSON(rw, map[string]any{"results": p.TestModels(ctx, req.Test)})
			return
		}
		ctx, cancel := context.WithTimeout(provider.TestAs(ctx, req.As), 25*time.Second)
		defer cancel()
		if req.New {
			// no saved provider to send back
			writeJSON(rw, map[string]any{"results": p.Test(ctx)})
			return
		}
		writeJSON(rw, struct {
			Results  []provider.Result `json:"results"`
			Provider providerJSON      `json:"provider"`
		}{p.Test(ctx), providerInfo(saved)})
		return
	case "detect":
		// which APIs answer at the URL typed (Model, or one from the
		// list for each), the form as it stands: a new provider's,
		// or a saved one's with its key when none is typed — a copy
		// not saved yet with the key of the one it copies (CopyOf),
		// as its Add takes it. Nothing is written: the provider is
		// only asked, never kept, listed or routed to (#1545).
		var p provider.Provider
		from := in.ID
		if from == "" && req.New {
			from = req.CopyOf
		}
		if from != "" {
			saved, err := provider.Find(from)
			if err != nil {
				fail(rw, err)
				return
			}
			p = *saved
		}
		p = withCerts(typed(p, in, req.Proxy, req.InsecureTLS, req.HTTP1), &p, req.ClientCert, req.ClientKey, req.ServerCA, req.ServerPin, req.Resolve, req.Addresses)
		if strings.TrimSpace(req.Base) != "" {
			// an API whose URL the form sent blank (the one the Base
			// URL is typed for, which the editor leaves out) is asked
			// at the URL typed, as a new provider's is: a saved one's
			// URL for it is what the form is changing. Kept, it was
			// asked whatever was typed (@roeaeor on X: every Detect
			// asked the saved …/v1/responses)
			for _, f := range []struct {
				to *string
				v  string
			}{{&p.Chat, in.Chat}, {&p.Responses, in.Responses}, {&p.Anthropic, in.Anthropic}, {&p.Gemini, in.Gemini}} {
				if strings.TrimSpace(f.v) == "" {
					*f.to = ""
				}
			}
		}
		if strings.TrimSpace(in.Decide) != "" {
			// a decision API is asked its smallest question, at
			// POST …/systemone (#647)
			ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
			defer cancel()
			writeJSON(rw, map[string]any{"results": []provider.Detection{p.DetectDecide(ctx, req.Model)}})
			return
		}
		if len(req.DetectModels) > 0 {
			// model by model, a few at a time (01huadalang: 应该能
			// 看出来选择的模型支持情况)
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
			defer cancel()
			each, sum, err := p.DetectModels(ctx, req.Base, req.DetectModels)
			if err != nil {
				fail(rw, err)
				return
			}
			writeJSON(rw, map[string]any{"results": sum, "models": each})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		got, err := p.Detect(ctx, req.Base, req.Model, req.Picked...)
		if err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, map[string]any{"results": got})
		return
	case "balance":
		// the editor's check of a balance as it stands in the form,
		// before a Save: the saved provider with the form's URL, field,
		// headers and token (a blank one keeping the saved)
		p, err := provider.Find(in.ID)
		if err != nil {
			fail(rw, err)
			return
		}
		q := *p
		q.BalanceURL, q.BalancePath = strings.TrimSpace(in.BalanceURL), strings.TrimSpace(in.BalancePath)
		q.BalanceMethod = in.BalanceMethod
		if req.NoBalanceProbe != nil {
			q.NoBalanceProbe = *req.NoBalanceProbe
		}
		if q.BalanceURL == "" {
			// no URL named: the check looks for one again, whatever was
			// found before (provider.ForgetBalanceProbe)
			provider.ForgetBalanceProbe(q)
		}
		if in.Headers != nil {
			q.Headers = in.Headers
		}
		if in.BalanceToken != "" {
			q.BalanceToken = in.BalanceToken
		} else if req.ClearBalanceToken {
			q.BalanceToken = ""
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		if req.QuotaGroups != nil {
			q.QuotaGroups = provider.NormalQuotaGroups(*req.QuotaGroups)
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
		return
	case "unfetch":
		// the vendor's list, forgotten until the next Refresh
		if err := catalog.SaveLive(in.ID, "", nil); err != nil {
			fail(rw, err)
			return
		}
	case "peekcert":
		// the certificate the form's HTTPS address shows, taken
		// unchecked, for its editor to offer it to be trusted
		// (provider.ServerPin, Zhangzhangi on X)
		var p provider.Provider
		if pr, err := provider.FromPreset(in.Preset); err == nil {
			p = pr
		}
		if old, err := provider.Find(in.ID); err == nil && in.ID != "" {
			p = *old
		}
		p = withCerts(typed(p, in, req.Proxy, req.InsecureTLS, req.HTTP1), &p, req.ClientCert, req.ClientKey, req.ServerCA, req.ServerPin, req.Resolve, req.Addresses)
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		seen, err := p.PeekServerCert(ctx)
		if err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, seen)
		return
	case "list":
		// the vendor's list for the form as it stands, nothing saved:
		// the add form's Fetch models, picked from before the provider
		// is (#578: 添加供应商的时候，希望添加可以获取全模型的按钮)
		var p provider.Provider
		if pr, err := provider.FromPreset(in.Preset); err == nil {
			p = pr
		}
		if p.Name == "" {
			p.Name = cmp.Or(strings.TrimSpace(in.Name), "the vendor")
		}
		p = withCerts(typed(p, in, req.Proxy, req.InsecureTLS, req.HTTP1), &p, req.ClientCert, req.ClientKey, req.ServerCA, req.ServerPin, req.Resolve, req.Addresses)
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		all, err := p.ListAll(ctx)
		if err != nil {
			fail(rw, err)
			return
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
		return
	case "models":
		p, err := provider.Find(in.ID)
		if err != nil {
			fail(rw, err)
			return
		}
		// as long as the plugins' host bounds one providers RPC itself
		// (30s, plugin.refreshDeadline): a plugin's Fetch models is one
		// listing of every provider, which may spend all of it (#4065)
		// the user's own refresh: a plugin that keeps its list asks
		// its vendor again (plugin.UserRefresh)
		ctx, cancel := context.WithTimeout(plugin.UserRefresh(r.Context()), 30*time.Second)
		defer cancel()
		ask := *p
		if req.Typed {
			ask = withCerts(typed(*p, in, req.Proxy, req.InsecureTLS, req.HTTP1), p, req.ClientCert, req.ClientKey, req.ServerCA, req.ServerPin, req.Resolve, req.Addresses)
		}
		// the list before, for how the fetched one differs from it
		before, had := p.ListedIDs()
		ms, dropped, err := ask.Refetch(ctx)
		if err != nil {
			fail(rw, err)
			return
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
		return
	default:
		http.NotFound(rw, r)
		return
	}
	st := providersState()
	st.Moved = moved
	st.AgyMoved = agyMoved
	st.Placed = placed
	writeJSON(rw, st)
	// the tray panel's account switch draws the kept list: a change
	// made here is in it at once
	keepProviders(st)
}
