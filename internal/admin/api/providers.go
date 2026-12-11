package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/settings"
)

// The providers page: the vendors the user added, the presets they can add
// with one key, the gateway that fronts them, and who is routed where.

func providersState() providersJSON {
	// an account signed in since start-up is listed with its vendor's
	// models, not magpie's own list of them (#204): asked behind the page,
	// which is told so and asks again, never waited for (#541)
	provider.FetchNewBehind(8 * time.Second)
	s := providersJSON{Providers: []providerJSON{}, Presets: []presetJSON{}, Excluded: []excludedJSON{}}
	s.OnPlugins = provider.OnPlugins()
	s.Movable = provider.MovableIDs()
	// a retired built-in whose plugin is installed is the plugin's, moved
	// or not: the add sheet signs in to it through the plugin alone
	for _, id := range s.Movable {
		if _, ok := provider.PluginOf(id); ok && provider.BuiltinRetired(id) && !slices.Contains(s.OnPlugins, id) {
			s.OnPlugins = append(s.OnPlugins, id)
		}
	}
	for _, id := range s.Movable {
		if s.MovesTo == nil {
			s.MovesTo = map[string]string{}
		}
		s.MovesTo[id] = provider.MovePackage(id)
		if _, ok := plugin.WithdrawnOf(s.MovesTo[id]); ok {
			s.NoNew = append(s.NoNew, id)
		}
	}
	s.AgyMove = provider.AgyMoveUsers()
	for _, c := range provider.MoveCandidates() {
		// Antigravity's plugin is retired too: its accounts go to agy-cli,
		// on AgyMove's line
		if c.ID == "antigravity" && len(s.AgyMove) > 0 {
			continue
		}
		if provider.BuiltinRetired(c.ID) {
			s.Unmoved = append(s.Unmoved, c)
		}
	}
	s.Withdrawn = withdrawnLines()
	if err := provider.FileError(); err != nil {
		s.FileError = err.Error()
	}
	hidden := map[string]provider.Provider{}
	for _, p := range provider.Hidden() {
		hidden[p.ID] = p
	}
	for _, x := range provider.Excluded() {
		e := excludedJSON{Exclusion: x, Name: x.Agent, Icon: "generic"}
		if p, ok := hidden[x.Provider]; ok && x.Provider != "" {
			// a removed account as its row was named: a plugin's by the
			// provider it signs in to, not its agent "plugin" (#694)
			e.Name, e.Icon = accountLabel(p)
		}
		s.Excluded = append(s.Excluded, e)
	}
	findGroup := groupsOnce(provider.GroupFinder())
	s.Deciders = deciderRefs(nil)
	have := map[string]bool{}
	all := provider.All()
	// both lists made once at their size: each grown by append was 6 MB of
	// what forty polls of the Providers page allocated with real accounts
	s.Providers = make([]providerJSON, 0, len(all))
	partners, presets := provider.Partners(), provider.Presets()
	s.Presets = make([]presetJSON, 0, len(partners)+len(presets))
	for _, p := range all {
		// a preset is added once any provider is its, whatever its id
		have[p.ID], have[p.Preset] = true, true
		s.Providers = append(s.Providers, providerInfoWith(p, provider.KeptListing(p), nil, nil))
	}
	// partners first, as the add sheet lists them
	for _, pa := range partners {
		s.Presets = append(s.Presets, presetJSON{PresetDef: pa.PresetDef, Added: have[pa.ID], Notes: pa.Notes, Langs: pa.Langs, New: !have[pa.ID] && !provider.PartnerNoticed(pa.ID), OwnClient: presetOwnClient(pa.PresetDef)})
	}
	for _, pr := range presets {
		bases := provider.Provider{Chat: pr.Chat, Responses: pr.Responses, Anthropic: pr.Anthropic}
		team := provider.TakesZhipuTeam(bases)
		vendor, keyRegions := presetAccessKey(pr)
		s.Presets = append(s.Presets, presetJSON{PresetDef: pr, Added: have[pr.ID], ZhipuTeam: team, AccessKey: vendor != "", AccessKeyVendor: vendor, AccessKeyRegions: keyRegions, Vertex: pr.ID == provider.VertexPreset, OwnClient: presetOwnClient(pr)})
	}
	s.PluginPartners = pluginPartners()
	cat, models := provider.CatalogGroups()
	s.Gateway = gatewayJSON{URL: gateway.URL(), OnNetwork: gateway.OnNetwork(), Models: models, Calls: []gateway.Call{}, Groups: []gwGroupJSON{}}
	shared := settings.Shared()
	s.Gateway.LAN = shared.LAN || s.Gateway.OnNetwork
	s.ProviderGroups, s.ProviderUngroupedAt, s.ProviderUngroupedFolded = shared.ProviderGroups, shared.ProviderUngroupedAt, shared.ProviderUngroupedFolded
	if s.Gateway.LAN {
		s.Gateway.LANURLs = gateway.LANURLs()
		s.Gateway.LANPublic = gateway.PublicURLs(s.Gateway.LANURLs)
		s.Gateway.Container, s.Gateway.ContainerHost = gateway.ContainerAddrs(), gateway.ContainerHostURL()
		s.Gateway.LazyCat, s.Gateway.LazyCatBox = gateway.LazyCatURL(), gateway.LazyCatBox()
		if u := gateway.PublicURL(); slices.Contains(s.Gateway.LANURLs, u) {
			s.Gateway.PublicURL, s.Gateway.PublicKind = u, gateway.URLKind(u)
		}
	}
	for _, e := range cat {
		if e.Group == "" {
			continue
		}
		// its lists are [] when empty, never null, which the page can't
		// read as a list (#1585)
		g := gwGroupJSON{ID: e.ID, Name: e.Name, Icons: append([]string{}, e.Icons...), Providers: []string{}, Efforts: e.Efforts, Images: e.Images, Inputs: mediaInputs(e.Inputs), Context: e.Context, Output: e.PublishedOutput()}
		if gr, ms, ok := findGroup(e.ID); ok {
			g.Follows = groupFollows(gr)
			for _, m := range ms {
				if id := m.Provider.ID + "/" + m.Model; !slices.Contains(g.Members, id) {
					g.Members = append(g.Members, id)
				}
				if !slices.Contains(g.Providers, m.Provider.Name) {
					g.Providers = append(g.Providers, m.Provider.Name)
				}
			}
		}
		s.Gateway.Groups = append(s.Gateway.Groups, g)
	}
	if gw := served.Load(); gw != nil {
		s.Gateway.Running, s.Gateway.Mine, s.Gateway.Window = true, true, true
		// the calls without their bodies, which only an opened row reads
		// (GET /api/gateway/call)
		s.Gateway.Calls = gw.Recent()
		for i := range s.Gateway.Calls {
			s.Gateway.Calls[i].RequestBody, s.Gateway.Calls[i].ResponseBody = "", ""
		}
		s.Gateway.Lanes = gw.Lanes()
	}
	s.Gateway.Archive = archiveState()
	s.CodexDaemon = provider.CodexDaemonStale()
	s.CodexApp = provider.CodexAppStale()
	s.CodexProjects = codex.CodexAppProjectsShort()
	s.Plugins = pluginSubs()
	// and a plugin's, listed again after a sign-in (#8562): it may wait
	// its turn longer than FetchNewBehind waits for it
	s.Fetching = provider.FetchingNew() || provider.PluginListsComing()
	return s
}

// failMove is fail with why the move failed, for the page to say it in
// its reader's language.
func failMove(rw http.ResponseWriter, err error) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(rw).Encode(map[string]any{"error": err.Error(), "why": provider.WhyOf(err)})
}

// errRetired answers a move back to a built-in subscription, which magpie
// no longer runs: its plugin does.
var errRetired = errors.New("magpie's built-in subscriptions are retired: their community plugins run them")

// moveProvider and adoptProvider are provider.Move and Adopt, for tests
// to stand in for.
var (
	moveProvider  = provider.Move
	adoptProvider = provider.Adopt
	moveToAgy     = provider.MoveToAgy
)

// moveContext keeps a move going though the page that asked for it goes
// (closed, reloaded): stopped halfway, a move leaves accounts in neither
// place until it is run again.
func moveContext(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Minute)
}

func providerRoutes(mux *http.ServeMux) {
	pluginRoutes(mux)
	traceRoutes(mux)
	groupRoutes(mux)
	catalogModelsRoutes(mux)
	openRouterUpstreamRoutes(mux)
	// how each key's or account's requests stand under its limit on
	// requests at once (#892), read every two seconds while a provider's
	// rows are shown; empty when the gateway runs elsewhere
	mux.HandleFunc("GET /api/lanes", func(rw http.ResponseWriter, r *http.Request) {
		lanes := map[string]gateway.Lane{}
		if gw := served.Load(); gw != nil {
			lanes = gw.Lanes()
		} else if l, ok := gateway.OwnerLanes(); ok {
			// another magpie on this computer serves the gateway: its lanes
			// are the ones to show (the rows read the same wherever it runs)
			lanes = l
		}
		writeJSON(rw, lanes)
	})
	mux.HandleFunc("GET /api/providers", func(rw http.ResponseWriter, r *http.Request) {
		// ?wait: an account just signed in opens in the editor with its
		// vendor's list, worth the wait there (#204)
		if r.URL.Query().Has("wait") {
			provider.FetchNew(8 * time.Second)
		}
		// ?last=1: the list kept from the last read, at once (#1519);
		// null when none is kept
		if r.URL.Query().Get("last") == "1" {
			if b, ok := lastKnownProviders(); ok {
				rw.Header().Set("Content-Type", "application/json")
				rw.Write(b)
			} else {
				writeJSON(rw, nil)
			}
			return
		}
		s := providersState()
		if sum, ok := writeProvidersJSON(rw, s); ok {
			keepProvidersSummed(s, sum)
		}
	})
	// Recent-call bodies are read only when their row is opened, not with
	// every Providers or Gateway refresh (#1521): forty calls' bodies made
	// /api/providers 20 MB. The ring may have moved on by then. ?route= is
	// the Routing page's request instead of the ring's number (Fate on
	// Discord: a request there is opened to its request and response).
	mux.HandleFunc("GET /api/gateway/call", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Cache-Control", "no-store")
		if gw := served.Load(); gw != nil {
			var c gateway.Call
			ok := false
			if id, err := strconv.ParseUint(r.URL.Query().Get("id"), 10, 64); err == nil {
				c, ok = gw.RecentCall(id)
			} else if route, err := strconv.ParseInt(r.URL.Query().Get("route"), 10, 64); err == nil {
				c, ok = gw.RouteCall(route)
			}
			if gateway.HidesRequestText() {
				// Show request content off (llxth1 on X): the call's
				// headers while the ring has it, and that its bodies
				// aren't kept; nor read from the archive here
				out := map[string]any{"hidden": true}
				if ok {
					out["headers"] = c.Headers()
				}
				writeJSON(rw, out)
				return
			}
			if ok {
				writeJSON(rw, map[string]any{
					"requestBody": c.RequestBody, "responseBody": c.ResponseBody,
					"requestTruncated": c.RequestTruncated, "responseTruncated": c.ResponseTruncated,
					// the headers both ways, the client's and each upstream
					// request's, masked (usrname1833 on Discord)
					"headers": c.Headers(),
				})
				return
			}
		}
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusNotFound)
		writeJSON(rw, map[string]string{"error": "This request is no longer in the recent calls."})
	})
	// the order the Providers tab lists them in, which is the order they
	// are tried in too (#499)
	mux.HandleFunc("POST /api/providers/arrange", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ Order []string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := provider.SetOrder(in.Order); err != nil {
			fail(rw, err)
			return
		}
		writeProvidersJSON(rw, providersState())
	})
	// several providers removed at once (eiyuuzaki2333 on X: many relays
	// added, removed one at a time), each by provider.Delete as the
	// editor's Remove does, with the agents on their models moved once,
	// after the last (agent.Reseat), not through the others going too.
	// One that can't be removed is left and named in Unremoved; none
	// removed at all is refused as the editor's Remove is.
	mux.HandleFunc("POST /api/providers/delete", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			IDs []string `json:"ids"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		var ids []string
		for _, id := range in.IDs {
			if id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			fail(rw, errors.New("no provider picked"))
			return
		}
		var unremoved []unremovedJSON
		moved, err := reseat(func() error {
			var first error
			for _, id := range ids {
				if err := provider.Delete(id); err != nil {
					unremoved = append(unremoved, unremovedJSON{ID: id, Error: err.Error()})
					first = cmp.Or(first, err)
				}
			}
			if len(unremoved) == len(ids) {
				return first
			}
			return nil
		})
		if err != nil {
			fail(rw, err)
			return
		}
		st := providersState()
		st.Moved, st.Unremoved = moved, unremoved
		writeJSON(rw, st)
		keepProviders(st) // as a provider action's: the panel's switch draws it
	})
	iconRoutes(mux)
	mux.HandleFunc("POST /api/provider/{action}", providerAction)
	loginRoutes(mux)
	keyRoutes(mux)
	signinRoutes(mux)
	vendorSigninRoutes(mux)
}

func forgetSelectedLogins(rw http.ResponseWriter, r *http.Request) {
	var in struct {
		Agent string
		Users []string
	}
	if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 1<<20)).Decode(&in); err != nil {
		fail(rw, err)
		return
	}
	var results []provider.LoginRemoval
	moved, err := reseat(func() (err error) {
		results, err = provider.ForgetSelectedLogins(in.Agent, in.Users)
		return err
	})
	if err != nil {
		fail(rw, err)
		return
	}
	st := providersState()
	st.Moved = moved
	writeJSON(rw, struct {
		Providers providersJSON           `json:"providers"`
		Results   []provider.LoginRemoval `json:"results"`
	}{st, results})
	keepProviders(st)
}

// testRuns: the provider tests under way by the name the window gave each
// (Run), each with what ends it: Stop ends the test's requests to the
// vendor, here as well as by the fetch it aborts, which WebView2 doesn't
// end the request's context for (RIck on Discord: a test couldn't be
// stopped)
var testRuns sync.Map
