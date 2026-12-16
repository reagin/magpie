package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/magpie/internal/gateway/classify"
	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/provider"
)

// sampledSent is one request the vendors behind sampled were sent.
type sampledSent struct {
	host, model, effort string
	temp                bool
}

// sampled is a gateway with OpenAI's key (oa), a relay in front of OpenAI
// (rl) and a routing group of the key's gpt-6.2-sol (g). Both answer as
// OpenAI does: a reasoning model takes temperature only at effort none,
// and only gpt-6-luna has a none level.
func sampled(t *testing.T) (*Server, func() []sampledSent) {
	t.Helper()
	fresh(t)
	writeCatalog(t, `{"openai":{"id":"openai","name":"OpenAI","models":{
	  "gpt-6-luna":{"id":"gpt-6-luna","name":"GPT-6 Luna","reasoning":true,"temperature":true,"reasoning_options":[{"type":"effort","values":["none","low","medium","high","xhigh"]}]},
	  "gpt-6.2-sol":{"id":"gpt-6.2-sol","name":"GPT-6.2 Sol","reasoning":true,"reasoning_options":[{"type":"effort","values":["low","medium","high","xhigh"]}]},
	  "gpt-4.1":{"id":"gpt-4.1","name":"GPT-4.1","temperature":true}}}}`)
	var mu sync.Mutex
	var sent []sampledSent
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var q struct {
			Model           string   `json:"model"`
			Temperature     *float64 `json:"temperature"`
			ReasoningEffort string   `json:"reasoning_effort"`
		}
		json.Unmarshal(b, &q)
		mu.Lock()
		sent = append(sent, sampledSent{r.Header.Get("X-Test-Host"), q.Model, q.ReasoningEffort, q.Temperature != nil})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if openAIReasoningModel(q.Model) && q.Temperature != nil && !(q.ReasoningEffort == "none" && q.Model == "gpt-6-luna") {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"Unsupported value: 'temperature' does not support 0.1 with this model. Only the default (1) value is supported.","type":"invalid_request_error","param":"temperature","code":"unsupported_value"}}`)
			return
		}
		io.WriteString(w, `{"id":"x","object":"chat.completion","model":"`+q.Model+`","choices":[{"index":0,"message":{"role":"assistant","content":"1"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}}`)
	}))
	t.Cleanup(up.Close)
	to, _ := url.Parse(up.URL)
	for _, p := range []provider.Provider{
		{ID: "oa", Name: "OpenAI", Catalog: "openai", Key: "ko", Chat: "https://api.openai.com/v1", Models: []string{"gpt-6-luna", "gpt-6.2-sol", "gpt-4.1"}},
		{ID: "rl", Name: "Relay", Key: "kr", Chat: "https://relay.example/v1", Models: []string{"gpt-6-luna", "gpt-6.2-sol", "gpt-4.1"}},
	} {
		if err := provider.Save(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := provider.SaveGroup(provider.Group{ID: "g", Name: "G", Members: []string{"oa/gpt-6.2-sol"}, Routing: provider.Ordered}); err != nil {
		t.Fatal(err)
	}
	s := serverOf(t)
	s.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r.Header.Set("X-Test-Host", r.URL.Host)
		r.URL.Scheme, r.URL.Host = to.Scheme, to.Host
		return http.DefaultTransport.RoundTrip(r)
	})}
	return s, func() []sampledSent {
		mu.Lock()
		defer mu.Unlock()
		out := sent
		sent = nil
		return out
	}
}

// On OpenAI, a known reasoning effort drops sampling on the first try.
// A default that can take none or a relay keeps the caller's first try.
func TestOpenAIReasoningModelSamplingAttempts(t *testing.T) {
	chat := func(model, effort string) string {
		b := `{"model":"` + model + `","temperature":0.1,"top_p":0.8,"messages":[{"role":"user","content":"hi"}]`
		if effort != "" {
			b += `,"reasoning_effort":"` + effort + `"`
		}
		return b + `}`
	}
	for _, c := range []struct {
		name, body string
		temps      []bool
	}{
		{"group-medium", chat("group/g", "medium"), []bool{false}},
		{"key-none", chat("oa/gpt-6-luna", "none"), []bool{true}},
		{"key-default", chat("oa/gpt-6-luna", ""), []bool{true, false}},
		{"key-sol-low", chat("oa/gpt-6.2-sol", "low"), []bool{false}},
		{"key-sol-default", chat("oa/gpt-6.2-sol", ""), []bool{false}},
		{"key-gpt-4.1", chat("oa/gpt-4.1", ""), []bool{true}},
		{"relay-medium", chat("rl/gpt-6-luna", "medium"), []bool{true, false}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, took := sampled(t)
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(c.body)))
			sent := took()
			temps := make([]bool, 0, len(sent))
			for _, try := range sent {
				temps = append(temps, try.temp)
			}
			if rec.Code != 200 || !slices.Equal(temps, c.temps) {
				t.Fatalf("%d %s: sent %+v, want temperature on tries %v", rec.Code, rec.Body, sent, c.temps)
			}
		})
	}

}

// The routing classifier's temperature 0 is magpie's own: it is left out
// for an OpenAI reasoning model wherever the request goes, a relay and a
// group included, so no call spends a refused first try. A model that
// takes it is still asked at 0.
func TestOwnSamplingLeftOutForReasoningModels(t *testing.T) {
	for _, c := range []struct {
		model string
		temp  bool
	}{
		{"rl/gpt-6.2-sol", false},
		{"group/g", false},
		{"oa/gpt-6.2-sol", false},
		{"rl/gpt-4.1", true},
	} {
		t.Run(c.model, func(t *testing.T) {
			s, took := sampled(t)
			v, err := s.askClassifier(c.model, []string{"code", "chat"}, classify.Before{}, false, "hi")
			sent := took()
			if err != nil || v.Intent != "code" {
				t.Fatalf("%+v %v: %+v", v, err, sent)
			}
			if len(sent) != 1 || sent[0].temp != c.temp {
				t.Fatalf("sent %+v, want one request with temperature %v", sent, c.temp)
			}
		})
	}
}

// The rule is based on the model ID and leaves the original body intact.
func TestOpenAIReasoningSamplingScope(t *testing.T) {
	fresh(t)
	key := provider.Provider{ID: "k", Key: "x", Chat: "https://api.openai.com/v1", Responses: "https://api.openai.com/v1"}
	azure := provider.Provider{ID: "az", Key: "x", Chat: "https://r.openai.azure.com/openai/v1"}
	relay := provider.Provider{ID: "rl", Key: "x", Chat: "https://relay.example/v1"}
	openrouter := provider.Provider{ID: "or", Key: "x", Chat: "https://openrouter.ai/api/v1"}
	copilot := provider.Provider{ID: "copilot", Account: &provider.Account{Agent: "copilot"}, Chat: "https://api.individual.githubcopilot.com"}
	other := provider.Provider{ID: "c2", Account: &provider.Account{Agent: "claude"}, Chat: "https://api.openai.com/v1"}
	for _, c := range []struct {
		name   string
		p      provider.Provider
		to     provider.Protocol
		model  string
		effort string
		own    bool
		drop   bool
	}{
		{"key-medium", key, provider.Chat, "gpt-6-luna", "medium", false, true},
		{"key-responses-xhigh", key, provider.Responses, "gpt-6.1-terra", "xhigh", false, true},
		{"key-gpt5-minimal", key, provider.Chat, "gpt-5", "minimal", false, true},
		{"key-o3-low", key, provider.Chat, "o3", "low", false, true},
		{"key-o4-mini-default", key, provider.Chat, "o4-mini", "", false, true},
		{"key-none", key, provider.Chat, "gpt-6-luna", "none", false, false},
		{"key-gpt-4.1", key, provider.Chat, "gpt-4.1", "", false, false},
		{"key-gpt-4o-medium", key, provider.Chat, "gpt-4o", "medium", false, false},
		{"key-chat-latest", key, provider.Chat, "gpt-5-chat-latest", "", false, false},
		{"key-anthropic-api", key, provider.Anthropic, "gpt-6-luna", "medium", false, false},
		{"azure-medium", azure, provider.Chat, "gpt-6-luna", "medium", false, true},
		{"copilot-medium", copilot, provider.Chat, "gpt-6-luna", "medium", false, true},
		{"other-account", other, provider.Chat, "gpt-6-luna", "medium", false, false},
		{"relay-medium", relay, provider.Chat, "gpt-6-luna", "medium", false, false},
		{"openrouter-medium", openrouter, provider.Chat, "openai/gpt-6-luna", "medium", false, false},
		{"own-relay-low", relay, provider.Chat, "gpt-6.2-sol", "low", true, true},
		{"own-relay-default", relay, provider.Chat, "gpt-6-luna", "", true, true},
		// none on a model not known to take none is still magpie's guess
		{"own-relay-none", relay, provider.Chat, "gpt-6.2-sol", "none", true, true},
		{"own-relay-gpt-4.1", relay, provider.Chat, "gpt-4.1", "", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			body := []byte(`{"model":"` + c.model + `","temperature":0.1,"top_p":0.8}`)
			switch {
			case c.effort != "" && c.to == provider.Responses:
				body = fastjson.WithFields(body, map[string]any{"reasoning": map[string]string{"effort": c.effort}})
			case c.effort != "":
				body = withBodyEffort(c.to, body, c.effort)
			}
			was := string(body)
			got := openAIReasoningSampling(c.p, c.to, body, c.own)
			if string(body) != was {
				t.Fatalf("the client's body changed: %s", body)
			}
			dropped := !fastjson.TopGet(got, "temperature").Exists() && !fastjson.TopGet(got, "top_p").Exists()
			if dropped != c.drop {
				t.Errorf("sent %s, want sampling dropped %v", got, c.drop)
			}
		})
	}
}
