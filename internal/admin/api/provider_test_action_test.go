package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/provider"
)

// askTest posts body to the provider test action and reads its answer.
func askTest(t *testing.T, body map[string]any) (out struct {
	Results []provider.Result
	Keys    []provider.KeyTest
}) {
	t.Helper()
	b, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/admin/api/provider/test", strings.NewReader(string(b)))
	r.SetPathValue("action", "test")
	providerAction(w, r)
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%v: %d %s", body, w.Code, w.Body)
	}
	return out
}

// A provider being added or duplicated is tested as its form has it,
// before its Save: a new one with the URL and key typed, a copy with the
// key of the one it copies. Nothing is written: no provider is added, and
// the one copied keeps its base URL though the test was answered only
// under the /v1 it lacks.
func TestUnsavedProviderIsTested(t *testing.T) {
	sandboxHome(t)
	up := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(rw, r)
			return
		}
		if a := r.Header.Get("Authorization"); a != "Bearer sk-typed" && a != "Bearer sk-saved" {
			rw.WriteHeader(http.StatusUnauthorized)
			_, _ = rw.Write([]byte(`{"error":{"message":"Invalid token"}}`))
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"choices":[{"message":{"content":"hi"}}]}`))
	}))
	t.Cleanup(up.Close)
	// saved with its base short of the /v1 its API is under
	if err := provider.Save(provider.Provider{ID: "relay", Name: "Relay", Chat: up.URL, Icon: "generic", Key: "sk-saved", Models: []string{"m"}}); err != nil {
		t.Fatal(err)
	}

	got := askTest(t, map[string]any{"new": true, "chat": up.URL + "/v1", "key": "sk-typed", "test": []string{"m", "n"}}).Results
	if len(got) != 2 || !got[0].OK || got[0].Model != "m" || !got[1].OK || got[1].Model != "n" {
		t.Fatalf("a new provider's models: %+v", got)
	}
	if got := askTest(t, map[string]any{"new": true, "chat": up.URL + "/v1", "key": "sk-wrong", "test": []string{"m"}}).Results; got[0].OK || got[0].Status != http.StatusUnauthorized {
		t.Fatalf("a wrong key typed: %+v", got)
	}

	got = askTest(t, map[string]any{"new": true, "copyOf": "relay", "chat": up.URL, "test": []string{"m"}}).Results
	if !got[0].OK || got[0].V1 != up.URL+"/v1" {
		t.Fatalf("the copy's model: %+v", got)
	}
	if got := askTest(t, map[string]any{"new": true, "copyOf": "relay", "chat": up.URL + "/v1"}).Results; len(got) == 0 || !got[0].OK {
		t.Fatalf("the copy's endpoints: %+v", got)
	}

	if p, err := provider.Find("relay"); err != nil || p.Chat != up.URL || p.Key != "sk-saved" {
		t.Fatalf("a test wrote to the provider copied: %+v %v", p, err)
	}
	if all := provider.All(); len(all) != 1 {
		t.Fatalf("a test added a provider: %+v", all)
	}
}

// With every set, each model is asked on every key that is on and the
// answer is by key, so the editor can say which key is dead; a test
// pinned to one key is that key's alone.
func TestProviderTestAsksEveryKey(t *testing.T) {
	sandboxHome(t)
	up := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-b" {
			rw.WriteHeader(http.StatusUnauthorized)
			_, _ = rw.Write([]byte(`{"error":{"message":"Invalid token"}}`))
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"choices":[{"message":{"content":"hi"}}]}`))
	}))
	t.Cleanup(up.Close)
	if err := provider.Save(provider.Provider{ID: "relay", Name: "Relay", Chat: up.URL + "/v1", Icon: "generic",
		Key: "sk-a", KeyName: "first", KeyProtocol: provider.Chat, Models: []string{"m", "n"},
		Keys: []provider.KeyAccount{{Name: "second", Key: "sk-b", Protocol: provider.Chat}}}); err != nil {
		t.Fatal(err)
	}
	got := askTest(t, map[string]any{"id": "relay", "test": []string{"m", "n"}, "every": true})
	if len(got.Keys) != 2 || got.Results != nil {
		t.Fatalf("every key: %+v", got)
	}
	for i, want := range []struct {
		name string
		ok   bool
	}{{"first", false}, {"second", true}} {
		k := got.Keys[i]
		if k.Name != want.name || len(k.Results) != 2 || k.Results[0].OK != want.ok || k.Results[1].OK != want.ok || k.Results[1].Model != "n" {
			t.Fatalf("key %d: %+v", i, k)
		}
	}
	p, _ := provider.Find("relay")
	pinned := askTest(t, map[string]any{"id": "relay", "test": []string{"m"}, "every": true, "account": p.TestPicks()[1].ID})
	if len(pinned.Keys) != 0 || len(pinned.Results) != 1 || !pinned.Results[0].OK {
		t.Fatalf("pinned: %+v", pinned)
	}
}
