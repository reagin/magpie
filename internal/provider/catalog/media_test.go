package catalog

import (
	"context"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestSyncRefreshesAnEmbeddingOnlyV2CatalogForMedia(t *testing.T) {
	useCatalogs(t, "", "")
	if err := os.MkdirAll(filepath.Dir(CachePath()), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{CachePath(), EmbeddingsPath()} {
		if err := os.WriteFile(path, []byte(`{"openai":{"models":{}}}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	kinds := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api.json":
			io.WriteString(w, `{"openai":{"models":{}}}`)
		case "/experimental/v2.0/api.json":
			kinds <- r.URL.Query().Get("type")
			io.WriteString(w, `{"openai":{"models":{"whisper-1":{"type":"transcription","cost":{"audio":{"input":{"price":0.006,"unit":"minute"}}}}}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	oldURL := modelsDevURL
	modelsDevURL = srv.URL + "/api.json"
	embeddingsTried.Store(false)
	labsTried.Store(true)
	t.Cleanup(func() { modelsDevURL = oldURL; embeddingsTried.Store(false); labsTried.Store(false) })
	if !Stale() {
		t.Error("an old v2 cache without media models did not trigger refresh")
	}
	if err := Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-kinds:
		if got != "embedding,image,video,transcription,speech" {
			t.Errorf("v2 type filter = %q", got)
		}
	default:
		t.Fatal("Sync did not ask for v2 models")
	}
	embeddingsTried.Store(false)
	if Stale() {
		t.Error("refreshed cache with the media catalog is stale")
	}
	cost, ok := MediaCost([]string{"openai"}, "whisper-1", MediaUse{Parts: map[string]float64{"audio.input:second": 90.5}})
	if !ok || math.Abs(cost-0.00905) > 1e-12 {
		t.Errorf("media price after Sync: %v (%v)", cost, ok)
	}
	if cost, ok := MediaCost([]string{"openai"}, "whisper-1", MediaUse{}); ok || cost != 0 {
		t.Errorf("audio without a duration was priced: %v (%v)", cost, ok)
	}
}
