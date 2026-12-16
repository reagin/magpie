package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/platform/testenv"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

func TestKeepHeldAfterSettingsSave(t *testing.T) {
	sandboxHome(t)
	for _, tc := range []struct {
		body string
		want string
	}{
		{`{"keepHeldAfter":30}`, "30"},
		{`{"theme":"dark"}`, "30"},
		{`{"keepHeldAfter":-1}`, "-1"},
		{`{"keepHeldAfter":null}`, ""},
	} {
		if _, err := applySettings([]byte(tc.body)); err != nil {
			t.Fatalf("save %s: %v", tc.body, err)
		}
		saved, err := json.Marshal(settings.Load())
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(saved, &fields); err != nil {
			t.Fatal(err)
		}
		if got := string(fields["keepHeldAfter"]); got != tc.want {
			t.Errorf("save %s: stored %q, want %q", tc.body, got, tc.want)
		}
	}
}

func TestProviderSaveFailoverOptions(t *testing.T) {
	t.Setenv(testenv.Marker, sandboxHome(t))
	st := settings.Load()
	st.NoAccountDiscovery = true
	if err := settings.Save(st); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	providerRoutes(mux)
	save := func(body string, cap int, off bool) {
		t.Helper()
		r := httptest.NewRecorder()
		mux.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/api/provider/save", strings.NewReader(body)))
		if r.Code != http.StatusOK {
			t.Fatalf("save %s: %d %s", body, r.Code, r.Body.String())
		}
		p, err := provider.Find("test-relay")
		if err != nil {
			t.Fatal(err)
		}
		if p.LimitRestCap != cap || p.RetryInPlaceOff != off {
			t.Errorf("save %s: stored (%d, %v), want (%d, %v)", body, p.LimitRestCap, p.RetryInPlaceOff, cap, off)
		}
		var payload struct {
			Providers []struct {
				ID              string `json:"id"`
				LimitRestCap    int    `json:"limitRestCap"`
				RetryInPlaceOff bool   `json:"retryInPlaceOff"`
			} `json:"providers"`
		}
		if err := json.Unmarshal(r.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		for _, p := range payload.Providers {
			if p.ID == "test-relay" {
				if p.LimitRestCap != cap || p.RetryInPlaceOff != off {
					t.Errorf("save %s: API returned (%d, %v), want (%d, %v)", body, p.LimitRestCap, p.RetryInPlaceOff, cap, off)
				}
				return
			}
		}
		t.Errorf("save %s: response omitted the saved provider", body)
	}
	const input = `{"id":"test-relay","name":"Relay","chat":"http://127.0.0.1:1/v1","key":"test-key","models":["m"],"noBalanceProbe":true`
	save(input+`,"new":true,"limitRestCap":30,"retryInPlaceOff":true}`, 30, true)
	save(input+`}`, 30, true)
	save(input+`,"limitRestCap":0,"retryInPlaceOff":false}`, 0, false)
}

func TestRelaySocketModeSurvivesProviderEdits(t *testing.T) {
	t.Setenv(testenv.Marker, sandboxHome(t))
	mux := http.NewServeMux()
	providerRoutes(mux)
	const relay = `{"id":"test-relay","name":"Relay","responses":"https://relay.example/v1","key":"test-key","models":["m"],"noBalanceProbe":true`
	for _, step := range []struct{ fields, want string }{
		{`,"new":true,"baseAPI":"responses","socket":"auto"`, provider.SocketAuto},
		{``, provider.SocketAuto},
		{`,"socket":""`, ""},
	} {
		resp := httptest.NewRecorder()
		mux.ServeHTTP(resp, httptest.NewRequest(http.MethodPost, "/api/provider/save", strings.NewReader(relay+step.fields+`}`)))
		if resp.Code != http.StatusOK {
			t.Fatalf("save returned %d: %s", resp.Code, resp.Body.String())
		}
		p, err := provider.Find("test-relay")
		if err != nil {
			t.Fatal(err)
		}
		if p.Socket != step.want || p.SocketMode() != step.want {
			t.Fatalf("after %q: saved %q, effective %q; want %q", step.fields, p.Socket, p.SocketMode(), step.want)
		}
	}
}
