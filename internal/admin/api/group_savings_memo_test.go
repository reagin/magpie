package api

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
)

func TestSavedReadAgainOnlyOnChange(t *testing.T) {
	sandboxHome(t)
	now := time.Date(2026, 12, 12, 23, 45, 0, 0, time.UTC)
	set := settings.Settings{ModelPrices: map[string]settings.ModelPrice{
		"cheap/m": settings.StatedPrice(catalog.Price{Input: 1, Output: 2}),
		"dear/m":  settings.StatedPrice(catalog.Price{Input: 5, Output: 25}),
	}}
	if err := settings.Save(set); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"cheap", "dear"} {
		if err := provider.Save(provider.Provider{ID: id, Name: id, Key: "test", Chat: "http://127.0.0.1:1/v1", Models: []string{"m"}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := provider.SaveGroup(provider.Group{ID: "mix", Name: "Mix", Members: []string{"cheap/m", "dear/m"}}); err != nil {
		t.Fatal(err)
	}
	add := func(at time.Time) {
		usage.Append(usage.Record{Requested: "group/mix", Provider: "cheap", Model: "m", Output: 1_000_000, Status: 200, Time: at})
	}
	add(now.AddDate(0, 0, -6))
	add(now.AddDate(0, 0, -8))
	if _, known := usage.LogVersion(); !known {
		t.Fatal("the fixture log has no version")
	}
	if d := dearMembers(now)["mix"]; d.member != "dear/m" {
		g, ms, ok := provider.FindGroup("group/mix")
		t.Fatalf("fixture prices: %+v, group %+v (%v), %d members", d, g, ok, len(ms))
	}
	if got := len(usage.Load(time.Time{})); got != 2 {
		t.Fatalf("fixture log: %d calls, want 2", got)
	}
	read := func(at time.Time, month, week int, alone float64) (*groupSaved, map[string]groupSaving) {
		t.Helper()
		r := routingSavings(at, usage.Month)
		g := groupSavings(at)
		if r.Calls != month || g["mix"].Calls != week || r.Alone != alone || len(r.Groups) != 1 {
			t.Fatalf("%v: month %d calls/$%v, week %d calls, want %d/$%v and %d", at, r.Calls, r.Alone, g["mix"].Calls, month, alone, week)
		}
		return &r.Groups[0], g
	}
	row, first := read(now, 2, 1, 50)
	if nextRow, again := read(now.Add(2*time.Minute), 2, 1, 50); row != nextRow || reflect.ValueOf(first).Pointer() != reflect.ValueOf(again).Pointer() {
		t.Fatal("the same inputs rebuilt the savings")
	}
	add(now)
	read(now.Add(4*time.Minute), 3, 2, 75)
	set = settings.Load()
	price := set.ModelPrices["dear/m"]
	price.Output = new(float64(50))
	set.ModelPrices["dear/m"] = price
	if err := settings.Save(set); err != nil {
		t.Fatal(err)
	}
	read(now.Add(6*time.Minute), 3, 2, 150)
	_, first = read(now.Add(14*time.Minute+45*time.Second), 3, 2, 150)
	if _, again := read(now.Add(15*time.Minute), 3, 1, 150); reflect.ValueOf(first).Pointer() == reflect.ValueOf(again).Pointer() {
		t.Fatal("a new day reused the weekly savings")
	}
	_, first = read(now.Add(16*time.Minute), 3, 1, 150)
	if _, again := read(now.Add(25*time.Minute), 3, 1, 150); reflect.ValueOf(first).Pointer() == reflect.ValueOf(again).Pointer() {
		t.Fatal("savings were reused past the ten-minute rebuild interval")
	}
}

func TestSavedProofCountsCallsInPlace(t *testing.T) {
	at := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	calls := make([]usage.Record, 6000)
	for i := range calls {
		calls[i] = usage.Record{Time: at.Add(time.Duration(i) * time.Second), Provider: fmt.Sprintf("prov-%d", i%3),
			Model: fmt.Sprintf("vendor/model-%d", i%2), Agent: "claude", Input: i, Output: 1}
	}
	price := catalog.Price{Input: 1, Output: 2}
	var pr *savedProof
	allocs := testing.AllocsPerRun(3, func() {
		pr = nil
		for _, r := range calls {
			pr = pr.add(r, &price, 1, 2)
		}
	})
	if allocs > 40 {
		t.Errorf("%d calls counted in %.0f allocations", len(calls), allocs)
	}
	if len(pr.Members) != 6 {
		t.Fatalf("%d members, want 6", len(pr.Members))
	}
	for _, m := range pr.Members {
		if m.Calls != 1000 || m.Cost != 1000 || m.Alone != 2000 {
			t.Errorf("%s: %d calls, cost %v, alone %v", m.Member, m.Calls, m.Cost, m.Alone)
		}
	}
	pr.latest()
	if len(pr.Recent) != proofRecent {
		t.Fatalf("%d recent calls, want %d", len(pr.Recent), proofRecent)
	}
	for i, c := range pr.Recent {
		r := calls[len(calls)-1-i]
		if !c.Time.Equal(r.Time) || c.Member != r.Provider+"/"+r.Model || c.Input != r.Input {
			t.Errorf("recent %d: got %+v, want call %+v", i, c, r)
		}
	}
}
