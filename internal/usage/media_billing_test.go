package usage

import (
	"math"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
)

func TestMediaCostAndUnknownLegacyRowsInProjections(t *testing.T) {
	reportedHome(t)
	if err := provider.Save(provider.Provider{ID: "studio", Name: "Studio", Chat: "https://studio.test/v1", Key: "fixture", Models: []string{"refused-media"}}); err != nil {
		t.Fatal(err)
	}
	if err := provider.SetModelPrice("studio/refused-media", &catalog.Price{Input: 100}); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour)
	cost := 0.04
	Append(Record{Time: at, Agent: "claude", Provider: "studio", Model: "priced-media", Operation: "generate_content", Status: 200, Session: "media", OwnCost: &cost})
	Append(Record{Time: at.Add(time.Second), Agent: "claude", Provider: "studio", Model: "legacy-media", Operation: "transcriptions", Status: 200, Session: "media"})
	Append(Record{Time: at.Add(2 * time.Second), Agent: "claude", Provider: "studio", Model: "refused-media", Operation: "speech", Status: 400, Session: "media", Input: 11})
	Append(Record{Time: at.Add(3 * time.Second), Agent: "claude", Provider: "studio", Model: "legacy-chat", Status: 200, Session: "media"})
	Append(Record{Time: at.Add(4 * time.Second), Agent: "claude", Provider: "studio", Model: "refused-media", Operation: "speech", Status: 200, Error: "the answer was cut off", Session: "media", Input: 11})

	check := func(surface string, dollars float64, unpriced int) {
		t.Helper()
		if math.Abs(dollars-cost) > 1e-12 || unpriced != 1 {
			t.Errorf("%s: got $%v and %d unpriced, want $%v and 1 unpriced", surface, dollars, unpriced, cost)
		}
	}
	page := QueryPage(All, Filter{}, 0, 50)
	check("requests", page.Sum.Cost, page.Sum.Unpriced)
	checkRows := func(rows []Row) {
		t.Helper()
		found := false
		for _, r := range rows {
			if r.Model == "priced-media" {
				found = true
				if !r.Priced || r.OwnCost == nil || r.Cost != cost {
					t.Errorf("priced media row: %+v", r)
				}
			} else if r.Priced || r.Cost != 0 {
				t.Errorf("row should have no charge: %+v", r)
			}
		}
		if !found || len(rows) != 5 {
			t.Errorf("got %d rows, priced media present %v", len(rows), found)
		}
	}
	checkRows(page.Rows)
	rows, sum, _ := Ledger(All, Filter{})
	check("ledger", sum.Cost, sum.Unpriced)
	checkRows(rows)
	summary := Summarize(All)
	check("summary", summary.Cost, summary.Unpriced)
	var heatCost float64
	var heatUnpriced int
	for _, d := range HeatmapOf(Filter{}).Days {
		heatCost += d.Cost
		heatUnpriced += d.Unpriced
	}
	check("heatmap", heatCost, heatUnpriced)
	sessions := GatewaySessions(time.Time{}, nil)
	if len(sessions) != 1 {
		t.Fatalf("gateway sessions: %+v", sessions)
	}
	check("gateway sessions", sessions[0].Cost, sessions[0].Unpriced)
}

func TestLegacyPackedMediaErrorDoesNotKeepCharge(t *testing.T) {
	cost := 0.04
	var old rowChunk
	old.add(Row{Record: Record{Time: time.Now(), Provider: "studio", Model: "speech", Operation: "speech",
		Status: 200, Error: "the answer was cut off", OwnCost: &cost}}, "", 0, false)
	pricer := newBlockPricer(provider.Renames{}, nil, func(Record) *catalog.Price { return nil })
	defer pricer.release()
	row := pricer.block(&old).row(0)
	if !row.Failed() || row.Priced || row.Cost != 0 || row.OwnCost != nil {
		t.Errorf("legacy error row: failed %v, priced %v, cost %g, measured %v", row.Failed(), row.Priced, row.Cost, row.OwnCost)
	}
}
