package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/opencode"
)

// vendorSigninRoutes serve the sign-ins of vendors with flows of their
// own: StepFun's and Qianfan's sessions, Mistral's, Qianwen's and
// OpenCode's.
func vendorSigninRoutes(mux *http.ServeMux) {
	// StepFun's Step Plan windows: the session the user copied from their
	// browser with magpie's bookmarklet, the provider's own (two on one
	// site can be two accounts, #2384), on the provider's platform
	stepfunOf := func(rw http.ResponseWriter, r *http.Request) (string, string, bool) {
		p, err := provider.Find(r.PathValue("id"))
		if err != nil || provider.StepFunSite(*p) == "" {
			http.NotFound(rw, r)
			return "", "", false
		}
		return p.ID, provider.StepFunSite(*p), true
	}
	mux.HandleFunc("POST /api/stepfun/{id}/session", func(rw http.ResponseWriter, r *http.Request) {
		id, site, ok := stepfunOf(rw, r)
		if !ok {
			return
		}
		var in struct{ Text string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		if err := provider.SaveStepFunPaste(ctx, id, site, in.Text); err != nil {
			fail(rw, err)
			return
		}
		writeProvidersJSON(rw, providersState())
	})
	mux.HandleFunc("POST /api/stepfun/{id}/signout", func(rw http.ResponseWriter, r *http.Request) {
		id, _, ok := stepfunOf(rw, r)
		if !ok {
			return
		}
		if err := provider.SignOutStepFun(id); err != nil {
			fail(rw, err)
			return
		}
		writeProvidersJSON(rw, providersState())
	})
	// Baidu Qianfan's Token Plan Personal: the console session the user
	// copied from their browser, the provider's own
	qianfanOf := func(rw http.ResponseWriter, r *http.Request) (*provider.Provider, bool) {
		p, err := provider.Find(r.PathValue("id"))
		if err != nil || !provider.QianfanPlan(*p) {
			http.NotFound(rw, r)
			return nil, false
		}
		return p, true
	}
	mux.HandleFunc("POST /api/qianfan/{id}/session", func(rw http.ResponseWriter, r *http.Request) {
		p, ok := qianfanOf(rw, r)
		if !ok {
			return
		}
		var in struct{ Text string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		if err := provider.SaveQianfanPaste(p.Via(ctx), p.ID, in.Text); err != nil {
			fail(rw, err)
			return
		}
		writeProvidersJSON(rw, providersState())
	})
	mux.HandleFunc("POST /api/qianfan/{id}/signout", func(rw http.ResponseWriter, r *http.Request) {
		p, ok := qianfanOf(rw, r)
		if !ok {
			return
		}
		if err := provider.SignOutQianfan(p.ID); err != nil {
			fail(rw, err)
			return
		}
		writeProvidersJSON(rw, providersState())
	})
	// a Mistral Vibe plan's key: a sign-in to Mistral in the user's
	// browser, as Vibe's own, traded for the key the editor then saves
	mux.HandleFunc("POST /api/mistral/signin", func(rw http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		id, u, err := provider.StartMistralSignIn(ctx)
		if err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		}{id, u})
	})
	mux.HandleFunc("GET /api/mistral/signin/{id}", func(rw http.ResponseWriter, r *http.Request) {
		state, why, key := provider.MistralSignInState(r.PathValue("id"))
		writeJSON(rw, struct {
			State string `json:"state"`
			Error string `json:"error,omitempty"`
			Key   string `json:"key,omitempty"`
		}{state, why, key})
	})
	mux.HandleFunc("POST /api/mistral/signin/{id}/cancel", func(rw http.ResponseWriter, r *http.Request) {
		provider.CancelMistralSignIn(r.PathValue("id"))
		rw.WriteHeader(http.StatusNoContent)
	})
	// the Qwen AI platform's Token Plan windows: a sign-in to the
	// platform, approved in the user's browser, the provider's own
	qianwenOf := func(rw http.ResponseWriter, r *http.Request) (string, bool) {
		p, err := provider.Find(r.PathValue("id"))
		if err != nil || !provider.QianwenPlan(*p) {
			http.NotFound(rw, r)
			return "", false
		}
		return p.ID, true
	}
	mux.HandleFunc("POST /api/qianwen/{id}/signin", func(rw http.ResponseWriter, r *http.Request) {
		id, ok := qianwenOf(rw, r)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		u, err := provider.StartQianwenSignIn(ctx, id)
		if err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, struct {
			URL string `json:"url"`
		}{u})
	})
	mux.HandleFunc("GET /api/qianwen/{id}/signin", func(rw http.ResponseWriter, r *http.Request) {
		id, ok := qianwenOf(rw, r)
		if !ok {
			return
		}
		state, why := provider.QianwenSignInState(id)
		writeJSON(rw, struct {
			State string `json:"state"`
			Error string `json:"error,omitempty"`
		}{state, why})
	})
	mux.HandleFunc("POST /api/qianwen/{id}/signin/cancel", func(rw http.ResponseWriter, r *http.Request) {
		id, ok := qianwenOf(rw, r)
		if !ok {
			return
		}
		provider.CancelQianwenSignIn(id)
		rw.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/qianwen/{id}/signout", func(rw http.ResponseWriter, r *http.Request) {
		id, ok := qianwenOf(rw, r)
		if !ok {
			return
		}
		if err := provider.SignOutQianwen(id); err != nil {
			fail(rw, err)
			return
		}
		writeProvidersJSON(rw, providersState())
	})
	// the OpenCode account whose token signs Zen's free models, signed
	// in to with OpenCode's own device sign-in (opencode_account.go)
	mux.HandleFunc("POST /api/opencode/signin", func(rw http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		u, code, err := provider.StartOpenCodeSignIn(ctx)
		if err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, struct {
			URL  string `json:"url"`
			Code string `json:"code"`
		}{u, code})
	})
	mux.HandleFunc("GET /api/opencode/signin", func(rw http.ResponseWriter, r *http.Request) {
		state, why := opencode.OpenCodeSignInState()
		writeJSON(rw, struct {
			State string `json:"state"`
			Error string `json:"error,omitempty"`
		}{state, why})
	})
	mux.HandleFunc("POST /api/opencode/signin/cancel", func(rw http.ResponseWriter, r *http.Request) {
		opencode.CancelOpenCodeSignIn()
		rw.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/opencode/signout", func(rw http.ResponseWriter, r *http.Request) {
		if err := provider.SignOutOpenCodeAccount(); err != nil {
			fail(rw, err)
			return
		}
		writeProvidersJSON(rw, providersState())
	})
}
