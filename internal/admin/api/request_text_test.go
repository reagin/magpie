package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/gateway/gwmw"
	"github.com/yetone/magpie/internal/privacy/masking"
	"github.com/yetone/magpie/internal/privacy/maskrec"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// The gateway is shared: what the people sending requests through it said
// isn't its admin's to read unless the admin chose to. Request content is
// off by default: no route of the page gives a request's text, its reply,
// the request as masking sent it, the text around a masked value or the
// value itself, and a masking record keeps none of it. The calls are
// listed still. Turned on in Settings, it is shown, and kept on through a
// save that doesn't send it; turned off, what was kept goes.
func TestRequestContentHiddenUnlessShown(t *testing.T) {
	const key = "sk-proj-abcdEFGH1234ijklMNOP5678qrst"
	sandboxHome(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"the secret reply"}}],"usage":{"prompt_tokens":12,"completion_tokens":3}}`)
	}))
	defer up.Close()
	if err := provider.Save(provider.Provider{ID: "routed", Name: "Routed", Chat: up.URL, Key: "fixture"}); err != nil {
		t.Fatal(err)
	}
	if err := settings.Save(settings.Settings{Redact: true}); err != nil {
		t.Fatal(err)
	}
	defer gwmw.Mask(masking.Masker{})()
	maskrec.Clear()
	t.Cleanup(func() { maskrec.Clear() })
	s := gateway.New()
	prev := served.Load()
	t.Cleanup(func() { served.Store(prev) })
	page := Handler(s)

	ask := func(said string) int64 {
		t.Helper()
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"routed/m","messages":[{"role":"user","content":"`+said+` my key is `+key+`"}]}`)))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "the secret reply") {
			t.Fatalf("gateway: %d %.300s", w.Code, w.Body)
		}
		rs := s.Trace(context.Background(), 0, 0).Routes
		return rs[len(rs)-1].ID
	}
	do := func(method, path, body string) (int, string) {
		t.Helper()
		w := httptest.NewRecorder()
		page.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w.Code, w.Body.String()
	}
	// what the page says of route's request, all of it: the call, the
	// context's text and reply, and the masking records with their values
	// and the request as sent
	said := func(route int64) string {
		t.Helper()
		var all strings.Builder
		id := strconv.FormatInt(route, 10)
		for _, path := range []string{"/api/gateway/call?route=" + id, "/api/context/text?id=" + id + "&kind=chat&item=0", "/api/context/reply?id=" + id, "/api/masking/records?limit=50"} {
			_, b := do("GET", path, "")
			all.WriteString(b)
		}
		rs, _ := maskrec.List(0, 50, maskrec.Filter{})
		for _, r := range rs {
			k := strconv.FormatInt(r.Key, 10)
			for _, path := range []string{"/api/masking/record?key=" + k, "/api/masking/sent?key=" + k} {
				_, b := do("GET", path, "")
				all.WriteString(b)
			}
			for _, v := range r.Values {
				_, b := do("GET", "/api/masking/value?p="+url.QueryEscape(v.Placeholder), "")
				all.WriteString(b)
				_, b = do("POST", "/api/masking/values", `{"ps":["`+v.Placeholder+`"]}`)
				all.WriteString(b)
			}
		}
		_, b := do("GET", "/api/masking/records?limit=50&q=abcdEFGH", "")
		all.WriteString(b)
		return all.String()
	}
	shows := func(what string, route int64, want bool) {
		t.Helper()
		got := said(route)
		for _, s := range []string{"secret question", "the secret reply", key} {
			if strings.Contains(got, s) != want {
				t.Errorf("%s: says %q %v, want %v:\n%.2000s", what, s, !want, want, got)
			}
		}
	}

	// by default: none of it, while the call is listed still
	first := ask("the first secret question")
	if rs, _ := maskrec.List(0, 50, maskrec.Filter{}); len(rs) != 1 {
		t.Fatalf("%d masking records, want the request's", len(rs))
	} else if sent, ok := maskrec.SentOf(rs[0].Key); rs[0].Route != first || ok || sent != "" || len(rs[0].Snips) != 0 {
		t.Fatalf("the masking record keeps the text: %+v %q", rs[0], sent)
	}
	shows("by default", first, false)
	var calls []gateway.Call
	for _, c := range s.Recent() {
		if c.Route == first {
			calls = append(calls, c)
		}
	}
	if len(calls) != 1 || calls[0].Model == "" || calls[0].Status != 200 || calls[0].RequestBody != "" || calls[0].ResponseBody != "" {
		t.Fatalf("the call, without its bodies: %+v", calls)
	}
	if code, b := do("POST", "/api/masking/allow", `{"p":"{{API_KEY_00000000}}"}`); code != http.StatusNotFound {
		t.Fatalf("Never mask by placeholder: %d %s", code, b)
	}

	// the admin turns it on: shown from then on, and kept on through a
	// save that doesn't send it
	if code, b := do("POST", "/api/settings", `{"showRequestText":true}`); code != http.StatusOK {
		t.Fatalf("turn on: %d %s", code, b)
	}
	if code, b := do("POST", "/api/settings", `{"theme":"dark"}`); code != http.StatusOK {
		t.Fatalf("save: %d %s", code, b)
	}
	shown := ask("the second secret question")
	shows("turned on", shown, true)

	// Turning it off and back on without an intervening read must still
	// let go of the bodies, including the copy kept for masking records.
	for _, body := range []string{`{"showRequestText":false}`, `{"showRequestText":true}`} {
		if code, b := do("POST", "/api/settings", body); code != http.StatusOK {
			t.Fatalf("save %s: %d %s", body, code, b)
		}
	}
	if got := said(shown); strings.Contains(got, "the second secret question") || strings.Contains(got, "the secret reply") {
		t.Error("turning request content back on restored previously retained text")
	}
	shown = ask("another secret question")
	shows("turned back on", shown, true)

	// and off again: what was kept goes
	if code, b := do("POST", "/api/settings", `{"showRequestText":false}`); code != http.StatusOK {
		t.Fatalf("turn off: %d %s", code, b)
	}
	shows("turned off, kept before", shown, false)
	shows("turned off", ask("the third secret question"), false)
}
