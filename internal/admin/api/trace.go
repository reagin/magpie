package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
	"github.com/yetone/magpie/internal/usage/clients"
	"github.com/yetone/magpie/internal/usage/sessions"
)

// traceJSON is the gateway's routing trace since the page last asked.
type traceJSON struct {
	gateway.TraceState
	Mine   bool        `json:"mine"` // the trace here is live: this magpie serves the gateway, or this console reads the magpie that does (#2606)
	Now    time.Time   `json:"now"`
	Routes []routeJSON `json:"routes"`
}

type routeJSON struct {
	gateway.Route
	// AgentName and AgentIcon are the client's, as the pages draw it
	// (usage.AgentName): Claude Code and its logo for claude
	AgentName    string  `json:"agentName"`
	AgentIcon    string  `json:"agentIcon,omitempty"`
	SessionTitle string  `json:"sessionTitle,omitempty"`
	Cost         float64 `json:"cost"`
	Priced       bool    `json:"priced"`
	Unpriced     int     `json:"unpriced"`
	// Alone is what the same calls would have cost on the priciest member
	// of the routing group it asked for (routeAlone): the stage floats up
	// what the route saved when it is more than Cost. 0 for a route of no
	// such group, or one not priced whole
	Alone float64 `json:"alone,omitempty"`
}

// Name polling reuses the history evidence already loaded by this view. Never
// reread a day's routing log every 15 seconds just to notice a title write.
var titleHistory struct {
	sync.Mutex
	days map[string][]gateway.Route
}

// forgetTitleHistory drops the evidence kept, once the history is cleared.
func forgetTitleHistory() {
	titleHistory.Lock()
	titleHistory.days = nil
	titleHistory.Unlock()
}

func rememberTitleHistory(day string, rows []gateway.Route) {
	if day == "" {
		return
	}
	evidence := make([]gateway.Route, 0, len(rows))
	for _, r := range rows {
		if r.Agent != "codex" || (r.TitleLink == nil && r.ParentSession == "") {
			continue
		}
		failed := ""
		if r.Error != "" {
			failed = "failed"
		}
		evidence = append(evidence, gateway.Route{ID: r.ID, Agent: r.Agent, Session: r.Session,
			ParentSession: r.ParentSession, Kind: r.Kind, Time: r.Time, Millis: r.Millis,
			Done: r.Done, Status: r.Status, Error: failed, TitleLink: r.TitleLink})
	}
	titleHistory.Lock()
	defer titleHistory.Unlock()
	if titleHistory.days == nil {
		titleHistory.days = map[string][]gateway.Route{}
	}
	if _, exists := titleHistory.days[day]; !exists && len(titleHistory.days) >= 4 {
		for key := range titleHistory.days {
			delete(titleHistory.days, key)
			break
		}
	}
	titleHistory.days[day] = evidence
}

func recalledTitleHistory(day string) []gateway.Route {
	titleHistory.Lock()
	defer titleHistory.Unlock()
	return titleHistory.days[day] // immutable after publication
}

func pricedRoutes(routes []gateway.Route) []routeJSON {
	gw := served.Load()
	if gw == nil {
		gw = &gateway.Server{}
	}
	routes = gw.ResolveTitleParents(routes)
	out := make([]routeJSON, 0, len(routes))
	// When settings can't be read, only recorded charges are known. The
	// pricer reads them itself: it is in usage's ledger.go, which
	// requests-v1.bin's key hashes (rowSource)
	var priceOf func([]usage.Record) usage.Totals
	_, unread := settings.SharedChecked()
	if unread == nil {
		priceOf = usage.NewPricer()
	}
	ids := make([]string, 0, len(routes))
	for _, r := range routes {
		if r.Agent == "codex" {
			id := r.Session
			if r.ParentSession != "" {
				id = r.ParentSession
			}
			ids = append(ids, id)
		}
	}
	titles := sessions.CodexTitles(ids)
	pub := publicRefs()
	// the agent each is drawn under: a client the user counts as an agent
	// on the Usage page (Count as an agent…) is that agent here too, by the
	// same reader. Set last: the titles and owners above go by the
	// client's own name, as the gateway does
	reported := usage.ReportingAs()
	for _, r := range routes {
		r = publicRoute(r, pub)
		r.LastConvs = nil // the page names no session by them
		r.Usage = cacheCounted(r.Usage)
		recs := make([]usage.Record, len(r.Usage))
		sum := usage.Totals{Calls: len(recs), Unpriced: len(recs)}
		measured := false
		for i, u := range r.Usage {
			recs[i] = u.PricingRecord(r.Time)
			if u.OwnCost != nil {
				measured = true
				sum.Cost += *u.OwnCost
				sum.Unpriced--
			}
		}
		if unread == nil {
			sum = priceOf(recs)
		}
		priced := sum.Calls > sum.Unpriced && (measured || sum.Input+sum.Output > 0)
		name := ""
		if r.Agent == "codex" {
			id := r.Session
			if r.ParentSession != "" {
				id = r.ParentSession
			}
			name = titles[id]
		}
		alone := 0.0
		if priced && !measured {
			alone = routeAlone(r.Model, recs, sum.Unpriced)
		}
		r.Agent = reported(r.Agent)
		out = append(out, routeJSON{Route: r, AgentName: usage.AgentName(r.Agent), AgentIcon: clients.Icon(r.Agent), SessionTitle: name, Cost: sum.Cost, Priced: priced, Unpriced: sum.Unpriced, Alone: alone})
	}
	return out
}

// cacheCounted marks the usage of a vendor that counts no cache as such,
// kept before its plugin said so (usage.CountsNoCache): its hit rate is
// none rather than 0% (#3464). us is copied before it is changed.
func cacheCounted(us []gateway.RouteUsage) []gateway.RouteUsage {
	var out []gateway.RouteUsage
	for i, u := range us {
		if u.CacheUnknown || !cacheNotCounted(u) {
			continue
		}
		if out == nil {
			out = slices.Clone(us)
		}
		out[i].CacheUnknown = true
	}
	if out == nil {
		return us
	}
	return out
}

// cacheNotCounted is whether u's vendor counted no cache for it: it said
// so, or it never does and none was recorded.
func cacheNotCounted(u gateway.RouteUsage) bool {
	return u.CacheUnknown || u.CacheRead+u.CacheWrite == 0 && usage.CountsNoCache(u.Provider)
}

// publicRefs is provider.PublicRef, each ref looked up once: a page of
// routes names a few models many times over.
func publicRefs() func(string) string {
	seen := map[string]string{}
	return func(ref string) string {
		if ref == "" {
			return ref
		}
		out, ok := seen[ref]
		if !ok {
			out = provider.PublicRef(ref)
			seen[ref] = out
		}
		return out
	}
}

// publicRoute is r as the Routing page names it: a group magpie found by
// the id agents pick it by, auto/<model>, wherever r names one — the
// model asked for, the request a search or an image was for, a subagent's
// pick, the group and the groups in it (未寒 on Discord: the live view
// still said group/auto-<model>). The gateway keeps group/auto-<slug> in
// the trace and its history (provider.CanonicalRef); r's own pointers are
// the trace's, so what changes is copied first.
func publicRoute(r gateway.Route, pub func(string) string) gateway.Route {
	r.Model = pub(r.Model)
	if r.For != nil {
		f := *r.For
		f.Model = pub(f.Model)
		r.For = &f
	}
	if r.Subagent != nil {
		s := *r.Subagent
		s.Asked, s.To = pub(s.Asked), pub(s.To)
		r.Subagent = &s
	}
	if g := r.Group; g != nil {
		c := *g
		if c.Ref == "" { // history written before the trace kept it
			c.Ref = pub(provider.GroupPrefix + c.ID)
		}
		c.Subs = slices.Clone(c.Subs)
		for i, sub := range c.Subs {
			if sub.Ref == "" {
				c.Subs[i].Ref = pub(provider.GroupPrefix + sub.ID)
			}
		}
		r.Group = &c
	}
	return r
}

// withGatewayTitles fills in, for each agent:id key the agent's own files
// left without a title, the first words its user said through the gateway,
// as the Sessions page heads a session it knows only from there
// (flandern1211_58540 on Discord: Routing named a session by its folder and
// id). Nothing is read that the Sessions page doesn't show already.
func withGatewayTitles(out map[string]string, keys []string) map[string]string {
	var title func(agent, id string) string
	for _, k := range keys {
		agent, id, ok := strings.Cut(k, ":")
		if !ok || id == "" || out[k] != "" {
			continue
		}
		if title == nil {
			title = sessions.GatewayTitler()
		}
		// recorded under the agent its User-Agent named, as a route's
		// agent may not have been
		name := title(agent, id)
		if name == "" {
			if a := usage.AgentOf(agent); a != agent {
				name = title(a, id)
			}
		}
		if name != "" {
			out[k] = name
		}
	}
	return out
}

// codexReadableTitles is each Codex thread's name from Codex's index, else
// the title its own files give (its first prompt, as the Sessions page
// heads it), else the first words recorded through the gateway: a thread
// never named was headed by its folder and id alone.
func codexReadableTitles(ids []string) map[string]string {
	out := sessions.CodexTitles(ids)
	var keys []string
	for _, id := range ids {
		if id != "" && out[id] == "" {
			keys = append(keys, "codex:"+id)
		}
	}
	if len(keys) == 0 {
		return out
	}
	for k, name := range withGatewayTitles(sessions.Titles(keys), keys) {
		if name != "" {
			out[strings.TrimPrefix(k, "codex:")] = name
		}
	}
	return out
}

// traceRoutes serves the routing trace for the Gateway view to play: it
// waits up to 25 s for something to change after the seq it is given, so
// the page hears of a request as it happens.
func traceRoutes(mux *http.ServeMux) {
	// Names can arrive or change after a route finishes, independently of the
	// trace sequence. Read only the IDs the page currently lists.
	mux.HandleFunc("POST /api/gateway/session-titles", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			IDs      []string `json:"ids"`
			Groups   bool     `json:"groups"`
			RouteIDs []int64  `json:"routeIds"`
			Day      string   `json:"day"`
			// Sessions are other agents' sessions as agent:id, named
			// from their own files (sessions.Titles) rather than Codex's
			// index (#1293)
			Sessions []string `json:"sessions"`
		}
		r.Body = http.MaxBytesReader(rw, r.Body, 256<<10)
		if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.IDs) > 2000 || len(in.RouteIDs) > 2000 || len(in.Sessions) > 2000 {
			http.Error(rw, "invalid session IDs", http.StatusBadRequest)
			return
		}
		if len(in.Sessions) > 0 && len(in.IDs) == 0 {
			writeJSON(rw, map[string]any{"titles": withGatewayTitles(sessions.Titles(in.Sessions), in.Sessions)})
			return
		}
		if !in.Groups {
			writeJSON(rw, sessions.CodexTitles(in.IDs))
			return
		}
		var rows []gateway.Route
		gw := served.Load()
		if in.Day != "" {
			if _, err := time.Parse("2006-01-02", in.Day); err != nil {
				http.Error(rw, "invalid route day", http.StatusBadRequest)
				return
			}
			rows = recalledTitleHistory(in.Day)
		} else if gw != nil {
			rows = gw.Trace(r.Context(), 0, 0).Routes
		}
		if gw == nil {
			gw = &gateway.Server{}
		}
		rows = gw.ResolveTitleParents(rows)
		wanted := make(map[int64]bool, len(in.RouteIDs))
		for _, id := range in.RouteIDs {
			wanted[id] = true
		}
		parents := map[int64]string{}
		matched := map[int64]bool{}
		for _, row := range rows {
			if !wanted[row.ID] || row.Agent != "codex" {
				continue
			}
			parents[row.ID], matched[row.ID] = row.ParentSession, row.ParentMatched
			if row.ParentSession != "" {
				in.IDs = append(in.IDs, row.ParentSession)
			}
		}
		writeJSON(rw, map[string]any{"names": codexReadableTitles(in.IDs), "parents": parents, "matched": matched,
			"resetInferred": in.Day != "" && rows == nil})
	})
	mux.HandleFunc("GET /api/gateway/route", func(rw http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		if err != nil || id <= 0 {
			http.Error(rw, "invalid route id", http.StatusBadRequest)
			return
		}
		if gw := served.Load(); gw != nil {
			for _, route := range gw.Trace(r.Context(), 0, 0).Routes {
				if route.ID == id {
					writeJSON(rw, pricedRoutes([]gateway.Route{route})[0])
					return
				}
			}
		}
		day, err := time.Parse("2006-01-02", r.URL.Query().Get("day"))
		if err != nil {
			http.Error(rw, "invalid route day", http.StatusBadRequest)
			return
		}
		if route, ok := gateway.HistoryRoute(id, day); ok {
			writeJSON(rw, pricedRoutes([]gateway.Route{route})[0])
			return
		}
		http.Error(rw, "route history is no longer available", http.StatusNotFound)
	})
	mux.HandleFunc("GET /api/gateway/trace", func(rw http.ResponseWriter, r *http.Request) {
		gw := served.Load()
		out := traceJSON{TraceState: gateway.TraceState{Routes: []gateway.Route{}}, Mine: gw != nil}
		q := r.URL.Query()
		after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
		var wait time.Duration
		if q.Get("wait") != "" {
			wait = 25 * time.Second
		}
		trace := func(ctx context.Context, after int64, wait time.Duration) {
			if gw != nil {
				out.TraceState = gw.Trace(ctx, after, wait)
			} else if st, ok := gateway.OwnerTrace(ctx, after, wait); ok {
				// another magpie on this computer serves the gateway: show the
				// routing it decides here too, live, and let the page name the
				// process that is routing (#2606)
				out.TraceState = st
				out.Mine = true
			}
		}
		trace(r.Context(), after, wait)
		out.Now = time.Now()
		out.Routes = pricedRoutes(out.TraceState.Routes)
		writeJSON(rw, out)
	})
	// the routes of a day gone by, from the history the gateway keeps on
	// disk — read whichever magpie serves the gateway
	mux.HandleFunc("GET /api/gateway/history", func(rw http.ResponseWriter, r *http.Request) {
		day := r.URL.Query().Get("day")
		days, routes, cut := gateway.History(day)
		rememberTitleHistory(day, routes)
		out := map[string]any{"days": days, "routes": pricedRoutes(routes), "cut": cut}
		if day == "" {
			// the live page's accounts and keys say tried and answered of
			// the day the Usage page reads, not of the last few requests
			// the trace still keeps (#3351)
			out["tallies"] = gateway.DayTallies()
		}
		writeJSON(rw, out)
	})
	// the report saved of a request held too long before routing, for its
	// row's Copy Report: the app's log goes only to stderr, which its user
	// can't reach. A magpie serving the gateway for this one (OwnerTrace)
	// saves it in the same folder.
	mux.HandleFunc("GET /api/gateway/held/{name}", func(rw http.ResponseWriter, r *http.Request) {
		text, err := gateway.HeldReport(r.PathValue("name"))
		if err != nil {
			rw.Header().Set("Content-Type", "application/json")
			rw.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(rw).Encode(map[string]string{"error": "This report is no longer kept: magpie keeps the last 5."})
			return
		}
		writeJSON(rw, map[string]string{"text": text})
	})
	// an account's rest lifted by hand: verified with its vendor, say
	mux.HandleFunc("POST /api/gateway/unrest", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Key string `json:"key"`
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Key == "" {
			http.Error(rw, "nothing to lift", http.StatusBadRequest)
			return
		}
		if gw := served.Load(); gw != nil {
			writeJSON(rw, map[string]bool{"lifted": gw.Unrest(in.Key)})
			return
		}
		// the rests shown are another magpie's, the one serving the
		// gateway: lifted there, where requests are routed (mayne_wong on
		// X: Try now answered "nothing to lift", and only a restart let the
		// account be asked again)
		lifted, err := ownerUnrest(r.Context(), in.Key, false)
		if err != nil {
			http.Error(rw, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(rw, map[string]bool{"lifted": lifted})
	})
}

// ownerUnrest asks the magpie serving the gateway to lift a rest.
// Swapped in tests.
var ownerUnrest = gateway.OwnerUnrest
