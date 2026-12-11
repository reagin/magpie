package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

// signinRoutes serve signing in to a subscription in the browser: start,
// poll, cancel, the callback, and an imported or pasted token.
func signinRoutes(mux *http.ServeMux) {
	// Adding a subscription: magpie opens the vendor's sign-in in the
	// browser and the window follows it until the account is in.
	mux.HandleFunc("POST /api/signin", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Agent, Site string // Site: ZCode's "zai" or "bigmodel"
			// Proxy is the one picked to sign in through, kept as the
			// account's (#1663); none picked, the one its requests go through
			Proxy *string
			User  string // the account signed in to again
			// LinkOnly keeps this sign-in to its link: the page is not opened
			// here, to be copied to a browser on another computer
			LinkOnly bool
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		st, err := provider.StartSignInWith(in.Agent, provider.SignInOptions{Site: in.Site, Proxy: in.Proxy, User: in.User})
		if err != nil {
			fail(rw, err)
			return
		}
		// one that installs a CLI first has no URL yet: the window opens it
		// once there is one
		writeJSON(rw, openSignIn(st))
	})
	mux.HandleFunc("GET /api/signin/{id}", func(rw http.ResponseWriter, r *http.Request) {
		st, ok := provider.SignInStatus(r.PathValue("id"))
		if !ok {
			http.NotFound(rw, r)
			return
		}
		writeJSON(rw, st)
	})
	mux.HandleFunc("POST /api/signin/{id}/cancel", func(rw http.ResponseWriter, r *http.Request) {
		provider.CancelSignIn(r.PathValue("id"))
		rw.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/signin/{id}/callback", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ URL string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := provider.SubmitSignInCallback(r.PathValue("id"), in.URL); err != nil {
			fail(rw, err)
			return
		}
		rw.WriteHeader(http.StatusNoContent)
	})
	// A Claude account from a setup-token (`claude setup-token`), which
	// Claude Code takes in CLAUDE_CODE_OAUTH_TOKEN: nothing is asked of
	// Anthropic, and the token is never echoed back.
	mux.HandleFunc("POST /api/signin/claude-token", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ Token string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		user, err := provider.AddClaudeSetupToken(in.Token)
		if err != nil {
			fail(rw, err)
			return
		}
		writeJSON(rw, map[string]string{"user": user})
	})
	// Accounts brought in from another tool's export (Antigravity's, from
	// Antigravity Cockpit, Antigravity Manager, CLIProxyAPI; ChatGPT's and
	// Claude's from CLIProxyAPI or the agents' own files), each file's
	// text as it is; each checked with the vendor before it is kept.
	mux.HandleFunc("POST /api/signin/import", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Agent string
			Files []string
			// ChatGPT accounts kept with the file's access token only,
			// never renewed (EastonXvii on X)
			AccessOnly bool
			// for an outside tool that signed an account in again
			// (xjdata on X): the proxy this import's requests go through,
			// kept nowhere, and the one account it may update
			Proxy  *string
			Target *provider.ImportTarget
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if (in.Proxy != nil || in.Target != nil) && in.Agent != "codex" && in.Agent != "claude" {
			fail(rw, fmt.Errorf("a proxy or target is taken for ChatGPT and Claude accounts only, not %s", in.Agent))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		imp := provider.ImportGoogleAccounts
		if in.Agent == "codex" || in.Agent == "claude" {
			// ChatGPT and Claude sign-ins: CLIProxyAPI's auth files, Codex
			// CLI's auth.json, Claude Code's .credentials.json
			imp = func(ctx context.Context, agent string, files []string) ([]provider.ImportedAccount, error) {
				return provider.ImportLoginsWith(ctx, agent, files, provider.ImportOptions{
					AccessOnly: in.AccessOnly && agent == "codex", Proxy: in.Proxy, Target: in.Target})
			}
		} else if in.Agent == "factory" {
			// Factory API keys (fk-…), as droid takes FACTORY_API_KEY (#506)
			imp = func(ctx context.Context, _ string, files []string) ([]provider.ImportedAccount, error) {
				return provider.ImportFactoryKeys(ctx, files)
			}
		} else if provider.PluginImportable(in.Agent) {
			// a plugin's subscription whose plugin reads such files itself
			// (auth.import): WorkBuddy's sign-in file (marchen_cc on X)
			imp = provider.ImportPluginFiles
		}
		// the address a sign-in's browser ended on, pasted here rather than
		// in the sign-in's Callback URL field, finishes that sign-in: it is
		// no account file, and never goes to the vendor as a token
		res, rest := provider.PastedSignIns(in.Files)
		if in.Target != nil {
			// a targeted import takes account files only
			res, rest = nil, in.Files
		}
		if len(rest) > 0 {
			more, err := imp(ctx, in.Agent, rest)
			if err != nil && len(res) == 0 {
				fail(rw, err)
				return
			}
			if err != nil {
				more = []provider.ImportedAccount{{Status: "failed", Error: err.Error()}}
			}
			res = append(res, more...)
		}
		writeJSON(rw, struct {
			Results   []provider.ImportedAccount `json:"results"`
			Providers providersJSON              `json:"providers"`
		}{res, providersState()})
	})
}
