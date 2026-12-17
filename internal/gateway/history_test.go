package gateway

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/gateway/daylog"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

// historyNoon holds the history's clock at noon of a past day and returns
// it: a test's routes, a second apart, then fall on that one day, and
// saveRoute prunes by it rather than by the real day, which may have
// turned since the test began.
func historyNoon(t *testing.T) time.Time {
	now := time.Date(2026, 9, 30, 12, 0, 0, 0, time.Local)
	history.Clock = func() time.Time { return now }
	t.Cleanup(func() { history.Clock = time.Now })
	return now
}

// A kept route has no tokens or cost of its own: they are its usage log
// rows, read back by its id in the order the live route had them — a try
// that failed and billed, then the advisor's call before the try it was
// made in — the answering try's tokens the route's. A route an older
// magpie kept with its own numbers keeps them, and one with no rows has
// none.
func TestHistoryReadsTokensFromTheUsageLog(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	now := historyNoon(t)
	day := now.Format(daylog.Form)
	usage.Append(usage.Record{RouteID: 1, Time: now, Provider: "relay", ProviderKeyID: "k1", Model: "m", Input: 7, Output: 1, Status: 529, HandedOn: true})
	usage.Append(usage.Record{RouteID: 1, Time: now, Provider: "relay", ProviderKeyID: "0123456789", Model: "m", Input: 20, Output: 5, CacheRead: 100, CacheWrite: 40, Reasoning: 2, TierSent: "priority", Status: 200})
	usage.Append(usage.Record{RouteID: 1, Time: now, Provider: "relay", Model: "adv", Input: 3, Output: 1, Status: 200, Kind: usage.KindAdvisor})
	usage.Append(usage.Record{RouteID: 9, Time: now, Provider: "relay", Model: "m", Input: 50, Output: 50, Status: 200}) // another request's
	saveRoute(Route{ID: 1, Time: now, Session: "conversation", ParentSession: "parent-conversation", Kind: "thread_title", Usage: []RouteUsage{{Provider: "stale", Input: 999}}, Tokens: 999, Done: true})
	saveRoute(Route{ID: 3, Time: now, Done: true, Status: 500})
	legacy := `{"id":2,"time":"` + now.Format(time.RFC3339Nano) + `","tokens":1000,"usage":[{"provider":"old","model":"m","in":600,"out":400}],"done":true}` + "\n"
	f, err := os.OpenFile(filepath.Join(HistoryDir(), day+".jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(legacy)
	f.Close()
	if b, _ := os.ReadFile(filepath.Join(HistoryDir(), day+".jsonl")); bytes.Contains(b, []byte("999")) || bytes.Contains(b, []byte("stale")) {
		t.Fatalf("the route kept numbers of its own:\n%s", b)
	}
	history.Prune(HistoryDir(), now.AddDate(0, 0, 1))
	want := []RouteUsage{
		{Provider: "relay", ProviderKeyID: "k1", Model: "m", Input: 7, Output: 1},
		{Provider: "relay", Model: "adv", Input: 3, Output: 1},
		{Provider: "relay", ProviderKeyID: "0123456789", Model: "m", Input: 20, Output: 5, CacheRead: 100, CacheWrite: 40, Reasoning: 2, Tier: "priority"},
	}
	check := func(r Route) {
		t.Helper()
		if r.Session != "conversation" || r.ParentSession != "parent-conversation" || !slices.EqualFunc(r.Usage, want, func(a, b RouteUsage) bool { return a == b }) || r.Tokens != 25 || r.Output != 5 || r.Reasoning != 2 {
			t.Fatalf("route 1: tokens %d out %d reasoning %d usage %+v", r.Tokens, r.Output, r.Reasoning, r.Usage)
		}
	}
	_, routes, _ := History(day)
	if len(routes) != 3 {
		t.Fatalf("%d routes", len(routes))
	}
	check(routes[0])
	if routes[1].Tokens != 0 || len(routes[1].Usage) != 0 {
		t.Fatalf("a route with no rows: %+v", routes[1])
	}
	if routes[2].Tokens != 1000 || len(routes[2].Usage) != 1 || routes[2].Usage[0].Provider != "old" {
		t.Fatalf("a route kept with its own numbers: %+v", routes[2])
	}
	r, ok := HistoryRoute(1, now)
	if !ok {
		t.Fatal("route 1 not found")
	}
	check(r)
	if got := HistoryDays([]string{day, day}); len(got) != 2 || len(got[1]) != 3 {
		t.Fatalf("days read together: %d", len(got))
	} else {
		check(got[1][0])
	}
}

// A done route is kept on disk by its day, a day that is over gzipped and
// still read, and a day too old or past the size kept slimmed (slimRoute),
// kept for good and still read.
func TestHistoryKeepsDaysAndSlimsOld(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	now := historyNoon(t)
	yday := now.AddDate(0, 0, -1)
	saveRoute(Route{ID: 1, Time: yday, Model: "a", Done: true})
	saveRoute(Route{ID: 2, Time: now, Model: "b", Done: true})
	saveRoute(Route{ID: 3, Time: now.Add(time.Second), Model: "c", Done: true})
	dir := HistoryDir()
	old := filepath.Join(dir, now.AddDate(0, 0, -historyDays-2).Format(daylog.Form)+".jsonl")
	os.WriteFile(old, []byte(`{"id":9,"model":"z","ttft":40,"order":[{"id":"k","provider":"p","used":0.5}],"tries":[{"id":"k","status":200,"ttft":40}]}`+"\n"), 0o600)

	history.Prune(dir, now)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("a day older than the days kept is still there whole")
	}
	oldDay := now.AddDate(0, 0, -historyDays-2).Format(daylog.Form)
	// the way it went, without the readings it was weighed by or its timings
	if _, rs, _ := History(oldDay); len(rs) != 1 || rs[0].ID != 9 || rs[0].Model != "z" || rs[0].TTFT != 0 ||
		len(rs[0].Order) != 1 || rs[0].Order[0].ID != "k" || rs[0].Order[0].Used != 0 || len(rs[0].Tries) != 1 || rs[0].Tries[0].Status != 200 || rs[0].Tries[0].TTFT != 0 {
		t.Fatalf("the slimmed day: %+v", rs)
	}
	if _, err := os.Stat(filepath.Join(dir, yday.Format(daylog.Form)+".jsonl.gz")); err != nil {
		t.Fatal("yesterday isn't gzipped:", err)
	}
	days, rs, _ := History(now.Format(daylog.Form))
	if len(days) != 3 || days[0].Requests != 2 || days[1].Requests != 1 || days[2].Day != oldDay || len(rs) != 2 || rs[0].Model != "b" || rs[1].Model != "c" {
		t.Fatalf("days %+v routes %+v", days, rs)
	}
	if _, rs, _ := History(yday.Format(daylog.Form)); len(rs) != 1 || rs[0].Model != "a" {
		t.Fatalf("yesterday, gzipped: %+v", rs)
	}
	// over the bytes kept: the oldest are slimmed, today stays; a slim
	// day takes none of them
	big := strings.Repeat("x", historyBytes/3)
	for i := 3; i <= 5; i++ {
		os.WriteFile(filepath.Join(dir, now.AddDate(0, 0, -i).Format(daylog.Form)+".jsonl.gz"), []byte(big), 0o600)
	}
	history.Prune(dir, now)
	var left []string
	for _, d := range daylog.Files(dir) {
		left = append(left, filepath.Base(d.Path))
	}
	want := []string{oldDay + ".slim.jsonl.gz", now.AddDate(0, 0, -5).Format(daylog.Form) + ".slim.jsonl.gz", now.AddDate(0, 0, -4).Format(daylog.Form) + ".jsonl.gz",
		now.AddDate(0, 0, -3).Format(daylog.Form) + ".jsonl.gz", yday.Format(daylog.Form) + ".jsonl.gz", now.Format(daylog.Form) + ".jsonl"}
	if strings.Join(left, ",") != strings.Join(want, ",") {
		t.Fatalf("kept %v, want %v", left, want)
	}
}

// Today's plain file, however big, takes no room from the days before it:
// it is kept whatever its size, and is a fraction of it once gzipped. A busy
// day counted plain dropped every day before it, and the Context tab
// listed only today's sessions (linkaww on Discord).
func TestHistoryTodayTakesNoRoomFromPastDays(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	now := historyNoon(t)
	dir := HistoryDir()
	saveRoute(Route{ID: 1, Time: now, Model: "a", Done: true})
	var want []string
	for i := 3; i >= 1; i-- {
		day := now.AddDate(0, 0, -i).Format(daylog.Form)
		if err := os.WriteFile(filepath.Join(dir, day+".jsonl.gz"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		want = append(want, day)
	}
	want = append(want, now.Format(daylog.Form))
	// today's file past the whole budget (sparse: no bytes written)
	if err := os.Truncate(filepath.Join(dir, now.Format(daylog.Form)+".jsonl"), historyBytes+1); err != nil {
		t.Fatal(err)
	}
	history.Prune(dir, now)
	var left []string
	for _, d := range daylog.Files(dir) {
		left = append(left, d.Day)
	}
	if !slices.Equal(left, want) {
		t.Fatalf("kept %v, want %v: the days before today dropped for today's size", left, want)
	}
}

// A route that began on a day gzipped already, its reply streamed past
// midnight and past that hour's prune, is kept with the day's other
// routes: its file is added to the day's .gz, not written over it, and the
// day is listed once with all of them, before and after. Its file added and
// left behind (magpie stopped before removing it) adds none of them again,
// however often it is left, and late routes written to it in between.
func TestHistoryKeepsALateRouteWithItsDay(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	now := historyNoon(t)
	y, m, d := now.AddDate(0, 0, -1).Date()
	yday := time.Date(y, m, d, 23, 59, 0, 0, time.Local)
	before := yday.AddDate(0, 0, -1)
	day, dir := yday.Format(daylog.Form), HistoryDir()
	late := filepath.Join(dir, day+".jsonl")
	kept := func(when string, ids ...int64) {
		t.Helper()
		want := []HistoryDay{{day, len(ids)}, {before.Format(daylog.Form), 1}}
		days, rs, _ := History(day)
		var got []int64
		for _, r := range rs {
			got = append(got, r.ID)
		}
		if !slices.Equal(days, want) || !slices.Equal(got, ids) {
			t.Errorf("%s: days %+v, routes %v; want %+v, routes %v", when, days, got, want, ids)
		}
		if days, _, _ := History(""); !slices.Equal(days, want) {
			t.Errorf("%s: days live %+v; want %+v", when, days, want)
		}
		for _, id := range ids {
			if _, ok := HistoryRoute(id, yday); !ok {
				t.Errorf("%s: route %d not found", when, id)
			}
		}
	}
	prune := func() {
		t.Helper()
		history.Prune(dir, now)
		if _, err := os.Stat(late); !os.IsNotExist(err) {
			t.Errorf("the late file is still there: %v", err)
		}
	}
	saveRoute(Route{ID: 9, Time: before, Model: "z", Done: true})
	saveRoute(Route{ID: 1, Time: yday, Model: "a", Done: true})
	prune()
	saveRoute(Route{ID: 2, Time: yday.Add(10 * time.Second), Model: "b", Done: true}) // done after the prune
	kept("beside the day's .gz", 1, 2)
	left, err := os.ReadFile(late)
	if err != nil {
		t.Fatal(err)
	}
	prune()
	kept("added to the day's .gz", 1, 2)
	os.WriteFile(late, left, 0o600)
	prune()
	kept("left behind", 1, 2)
	ids := []int64{1, 2, 3, 4}
	for _, id := range ids[2:] {
		os.WriteFile(late, left, 0o600)
		saveRoute(Route{ID: id, Time: yday.Add(time.Duration(id) * 10 * time.Second), Model: "c", Done: true})
		if left, err = os.ReadFile(late); err != nil {
			t.Fatal(err)
		}
		prune()
		kept("left behind, a late route written to it since", ids[:id]...)
	}
}

// A day's .gz cut short, by an older magpie stopped (or a disk filled) while
// writing it in place, or by a route cut short in the file it was gzipped
// from, is written anew from the whole routes it has and its file's: after
// the break none of the file's routes could be read, and after a route cut
// short the first of them would join it. A last route whole but for its
// newline is kept.
func TestHistoryKeepsADayCutShort(t *testing.T) {
	route := func(id int) string { return `{"id":` + strconv.Itoa(id) + `,"model":"m"}` + "\n" }
	for _, c := range []struct {
		name string
		gz   func(z *gzip.Writer) // writes the .gz as it was left
		file string
		ids  []int64
	}{
		// gzipped in place from its file, all three routes, and stopped
		// after the first and a half
		{"stopped while written in place", func(z *gzip.Writer) {
			z.Write([]byte(route(1) + route(2)[:9]))
			z.Flush()
		}, route(1) + route(2) + route(3), []int64{1, 2, 3}},
		// gzipped whole from a file whose second route was cut short, and a
		// late route written to the file since
		{"its file cut short", func(z *gzip.Writer) {
			z.Write([]byte(route(1) + route(2)[:9]))
			z.Close()
		}, route(3), []int64{1, 3}},
		// gzipped whole from a file whose last route was written without its
		// newline, and a late route written to the file since
		{"its last route without its newline", func(z *gzip.Writer) {
			z.Write([]byte(route(1) + strings.TrimSuffix(route(2), "\n")))
			z.Close()
		}, route(3), []int64{1, 2, 3}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			now := time.Now()
			day, dir := now.AddDate(0, 0, -1).Format(daylog.Form), HistoryDir()
			path := filepath.Join(dir, day+".jsonl")
			os.MkdirAll(dir, 0o700)
			var gz bytes.Buffer
			c.gz(gzip.NewWriter(&gz))
			os.WriteFile(path+".gz", gz.Bytes(), 0o600)
			os.WriteFile(path, []byte(c.file), 0o600)
			history.Prune(dir, now)
			days, rs, _ := History(day)
			var got []int64
			for _, r := range rs {
				got = append(got, r.ID)
			}
			if len(days) != 1 || days[0] != (HistoryDay{day, len(c.ids)}) || !slices.Equal(got, c.ids) {
				t.Errorf("days %+v, routes %v; want %s with %v", days, got, day, c.ids)
			}
			b, _ := os.ReadFile(path + ".gz")
			z, err := gzip.NewReader(bytes.NewReader(b))
			if err == nil {
				_, err = io.Copy(io.Discard, z)
			}
			if err != nil {
				t.Errorf("the .gz isn't whole: %v", err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("the file is still there: %v", err)
			}
		})
	}
}

// A day's .gz.tmp left by a magpie stopped before renaming it over the .gz
// goes at a prune once it is an hour old. A younger one, maybe another
// magpie's still being written, stays.
func TestHistoryDropsALeftGzTmp(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	now := time.Now()
	dir := HistoryDir()
	os.MkdirAll(dir, 0o700)
	left := filepath.Join(dir, now.AddDate(0, 0, -2).Format(daylog.Form)+".jsonl.gz.tmp")
	young := filepath.Join(dir, now.AddDate(0, 0, -1).Format(daylog.Form)+".jsonl.gz.tmp")
	os.WriteFile(left, []byte("\x1f\x8b\x08"), 0o600)
	os.WriteFile(young, []byte("\x1f\x8b\x08"), 0o600)
	then := now.Add(-time.Hour - time.Minute)
	if err := os.Chtimes(left, then, then); err != nil {
		t.Fatal(err)
	}
	history.Prune(dir, now)
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Errorf("the .gz.tmp left over an hour ago is still there: %v", err)
	}
	if _, err := os.Stat(young); err != nil {
		t.Errorf("a .gz.tmp written just now is gone: %v", err)
	}
}

// A day's .gz that can't be read (left by magpie run as another user, say)
// is unknown, not empty: it isn't written over from the day's file, and the
// file stays for a prune that can read the .gz.
func TestHistoryLeavesADayItCantRead(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	now := time.Now()
	day, dir := now.AddDate(0, 0, -1).Format(daylog.Form), HistoryDir()
	path := filepath.Join(dir, day+".jsonl")
	os.MkdirAll(dir, 0o700)
	var gz bytes.Buffer
	z := gzip.NewWriter(&gz)
	z.Write([]byte(`{"id":1,"model":"m"}` + "\n"))
	z.Close()
	os.WriteFile(path+".gz", gz.Bytes(), 0o600)
	os.WriteFile(path, []byte(`{"id":2,"model":"m"}`+"\n"), 0o600)
	if err := os.Chmod(path+".gz", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path + ".gz"); err == nil {
		t.Skip("a file at mode 0 still reads here: root, Windows, or a file system without Unix permissions")
	}
	history.Prune(dir, now)
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the file is gone with the .gz unread: %v", err)
	}
	os.Chmod(path+".gz", 0o600)
	history.Prune(dir, now)
	days, rs, _ := History(day)
	var got []int64
	for _, r := range rs {
		got = append(got, r.ID)
	}
	if want := []int64{1, 2}; len(days) != 1 || days[0] != (HistoryDay{day, 2}) || !slices.Equal(got, want) {
		t.Errorf("read again: days %+v, routes %v; want %s with %v", days, got, day, want)
	}
}

// A day slimmed for the size kept is slimmed whole: a late route's file
// left beside its day's .gz goes into the slim file with the .gz. The .gz
// can't be read at the prune: what it held is lost, as it was when the day
// was dropped, and the late route is kept.
func TestHistorySlimsADayWhole(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	now := historyNoon(t)
	y, m, d := now.AddDate(0, 0, -2).Date()
	late := time.Date(y, m, d, 23, 59, 0, 0, time.Local)
	day, dir := late.Format(daylog.Form), HistoryDir()
	path := filepath.Join(dir, day+".jsonl")
	saveRoute(Route{ID: 1, Time: late, Model: "a", Done: true})
	history.Prune(dir, now)
	saveRoute(Route{ID: 2, Time: late.Add(10 * time.Second), Model: "b", Done: true}) // done after the prune
	if err := os.Chmod(path+".gz", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path + ".gz"); err == nil {
		t.Skip("a file at mode 0 still reads here: root, Windows, or a file system without Unix permissions")
	}
	gz, err := os.Stat(path + ".gz")
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// a newer day takes the rest of the size kept: the day's two files are
	// over it, and either of them alone isn't
	newer := filepath.Join(dir, now.AddDate(0, 0, -1).Format(daylog.Form)+".jsonl.gz")
	if err := os.WriteFile(newer, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(newer, historyBytes-max(gz.Size(), file.Size())); err != nil {
		t.Fatal(err)
	}
	history.Prune(dir, now)
	os.Chmod(path+".gz", 0o600)
	var left []string
	for _, f := range daylog.Files(dir) {
		left = append(left, filepath.Base(f.Path))
	}
	days, rs, _ := History(day)
	var got []int64
	for _, r := range rs {
		got = append(got, r.ID)
	}
	if want := []string{day + ".slim.jsonl.gz", filepath.Base(newer)}; !slices.Equal(left, want) || !slices.Equal(got, []int64{2}) {
		t.Errorf("kept %v, days %+v, routes %v; want %v, the day slimmed whole with its late route", left, days, got, want)
	}
}

func TestRouteUsageCompactAndLegacyJSON(t *testing.T) {
	// An older full ledger record can already name the key it went out on.
	full, err := json.Marshal(usage.Record{Provider: "relay", ProviderKeyID: "0123456789", Model: "m", Input: 20})
	if err != nil {
		t.Fatal(err)
	}
	var keyed RouteUsage
	if err := json.Unmarshal(full, &keyed); err != nil || keyed.PricingRecord(time.Time{}).ProviderKeyID != "0123456789" {
		t.Fatalf("legacy key identity lost: %+v, %v", keyed, err)
	}
	// Ignore fields that full ledger records wrote into earlier route history.
	var old Route
	if err := json.Unmarshal([]byte(`{"usage":[{"t":"0001-01-01T00:00:00Z","agent":"","ms":0,"status":0,"provider":"relay","model":"m","in":20,"out":5,"cache_read":100,"cache_write":40,"reasoning":3}]}`), &old); err != nil {
		t.Fatal(err)
	}
	want := RouteUsage{Provider: "relay", Model: "m", Input: 20, Output: 5, CacheRead: 100, CacheWrite: 40, Reasoning: 3}
	if len(old.Usage) != 1 || old.Usage[0] != want {
		t.Fatalf("legacy accounting: %+v", old.Usage)
	}
	data, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Usage []map[string]json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Usage) != 1 || len(saved.Usage[0]) != 7 {
		t.Fatalf("unexpected accounting fields: %s", data)
	}
	for _, key := range []string{"t", "agent", "ms", "status"} {
		if _, ok := saved.Usage[0][key]; ok {
			t.Fatalf("unneeded field %q: %s", key, data)
		}
	}
}

func TestHistoryRouteOutsideDayLimit(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	now := time.Now()
	yesterday := now.AddDate(0, 0, -1)
	for _, at := range []time.Time{yesterday, now} {
		var data strings.Builder
		for i := 1; i <= historyMax+1; i++ {
			b, err := json.Marshal(Route{ID: at.UnixMilli() + int64(i), Time: at, Model: "model", Done: true})
			if err != nil {
				t.Fatal(err)
			}
			data.Write(b)
			data.WriteByte('\n')
		}
		if err := os.MkdirAll(HistoryDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(HistoryDir(), at.Format(daylog.Form)+".jsonl")
		if err := os.WriteFile(path, []byte(data.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		if at == yesterday {
			daylog.Gzip(path)
		}
		_, rows, cut := History(at.Format(daylog.Form))
		if !cut || len(rows) != historyMax {
			t.Fatalf("history: %d, cut %v", len(rows), cut)
		}
		id := at.UnixMilli() + 1
		if r, ok := HistoryRoute(id, at); !ok || r.ID != id || r.Model != "model" {
			t.Fatalf("route: %+v, found %v", r, ok)
		}
	}
	if _, ok := HistoryRoute(42, now); ok {
		t.Fatal("found missing route")
	}
}

func TestHistoryRouteDayAndNoLock(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	day := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	os.MkdirAll(HistoryDir(), 0o700)
	path := filepath.Join(HistoryDir(), day.AddDate(0, 0, -1).Format(daylog.Form)+".jsonl")
	os.WriteFile(path, []byte(`{"id":1234,"model":"wrong"}`+"\n"+`{"id":123,"model":"wanted"}`+"\n"), 0o600)
	daylog.Gzip(path)
	// A lookup must finish even while a history writer holds its mutex.
	history.Lock()
	done := make(chan Route, 1)
	go func() { r, _ := HistoryRoute(123, day); done <- r }()
	select {
	case r := <-done:
		history.Unlock()
		if r.ID != 123 || r.Model != "wanted" {
			t.Fatalf("%+v", r)
		}
	case <-time.After(time.Second):
		history.Unlock()
		t.Fatal("lookup waited for history mutex")
	}
	if _, ok := HistoryRoute(123, day.AddDate(0, 0, -2)); !ok {
		t.Fatal("next day was not checked")
	}
	if _, ok := HistoryRoute(123, day.AddDate(0, 0, 2)); ok {
		t.Fatal("searched outside the three-day window")
	}
}

// A done route isn't written to disk in a test binary testenv isolated,
// where the write, run behind the request, outlived the test that sent it
// and put routing/ back into its config folder as that was removed
// (#1543); outside one it is.
func TestNoRouteWrittenInATestSandbox(t *testing.T) {
	keepRoutes = true
	t.Cleanup(func() { keepRoutes = false })
	send := func() string {
		f := &fake{t: t, ctype: "application/json", reply: `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`}
		setup(t, provider.Chat, f)
		rec := httptest.NewRecorder()
		serverOf(t).Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"fake/m1","messages":[{"role":"user","content":"hi"}]}`)))
		if rec.Code != 200 {
			t.Fatal(rec.Code, rec.Body)
		}
		return HistoryDir()
	}
	t.Run("sandbox", func(t *testing.T) {
		if os.Getenv(testSandbox) == "" {
			t.Fatal("the package's TestMain left the sandbox marker unset")
		}
		dir := send()
		time.Sleep(200 * time.Millisecond) // a write begun would be on disk by now
		if _, err := os.Stat(dir); err == nil {
			t.Fatalf("a route was written to %s", dir)
		}
	})
	t.Run("outside", func(t *testing.T) {
		t.Setenv(testSandbox, "")
		dir := send()
		deadline := time.Now().Add(5 * time.Second)
		for {
			if es, _ := os.ReadDir(dir); len(es) > 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("no route written to %s", dir)
			}
			time.Sleep(10 * time.Millisecond)
		}
		// saveRoute holds the lock until its write and prune are done
		history.Lock()
		history.Unlock()
	})
}

// A look at the history reads a day's .jsonl only past what it tallied
// before, and parses only the asked day's latest lines: a busy day's file
// is 350 MB, and the Routing view looks every 15s (#3383). The routes
// tallied are blanked in place behind its back, so a look that read them
// again would count fewer.
func TestHistoryReadsOnlyWhatWasAdded(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	day, dir := time.Now().Format(daylog.Form), HistoryDir()
	path := filepath.Join(dir, day+".jsonl")
	os.MkdirAll(dir, 0o700)
	at := time.Now().Add(-time.Hour)
	line := func(id int) string {
		b, _ := json.Marshal(Route{ID: int64(id), Model: "m", Time: at.Add(time.Duration(id) * time.Millisecond)})
		return string(b) + "\n"
	}
	var b strings.Builder
	n := historyMax + historySlack + 50
	for i := 1; i <= n; i++ {
		b.WriteString(line(i))
	}
	os.WriteFile(path, []byte(b.String()), 0o600)
	if days, rs, cut := History(day); len(days) != 1 || days[0].Requests != n || len(rs) != historyMax || !cut || rs[0].ID != int64(n-historyMax+1) {
		t.Fatalf("days %+v, %d routes from %v, cut %v", days, len(rs), rs[0].ID, cut)
	}
	blank := bytes.Repeat([]byte(" "), len(line(1))-1)
	f, _ := os.OpenFile(path, os.O_WRONLY, 0)
	f.WriteAt(blank, 0)
	// a route added, and one being written
	f.WriteAt([]byte(line(n+1)+line(n + 2)[:20]), int64(b.Len()))
	f.Close()
	days, _, _ := History("")
	if len(days) != 1 || days[0].Requests != n+2 {
		t.Fatalf("days %+v, want %d requests", days, n+2)
	}
	f, _ = os.OpenFile(path, os.O_WRONLY, 0)
	f.WriteAt([]byte(line(n+2)), int64(b.Len()+len(line(n+1))))
	f.Close()
	days, rs, _ := History(day)
	if len(days) != 1 || days[0].Requests != n+2 || len(rs) != historyMax || rs[len(rs)-1].ID != int64(n+2) {
		t.Fatalf("days %+v, %d routes, last %d", days, len(rs), rs[len(rs)-1].ID)
	}
	// written over shorter: counted again from its start
	os.WriteFile(path, []byte(line(1)), 0o600)
	if days, rs, cut := History(day); len(days) != 1 || days[0].Requests != 1 || len(rs) != 1 || cut {
		t.Fatalf("written over: days %+v, %d routes, cut %v", days, len(rs), cut)
	}
}

// BenchmarkHistoryLook is the Routing view's look with no day, every 15s,
// at a busy day's file: 20k routes, one more since the last look.
func BenchmarkHistoryLook(b *testing.B) {
	b.Setenv("XDG_CONFIG_HOME", b.TempDir())
	day, dir := time.Now().Format(daylog.Form), HistoryDir()
	path := filepath.Join(dir, day+".jsonl")
	os.MkdirAll(dir, 0o700)
	r := Route{ID: 1, Model: "m", Time: time.Now(), Order: make([]Weighed, 40)}
	for i := range r.Order {
		r.Order[i] = Weighed{ID: "acct-" + strconv.Itoa(i), Provider: "codex", Name: "Codex", Icon: "/icons/codex.svg", Model: "gpt-5.5"}
	}
	one, _ := json.Marshal(r)
	one = append(one, '\n')
	os.WriteFile(path, bytes.Repeat(one, 20000), 0o600)
	History("")
	f, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	defer f.Close()
	b.ResetTimer()
	for b.Loop() {
		f.Write(one)
		History("")
	}
}

// A day that is over, asked for the first time, parses only its latest
// routes too: every route of a busy day's .gz was parsed to keep the last
// historyMax of them, and a small server opening the Usage page's Context
// tab ran out of memory (Yayoi_no_yume on X).
func TestHistoryParsesOnlyAGzDaysLatest(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := HistoryDir()
	os.MkdirAll(dir, 0o700)
	day := time.Now().AddDate(0, 0, -2)
	at := day.Add(-time.Hour)
	n := historyMax + historySlack + 3000
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	for i := 1; i <= n; i++ {
		b, _ := json.Marshal(Route{ID: int64(i), Model: "m", Time: at.Add(time.Duration(i) * time.Millisecond)})
		z.Write(append(b, '\n'))
	}
	z.Close()
	os.WriteFile(filepath.Join(dir, day.Format(daylog.Form)+".jsonl.gz"), buf.Bytes(), 0o600)
	history.Lock()
	history.counts = nil
	historyParsed.Store(0)
	history.Unlock()
	days, rs, cut := History(day.Format(daylog.Form))
	if len(days) != 1 || days[0].Requests != n || len(rs) != historyMax || !cut || rs[len(rs)-1].ID != int64(n) || rs[0].ID != int64(n-historyMax+1) {
		t.Fatalf("days %+v, %d routes, cut %v", days, len(rs), cut)
	}
	if n := historyParsed.Load(); n > historyMax+historySlack {
		t.Fatalf("parsed %d routes for a day's latest %d", n, historyMax)
	}
}

// A route kept when its tokens counted the cache too reads as one kept
// now, in and out; one already kept so, or whose cache isn't told apart,
// reads as kept.
func TestHistoryTokensCacheAside(t *testing.T) {
	use := []RouteUsage{{Input: 9, Output: 40, CacheRead: 3500, CacheWrite: 10}}
	for _, c := range []struct {
		kept, want int
		usage      []RouteUsage
	}{
		{9 + 40 + 3500 + 10, 49, use}, // kept before
		{49, 49, use},                 // kept now
		{120, 120, nil},               // no usage to tell the cache by
	} {
		r := Route{Tokens: c.kept, Usage: c.usage}
		r.tokensAgain()
		if r.Tokens != c.want {
			t.Fatalf("kept %d: reads %d, want %d", c.kept, r.Tokens, c.want)
		}
	}
}

// A magpie from before the requests folder kept its usage log and routing
// history in the config folder itself: the server moves both in as it
// starts, and a request's route reads its tokens from the log moved with
// it. Moved once: a second start finds them in place.
func TestRequestRecordsMoveIntoTheirFolder(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	now := historyNoon(t)
	day := now.Format(daylog.Form)
	conf := filepath.Dir(provider.Path())
	os.MkdirAll(filepath.Join(conf, "routing"), 0o755)
	line, _ := json.Marshal(usage.Record{RouteID: 4, Time: now, Provider: "p", Model: "m", Input: 3, Output: 2, Status: 200})
	os.WriteFile(filepath.Join(conf, "usage.jsonl"), append(line, '\n'), 0o600)
	os.WriteFile(filepath.Join(conf, "routing", day+".jsonl"), []byte(`{"id":4,"time":"`+now.Format(time.RFC3339Nano)+`","model":"m","done":true}`+"\n"), 0o600)
	for range 2 {
		if err := usage.MoveLog(); err != nil {
			t.Fatal(err)
		}
		if err := MoveHistory(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(conf, "usage.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("the old log is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(conf, "routing")); !os.IsNotExist(err) {
		t.Fatalf("the old history is still there: %v", err)
	}
	if _, rs, _ := History(day); len(rs) != 1 || rs[0].ID != 4 || rs[0].Tokens != 5 || len(rs[0].Usage) != 1 {
		t.Fatalf("moved: %+v", rs)
	}
}
