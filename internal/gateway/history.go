package gateway

// The routing history: every request's route, once it is done, kept on
// disk so the Routing view can show and replay a day long gone — the trace
// holds only the last few, and only since the gateway started. The days
// are kept by daylog, one route a line: historyDays days whole, and
// historyBytes for the days that are over; a day older, or past the bytes,
// keeps only the way each request went (slimRoute), for good. A route
// keeps no tokens or cost: the usage log's rows of it do (fillUsage).

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/gateway/daylog"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
)

const (
	historyDays  = 30
	historyBytes = 200 << 20
	historyMax   = 2000 // the routes of one day served at most: its latest
)

// HistoryDir is where the days are kept: ~/.config/magpie/requests/routes,
// beside the usage log (usage.RequestsDir).
func HistoryDir() string { return filepath.Join(usage.RequestsDir(), "routes") }

// MoveHistory moves the history of a magpie from before the requests
// folder, kept at ~/.config/magpie/routing, into it, once, as the server
// starts and before a route is kept. A history already in the folder
// stays: the old one is then left where it is.
func MoveHistory() error {
	old := filepath.Join(filepath.Dir(provider.Path()), "routing")
	if _, err := os.Stat(old); err != nil {
		return nil
	}
	if _, err := os.Stat(HistoryDir()); err == nil {
		return nil
	}
	if err := os.MkdirAll(usage.RequestsDir(), 0o755); err != nil {
		return err
	}
	return os.Rename(old, HistoryDir())
}

// keepRoutes is whether done routes are written to disk. Off in the
// package's tests: a write still going when a test ends would put the
// routing directory back into its temporary HOME as that is removed.
var keepRoutes = true

// testSandbox is testenv.Marker, which gateway can't import outside its
// tests: set in a test binary testenv isolated.
const testSandbox = "MAGPIE_TEST_SANDBOX"

// keepsRoutes says whether a done route is written to disk: never in a test
// binary testenv isolated. The write runs behind the request that ended the
// route, so one still going when its test ended put routing/ back into the
// test's config folder as that was removed, failing its TempDir cleanup
// with "directory not empty": internal/gui's TestContextTextAPI (#1543),
// and any package whose tests send a request through a gateway (gui, tui,
// agent, davsync). No test outside this package reads the history back.
func keepsRoutes() bool { return keepRoutes && os.Getenv(testSandbox) == "" }

// routeHistory is the routing history: the days on disk, and what was
// read of them. Its lock (daylog.Store's) is held while a route is added,
// the days are pruned, and while what was read of them is.
type routeHistory struct {
	daylog.Store
	counts map[string]daylog.Count // a day's file → what was read of it
	// the live page's tallies of today (DayTallies): each file's bytes
	// folded in so far, up to the end of its last whole line, so a look
	// reads only what was added since (#3383: a busy day is 350 MB)
	talliedDay string
	talliedOff map[string]int64
	tallies    map[string]*Tally
}

// history is the gateway's routing history. Its Clock is the time a route
// added prunes the days by: which day is today, and which are over or too
// old; the tests set it.
var history = &routeHistory{Store: daylog.Store{
	Dir:       HistoryDir,
	Zone:      HistoryZone,
	Clock:     time.Now,
	Days:      historyDays,
	Bytes:     historyBytes,
	FileBytes: 256 << 20,
	DayBytes:  1 << 30,
	Slim:      slimRoute,
}}

// HistoryZone is the zone the history's days are cut in, for a reader that
// names its files by day (the Context tab): Settings › Usage › Advanced ›
// Time zone when it is set, else the computer's, as before
// (settings.Location). A route's file, today's for the prune and the live
// page's tallies are all cut there, so the Routing page's days are the ones
// the page names them by (tzshim.js): a magpie on a server in UTC set to
// Asia/Shanghai put a request at 07:00 in Shanghai under yesterday
// (JackyFill on X). Days written before the zone changed keep their files.
func HistoryZone() *time.Location {
	if l := settings.OwnZone(); l != nil {
		return l
	}
	return systemZone()
}

// systemZone is the computer's zone, time.Local, the history's when none
// is set. A variable so a test sets the computer's zone without swapping
// time.Local, which races every time.Now a goroutine an earlier test left
// still makes (#4360).
var systemZone = func() *time.Location { return time.Local }

// saveRoute adds a done route to its day. Errors are swallowed: keeping
// the history must never break a call.
func saveRoute(r Route) {
	r.Seq = 0
	r.LastConvs = nil // a live request's, named by its reply once done
	// its tokens and cost are the usage log's rows of it (fillUsage)
	r.Usage, r.Tokens, r.Output, r.Reasoning = nil, 0, 0, 0
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	history.Append(r.Time, b)
}

// HistoryDay is a kept day, and how many requests it had.
type HistoryDay struct {
	Day      string `json:"day"`
	Requests int    `json:"requests"`
}

// History is the days kept, newest first, and the routes of day, oldest
// first — its latest historyMax, and whether there were more — with their
// tokens and cost.
func History(day string) (days []HistoryDay, routes []Route, cut bool) {
	days, routes, cut = historyDay(day)
	fillUsage(routes)
	return days, routes, cut
}

// HistoryDays is the routes of each of days, as History has them, read
// together: their tokens and cost in one pass over the usage log, where a
// day at a time read it again for each.
func HistoryDays(days []string) [][]Route {
	out := make([][]Route, len(days))
	var all []Route
	for i, day := range days {
		_, out[i], _ = historyDay(day)
		all = append(all, out[i]...)
	}
	fillUsage(all)
	n := 0
	for i := range out {
		n += copy(out[i], all[n:n+len(out[i])])
	}
	return out
}

// historyDay is History without the routes' tokens and cost, read under
// the history's lock, which the usage log's read isn't held in.
func historyDay(day string) (days []HistoryDay, routes []Route, cut bool) {
	history.Lock()
	defer history.Unlock()
	routes = []Route{}
	if history.counts == nil {
		history.counts = map[string]daylog.Count{}
	}
	total := 0
	for _, d := range daylog.Files(history.Dir()) {
		// a .gz is read only when it is the one asked for, or it has
		// changed since it was counted: thirty days gzipped are not read
		// again at every look; a .jsonl only past what was tallied
		c, ok := history.counts[d.Path]
		if !strings.HasSuffix(d.Path, ".gz") {
			c = daylog.Recount(d, c)
			if d.Day == day {
				// the lines before the latest historyMax aren't parsed: a
				// route is written as it is done, so the file is nearly in
				// time order, and historySlack more cover one done late
				from := int64(0)
				if k := len(c.Starts) - historyMax - historySlack; k > 0 {
					from = c.Starts[k]
				}
				daylog.ReadFrom(d.Path, from, func(line []byte) bool {
					routes = appendRoute(routes, line)
					return true
				})
			}
		} else if d.Day == day || !ok || c.Size != d.Size {
			if d.Day == day && (!ok || c.Size != d.Size) {
				// counted first, routes left as lines: a busy day's every
				// route parsed at once, to keep its latest historyMax, was
				// hundreds of MB, and a small server running the Context
				// tab went down (Yayoi_no_yume on X)
				n := 0
				daylog.Read(d.Path, func([]byte) bool { n++; return true })
				c, ok = daylog.Count{Size: d.Size, N: n}, true
			}
			n, skip := 0, -1
			if d.Day == day && ok && c.Size == d.Size {
				skip = c.N - historyMax - historySlack
			}
			daylog.Read(d.Path, func(line []byte) bool {
				if n++; d.Day == day && n > skip {
					routes = appendRoute(routes, line)
				}
				return true
			})
			c = daylog.Count{Size: d.Size, N: n}
		}
		history.counts[d.Path] = c
		if d.Day == day {
			total += c.N
		}
		if n := c.N; n > 0 {
			if len(days) > 0 && days[0].Day == d.Day {
				days[0].Requests += n // a late route's file beside the day's .gz
			} else {
				days = append([]HistoryDay{{d.Day, n}}, days...)
			}
		}
	}
	sort.SliceStable(routes, func(i, j int) bool { return routes[i].Time.Before(routes[j].Time) })
	if len(routes) > historyMax {
		routes = routes[len(routes)-historyMax:]
	}
	return days, routes, cut || total > historyMax
}

// historySlack: the lines read past a day's latest historyMax, for a
// route done after the later ones began.
const historySlack = 200

// historyParsed counts the routes History has parsed, for the tests.
var historyParsed atomic.Int64

func appendRoute(routes []Route, line []byte) []Route {
	historyParsed.Add(1)
	var r Route
	if json.Unmarshal(line, &r) != nil {
		return routes
	}
	r.routedAgain()
	r.tokensAgain()
	r.Prompt.skillsApart()
	r.Canceled = usage.CanceledBy(r.Status, r.Error) // kept before Canceled was
	return append(routes, r)
}

// tokensAgain reads a route kept when its Tokens counted the cache too:
// what it reads now, in and out (Route.Tokens), where the figure kept is
// its usage's all and the cache's part is plain.
func (r *Route) tokensAgain() {
	io, cache := 0, 0
	for _, u := range r.Usage {
		io += u.Input + u.Output
		cache += u.CacheRead + u.CacheWrite
	}
	if cache > 0 && r.Tokens == io+cache {
		r.Tokens = io
	}
}

// routedAgain reads a route kept before Routed was: a try that asked
// another magpie's routing group was marked swapped for the member it
// routed to, and is routed (usage.GroupRouted). A try kept marked swapped
// for its model spelled with other separators (deepseek-v4.1-flash
// answered as deepseek-v4-1-flash) wasn't swapped (usage.SameSpelled), nor
// was one answered under Google's name for the deployment serving its
// Gemini model (gemini-3.8-flash as gemini-3.8-flash-n) or xAI's for a Grok
// one (grok-4.7 as grok-4.7-build), usage.ServingName, nor one answered
// under the name its provider's list gives it (usage.ListedAs). Its
// agent is named again as usage.AgentOf names it now, as the ledger's
// records are: Kimi Code's "kimi-code-cli", kept before AgentOf knew it,
// is Kimi Code ("kimi") on the Routing page and the Context tab too, its
// icon and name with it, not a card of its own drawn as the cube (jiabubu).
func (r *Route) routedAgain() {
	if r.Agent != "" {
		r.Agent = usage.AgentOf(r.Agent)
	}
	for i := range r.Tries {
		if tr := &r.Tries[i]; tr.Swapped && usage.GroupRouted(tr.Model, tr.Served) {
			tr.Swapped, tr.Routed = false, true
		} else if tr.Swapped && (usage.SameSpelled(tr.Model, tr.Served) || usage.ServingName(tr.Model, tr.Served) || usage.VendorAlias(tr.Model, tr.Served) || usage.RegionTail(tr.Model, tr.Served) || usage.ListedAs(tr.ID, tr.Model, tr.Served)) {
			tr.Swapped = false
		}
	}
	if n := len(r.Tries); n > 0 && r.Swapped && !r.Tries[n-1].Swapped && !r.Tries[n-1].Routed && r.Served == r.Tries[n-1].Served {
		r.Swapped = false
	}
	if n := len(r.Tries); n > 0 && r.Swapped && r.Tries[n-1].Routed && r.Served == r.Tries[n-1].Served {
		r.Swapped, r.Routed = false, true
	}
}

// Tally is one account or key's day, as the day's history tells it: how
// often it was tried, answered and failed, its latest answer, the models
// that answered, and how its latest try left it. The Routing page's
// accounts and keys say these of a whole day (#3351), read from the
// same files the Usage page reads, where counting the trace would say
// only of the last few requests the gateway keeps. What the history
// cannot say — the readings its latest request was weighed by, one model
// resting alone — the page keeps from the trace.
type Tally struct {
	ID       string         `json:"id"` // what rests after a failure, as Weighed has it
	Provider string         `json:"provider"`
	Name     string         `json:"name,omitempty"`
	Icon     string         `json:"icon,omitempty"`
	Preset   string         `json:"preset,omitempty"`
	Who      string         `json:"who,omitempty"`
	User     string         `json:"user,omitempty"` // Weighed.User
	Kind     string         `json:"kind"`
	Agent    string         `json:"agent,omitempty"`
	Plan     string         `json:"plan,omitempty"`
	Model    string         `json:"model,omitempty"`
	Routing  string         `json:"routing,omitempty"`
	Rank     int            `json:"rank,omitempty"`
	Tried    int            `json:"tried"`
	OK       int            `json:"ok"`
	Fails    map[string]int `json:"fails,omitempty"`
	Last     int64          `json:"last,omitempty"`   // ms, of its latest answer
	AuthAt   int64          `json:"authAt,omitempty"` // ms, of its latest try refused for its sign-in (failAuth)
	Models   []string       `json:"models,omitempty"`
	Rest     *Rest          `json:"rest,omitempty"`   // how its latest try left it
	RestAt   int64          `json:"restAt,omitempty"` // ms, of when it did
	seen     int64          // ms, of the latest request that weighed it
}

// tallied is the part of a kept route the tallies read: json.Unmarshal
// leaves the rest of the line alone.
type tallied struct {
	Time  time.Time `json:"time"`
	Order []Weighed `json:"order"`
	Tries []Try     `json:"tries"`
}

// tallyKey is what the page groups an account by: its provider, its user
// and its plan (two seats of one email on different plans are two
// accounts, not one), however it is weighed into a request (its sign-in may move); a
// key or a provider by its own id.
func tallyKey(w Weighed) string {
	if w.Kind == "account" && w.Who != "" {
		k := []string{w.Provider, strings.ToLower(strings.TrimSpace(w.Who))}
		if plan := strings.ToLower(strings.TrimSpace(w.Plan)); plan != "" {
			k = append(k, plan) // a plan-less seat keeps the two-part key
		}
		b, _ := json.Marshal(k)
		return string(b)
	}
	return w.ID
}

// DayTallies counts today's history per account or key, the Usage page's
// own source. The counts ride on the history read the live page already
// asks for, every 15s while it is open, so each look folds in only the
// lines added to today's files since the last: a busy day's file is
// hundreds of MB (#3383), read whole once at most. What it returns is a
// copy, written out after the lock is let go.
func DayTallies() map[string]Tally {
	day := history.Day(history.Clock())
	history.Lock()
	defer history.Unlock()
	var files []daylog.File
	for _, d := range daylog.Files(history.Dir()) {
		if d.Day == day {
			files = append(files, d)
		}
	}
	reset := history.talliedDay != day || history.tallies == nil
	have := map[string]bool{}
	for _, d := range files {
		have[d.Path] = true
		// a file that shrank, or a .gz of today (a late route's day over
		// once), is counted again from the start: everything of the day
		if off, ok := history.talliedOff[d.Path]; ok && (d.Size < off || strings.HasSuffix(d.Path, ".gz") && d.Size != off) {
			reset = true
		}
	}
	for path := range history.talliedOff {
		if !have[path] { // a file gone, or the folder moved (a test's HOME)
			reset = true
		}
	}
	if reset {
		history.talliedDay, history.talliedOff, history.tallies = day, map[string]int64{}, map[string]*Tally{}
	}
	for _, d := range files {
		off := history.talliedOff[d.Path]
		if strings.HasSuffix(d.Path, ".gz") {
			if off == d.Size {
				continue
			}
			daylog.Read(d.Path, func(line []byte) bool { foldTally(history.tallies, line); return true })
			history.talliedOff[d.Path] = d.Size
			continue
		}
		if off < d.Size {
			history.talliedOff[d.Path] = daylog.ReadWhole(d.Path, off, func(line []byte) { foldTally(history.tallies, line) })
		}
	}
	out := make(map[string]Tally, len(history.tallies))
	for k, a := range history.tallies {
		c := *a
		c.Fails, c.Models = maps.Clone(a.Fails), slices.Clone(a.Models)
		out[k] = c
	}
	return out
}

// tallyLines counts the lines foldTally has read, for the tests.
var tallyLines atomic.Int64

// foldTally counts one kept route into tallies. A route is written as it
// is done, so a day's lines are nearly, not quite, in time order: which
// rest and which name are the latest is told by their times.
func foldTally(tallies map[string]*Tally, line []byte) {
	tallyLines.Add(1)
	var r tallied
	if json.Unmarshal(line, &r) != nil {
		return
	}
	ms := r.Time.UnixMilli()
	by := map[string]*Tally{} // a try's seat → its tally
	for _, w := range r.Order {
		k := tallyKey(w)
		a := tallies[k]
		if a == nil {
			a = &Tally{}
			tallies[k] = a
		}
		if a.seen == 0 || ms >= a.seen { // how the latest request weighed it
			a.ID, a.Provider, a.Name, a.Icon, a.Preset = w.ID, w.Provider, w.Name, w.Icon, w.Preset
			a.Who, a.User, a.Kind, a.Agent, a.Plan, a.Model, a.Routing, a.Rank = w.Who, w.User, w.Kind, w.Agent, w.Plan, w.Model, w.Routing, w.Rank
			a.seen = ms
		}
		// a rest on one model alone says nothing of the account (#1960),
		// which answers its others; the page keeps that one from the trace
		if w.Rest != nil && w.Rest.Model == "" && ms >= a.RestAt {
			rest := *w.Rest
			a.Rest, a.RestAt = &rest, ms
		}
		by[w.ID] = a
	}
	for _, tr := range r.Tries {
		a := by[tr.ID]
		if a == nil || !tr.Done || tr.Fail == "canceled" { // the agent's doing, not its
			continue
		}
		end := tr.Start.UnixMilli() + tr.Millis
		a.Tried++
		if tr.Status < 400 && tr.Fail == "" {
			a.OK++
			a.Last = max(a.Last, end)
			m := tr.Model
			if m == "" {
				for _, w := range r.Order {
					if w.ID == tr.ID {
						m = w.Model
						break
					}
				}
			}
			if m != "" && !slices.Contains(a.Models, m) {
				a.Models = append(a.Models, m)
			}
		} else {
			f := tr.Fail
			if f == "" {
				f = "other"
			}
			if f == failQuota && tr.Rest != nil && tr.Rest.Rate {
				f = failRate // counted as the vendor called it
			}
			if a.Fails == nil {
				a.Fails = map[string]int{}
			}
			a.Fails[f]++
			if f == failAuth {
				a.AuthAt = max(a.AuthAt, end)
			}
		}
		if tr.Rest != nil && tr.Rest.Model == "" && end >= a.RestAt {
			rest := *tr.Rest
			a.Rest, a.RestAt = &rest, end
		}
	}
}

// HistoryRoute searches the request's day and its neighbours (the browser and
// gateway may use different time zones), without holding up history writes.
func HistoryRoute(id int64, day time.Time) (Route, bool) {
	needle := []byte(`"id":` + strconv.FormatInt(id, 10) + `,`)
	for _, offset := range []int{0, -1, 1} {
		want := day.AddDate(0, 0, offset).Format(daylog.Form)
		for _, d := range daylog.Files(history.Dir()) { // its numbered files too
			if d.Day != want {
				continue
			}
			path := d.Path
			var found Route
			daylog.Read(path, func(line []byte) bool {
				if !fastjson.BodyHasBytes(line, needle) {
					return true
				}
				if json.Unmarshal(line, &found) != nil || found.ID != id {
					found = Route{}
					return true
				}
				found.routedAgain()
				found.tokensAgain()
				found.Prompt.skillsApart()
				found.Canceled = usage.CanceledBy(found.Status, found.Error)
				return false
			})
			if found.ID != 0 {
				one := []Route{found}
				fillUsage(one)
				return one[0], true
			}
		}
	}
	return Route{}, false
}
