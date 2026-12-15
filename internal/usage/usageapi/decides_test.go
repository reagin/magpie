package usageapi

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/platform/testenv"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

// A decision model's calls are short asks meant to be cached little, so
// the Usage page never marks their cache hit rate low: its model's group,
// and the group of a provider that only decides, say so (Decides); a chat
// model's and its provider's don't.
func TestDecisionModelsAreMarked(t *testing.T) {
	home := t.TempDir()
	testenv.SetHome(t, home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	for _, p := range []provider.Provider{
		{ID: "jev", Name: "Jev", Key: "k", Decide: "http://127.0.0.1:1/v1", Models: []string{"jev-1"}},
		{ID: "relay", Name: "Relay", Key: "k2", Chat: "http://127.0.0.1:2/v1", Models: []string{"m"}},
	} {
		if err := provider.Save(p); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	for i, r := range []usage.Record{
		{Provider: "jev", Model: "jev/jev-1", Input: 100, Output: 1},
		{Provider: "relay", Model: "relay/m", Input: 100, Output: 20},
	} {
		r.Time, r.Agent, r.Status = now.Add(-time.Duration(i+1)*time.Minute), "codex", 200
		usage.Append(r)
	}

	s := State(usage.All)
	marked := func(gs []Group) map[string]bool {
		out := map[string]bool{}
		for _, g := range gs {
			out[g.Provider+"|"+g.ID] = g.Decides
		}
		return out
	}
	models, providers := marked(s.Models), marked(s.Providers)
	if len(models) != 2 || len(providers) != 2 {
		t.Fatalf("models %v, providers %v", models, providers)
	}
	for k, v := range models {
		if want := k[:3] == "jev"; v != want {
			t.Errorf("model %s: decides %v, want %v", k, v, want)
		}
	}
	for k, v := range providers {
		if want := k[:3] == "jev"; v != want {
			t.Errorf("provider %s: decides %v, want %v", k, v, want)
		}
	}
}
