package gateway

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/usage"
	"github.com/yetone/magpie/internal/usage/usageapi"
)

func installMediaPrices(t *testing.T, models string) {
	t.Helper()
	path := catalog.EmbeddingsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(models), 0o644); err != nil {
		t.Fatal(err)
	}
	catalog.Reset()
	t.Cleanup(catalog.Reset)
}

func TestMediaBillingSpeechInUsageAndExport(t *testing.T) {
	fresh(t)
	installMediaPrices(t, `{"openai":{"models":{"tts-1":{"type":"speech","canonical_id":"openai/tts-1","cost":{"text":{"input":{"unit":"character","price":15}}}}}}}`)
	up := httptest.NewServer(&speaker{})
	t.Cleanup(up.Close)
	if err := provider.Save(provider.Provider{ID: "voice", Name: "Voice", Chat: up.URL + "/v1", Key: "key", PriceRate: 3, Models: []string{"tts-1"},
		EndpointPriceRates: map[string]float64{string(provider.Chat): 5},
		RateWindows:        []provider.RateWindow{{Start: "00:00", End: "24:00", Rate: 2}}}); err != nil {
		t.Fatal(err)
	}
	s := serverOf(t)
	code, _, got := postSpeech(t, s, "/v1/audio/speech", `{"model":"voice/tts-1","input":"你好😀é","voice":"nova"}`)
	if code != 200 || !bytes.Equal(got, mp3) {
		t.Fatalf("speech: %d %d bytes", code, len(got))
	}
	const want = 0.00036 // 4 Unicode characters at $15/million, at rates 3 and 2
	rec := lastUsage(t)
	if rec.OwnCost == nil || math.Abs(*rec.OwnCost-want) > 1e-12 || rec.Input != 0 || rec.Output != 0 {
		t.Errorf("persisted speech: cost %v, input %d, output %d; want %v and no tokens", rec.OwnCost, rec.Input, rec.Output, want)
	}
	tr, _ := oneSideRoute(t, s, "speech")
	if tr.Tokens != 0 || len(tr.Usage) != 1 {
		t.Fatalf("speech route: %d tokens, usage %+v", tr.Tokens, tr.Usage)
	}
	if cost := tr.Usage[0].PricingRecord(tr.Time).OwnCost; cost == nil || math.Abs(*cost-want) > 1e-12 {
		t.Errorf("speech route cost = %v, want %v", cost, want)
	}
	log, err := os.ReadFile(usage.Path())
	if err != nil {
		t.Fatal(err)
	}
	var persisted usage.Record
	if err := json.Unmarshal(log, &persisted); err != nil || persisted.OwnCost == nil || math.Abs(*persisted.OwnCost-want) > 1e-12 {
		t.Errorf("usage log did not keep the billed speech cost: %s (%v)", log, err)
	}

	r := httptest.NewRequest("GET", "/v1/magpie/usage/requests?period=all", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	var page usageapi.Ledger
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Rows) != 1 || !page.Rows[0].Priced || math.Abs(page.Rows[0].Cost-want) > 1e-12 {
		t.Errorf("requests API: %d %s; want a priced row at %v", w.Code, w.Body, want)
	}
	rows, sum, _ := usage.Ledger(usage.All, usage.Filter{})
	if math.Abs(sum.Cost-want) > 1e-12 || sum.Unpriced != 0 {
		t.Errorf("ledger: cost %v, unpriced %d", sum.Cost, sum.Unpriced)
	}
	var out bytes.Buffer
	if err := usage.WriteCSV(&out, rows); err != nil {
		t.Fatal(err)
	}
	data, err := csv.NewReader(&out).ReadAll()
	if err != nil || len(data) != 2 || data[1][slices.Index(usage.CSVHeader, "cost_usd")] != "0.000360" {
		t.Errorf("CSV: %v %v", data, err)
	}
}

func TestMediaBillingCountsReturnedImages(t *testing.T) {
	fresh(t)
	up := httptest.NewServer(&easel{})
	t.Cleanup(up.Close)
	if err := provider.Save(provider.Provider{ID: "art", Name: "Art", Chat: up.URL + "/v1", Key: "key", Catalog: "art", Models: []string{"gpt-image-1"}}); err != nil {
		t.Fatal(err)
	}
	s := serverOf(t)
	installMediaPrices(t, `{"art":{"models":{"gpt-image-1":{"type":"image","cost":{"image":{"output":{"unit":"image","price":0.02}}}}}}}`)
	code, answer, raw := postImages(t, s, "/v1/images/generations", "application/json", `{"model":"art/gpt-image-1","prompt":"a magpie","n":2}`)
	if code != 200 || len(answer.Data) != 1 {
		t.Fatalf("image generation: %d %s", code, raw)
	}
	assertMediaCost(t, 0.02)
}

func TestMediaBillingUsesSuccessfulImageResolution(t *testing.T) {
	s, e := tierEaseled(t, pngBytes)
	installMediaPrices(t, `{"openai":{"models":{"gpt-image-2":{"type":"image","canonical_id":"openai/gpt-image-2","cost":{"image":{"output":{"unit":"image","price":0.02,"overrides":[{"when":{"resolution":{"equals":"4K"}},"price":0.08}]}}}}}}}`)
	const drawing = `{"model":"relay/gpt-image-2","prompt":"a magpie","resolution":"4K"}`
	if code, _, raw := postImages(t, s, "/v1/images/generations", "application/json", drawing); code != 200 {
		t.Fatalf("4K image: %d %s", code, raw)
	}
	assertMediaCost(t, 0.08)
	e.mu.Lock()
	e.refuse = func(m map[string]any) bool { return m["size"] != nil }
	e.mu.Unlock()
	if code, _, raw := postImages(t, s, "/v1/images/generations", "application/json", drawing); code != 200 {
		t.Fatalf("fallback image: %d %s", code, raw)
	}
	if sent := e.sent(); len(sent) != 3 || sent[1]["size"] != "2880x2880" || sent[2]["size"] != nil {
		t.Fatalf("image requests: %v", sent)
	}
	assertMediaCost(t, 0.02)
}

func TestMediaBillingUsesSentModelPriceWithLocalOverride(t *testing.T) {
	s, e := tierEaseled(t, pngBytes)
	installMediaPrices(t, `{"openai":{"models":{"gpt-image-2":{"type":"image","canonical_id":"openai/gpt-image-2","cost":{"image":{"output":{"unit":"image","price":0.08}}}},"gpt-image-1":{"type":"image","canonical_id":"openai/gpt-image-1","cost":{"image":{"output":{"unit":"image","price":0.02}}}}}}}`)
	const alias = "relay/gpt-image-2"
	if err := provider.SetUpstreamName(alias, "gpt-image-1"); err != nil {
		t.Fatal(err)
	}
	e.refuse = func(m map[string]any) bool {
		if m["model"] == "gpt-image-1" {
			if err := provider.SetUpstreamName(alias, "gpt-image-2"); err != nil {
				t.Error(err)
			}
		}
		return false
	}
	const drawing = `{"model":"relay/gpt-image-2","prompt":"a magpie"}`
	if code, _, raw := postImages(t, s, "/v1/images/generations", "application/json", drawing); code != 200 {
		t.Fatalf("mapped image: %d %s", code, raw)
	}
	if sent := e.sent(); len(sent) != 1 || sent[0]["model"] != "gpt-image-1" {
		t.Fatalf("image requests: %v", sent)
	}
	if record := lastUsage(t); record.Model != "gpt-image-2" {
		t.Errorf("recorded model = %q, want local model", record.Model)
	}
	assertMediaCost(t, 0.02)
	if err := provider.SetModelPrice(alias, &catalog.Price{}); err != nil {
		t.Fatal(err)
	}
	if code, _, raw := postImages(t, s, "/v1/images/generations", "application/json", drawing); code != 200 {
		t.Fatalf("free mapped image: %d %s", code, raw)
	}
	assertMediaCost(t, 0)
}

func TestMediaBillingUsesVideoResolutionAtCreation(t *testing.T) {
	fresh(t)
	up := newOpenAIVideos(t)
	saveFetched(t, provider.Provider{ID: "studio", Name: "Studio", Chat: up.URL + "/v1", Key: "sk-studio", Catalog: "studio", PriceRate: 3,
		KeyPriceRates: map[string]float64{provider.KeyID("sk-studio"): 2}})
	installMediaPrices(t, `{"studio":{"models":{"vid-1":{"type":"video","cost":{"video":{"output":{"unit":"second","price":0.05,"overrides":[{"when":{"resolution":{"equals":"720p"}},"price":0.07}]}}}}}}}`)
	h := serverOf(t).Handler()
	code, obj, raw := asKey(t, h, "", "POST", "/v1/videos", `{"model":"studio/vid-1","prompt":"a cat on a fence","seconds":4,"size":"1280x720"}`)
	id, _ := obj["id"].(string)
	if code != 200 || id == "" {
		t.Fatalf("video creation: %d %s", code, raw)
	}
	assertMediaCost(t, 0.56)
	if code, _, raw := asKey(t, h, "", "GET", "/v1/videos/"+id, ""); code != 200 {
		t.Fatalf("video poll: %d %s", code, raw)
	}
	rows, sum, _ := usage.Ledger(usage.All, usage.Filter{})
	if len(rows) != 1 || math.Abs(sum.Cost-0.56) > 1e-12 {
		t.Errorf("video creation and poll charged %v across %d rows", sum.Cost, len(rows))
	}
}

func TestMediaBillingPreservesUserTokenPrice(t *testing.T) {
	s, _ := easeled(t)
	installMediaPrices(t, `{"art":{"models":{"gpt-image-1":{"type":"image","canonical_id":"art/gpt-image-1","cost":{"image":{"output":{"unit":"image","price":0.02}}}}}}}`)
	if err := provider.SetModelPrice("art/gpt-image-1", &catalog.Price{Input: 100, Output: 100}); err != nil {
		t.Fatal(err)
	}
	const prompt = `{"model":"art/gpt-image-1","prompt":"a magpie"}`
	if code, _, raw := postImages(t, s, "/v1/images/generations", "application/json", prompt); code != 200 {
		t.Fatalf("image generation: %d %s", code, raw)
	}
	if rec := lastUsage(t); rec.OwnCost != nil {
		t.Fatal("a user-set token tariff was replaced by the media tariff")
	}
	rows, _, _ := usage.Ledger(usage.All, usage.Filter{})
	if len(rows) != 1 || !rows[0].Priced || math.Abs(rows[0].Cost-0.0107) > 1e-12 {
		t.Fatalf("user-priced image: %+v", rows)
	}
	if err := provider.SetModelPrice("art/gpt-image-1", &catalog.Price{}); err != nil {
		t.Fatal(err)
	}
	if code, _, raw := postImages(t, s, "/v1/images/generations", "application/json", prompt); code != 200 {
		t.Fatalf("free image generation: %d %s", code, raw)
	}
	assertMediaCost(t, 0)
}

func TestMediaBillingUsesTranscriptionDuration(t *testing.T) {
	fresh(t)
	installMediaPrices(t, `{"openai":{"models":{"whisper-1":{"type":"transcription","canonical_id":"openai/whisper-1","cost":{"audio":{"input":{"unit":"minute","price":0.006}}}}}}}`)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.FormValue("response_format") == "text" {
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, "Hear the magpie.")
			return
		}
		io.WriteString(w, `{"text":"Hear the magpie.","usage":{"type":"duration","seconds":90.5}}`)
	}))
	t.Cleanup(up.Close)
	if err := provider.Save(provider.Provider{ID: "ears", Name: "Ears", Chat: up.URL + "/v1", Key: "key", Models: []string{"whisper-1"}}); err != nil {
		t.Fatal(err)
	}
	s := serverOf(t)
	body, ctype := audioFormBody(t, "model", "ears/whisper-1")
	code, _, raw := postAudio(t, s, "/v1/audio/transcriptions", ctype, body)
	if code != 200 || !strings.Contains(raw, `"seconds":90.5`) {
		t.Fatalf("transcription: %d %s", code, raw)
	}
	assertMediaCost(t, 0.00905)
	body, ctype = audioFormBody(t, "model", "ears/whisper-1", "response_format", "text")
	if code, _, raw := postAudio(t, s, "/v1/audio/translations", ctype, body); code != 200 || raw != "Hear the magpie." {
		t.Fatalf("translation: %d %s", code, raw)
	}
	page := usage.QueryPage(usage.All, usage.Filter{}, 0, 10)
	if page.Sum.Unpriced != 1 || math.Abs(page.Sum.Cost-0.00905) > 1e-12 {
		t.Errorf("transcription and translation: cost %v, unpriced %d", page.Sum.Cost, page.Sum.Unpriced)
	}
}

func assertMediaCost(t *testing.T, want float64) {
	t.Helper()
	rec := lastUsage(t)
	if rec.OwnCost == nil {
		t.Errorf("missing persisted cost for %s/%s, want %v", rec.Provider, rec.Model, want)
	} else if math.Abs(*rec.OwnCost-want) > 1e-12 {
		t.Errorf("persisted cost for %s/%s: got %v, want %v", rec.Provider, rec.Model, *rec.OwnCost, want)
	}
}
