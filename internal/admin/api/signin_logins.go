package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/gateway/backend/claude"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/provider/antigravity"
	"github.com/yetone/magpie/internal/provider/codex"
	"github.com/yetone/magpie/internal/usage"
)

// loginRoutes serve the agents' sign-ins magpie remembers: their usage,
// switching and forgetting them, Claude Code's mode and the Codex
// daemon.
func loginRoutes(mux *http.ServeMux) {
	// How much of its allowance each of an agent's accounts has used.
	mux.HandleFunc("GET /api/login/usage", func(rw http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		// and each account's daily check-in, for its row's Check in now,
		// and when each window began, for the time gone by on its meter
		// (fysly on X)
		agent := r.URL.Query().Get("agent")
		// each named as the user named its account, as the Usage page does
		writeJSON(rw, provider.NamedBy(provider.LoginCheckins(agent, provider.WithWindowStartsOf(provider.WithCapped(provider.LoginUsageShown(ctx, agent)), usage.Clock()))))
	})
	// Switching the account an agent is signed in to, among those magpie
	// remembers, and forgetting one.
	mux.HandleFunc("POST /api/login/{action}", func(rw http.ResponseWriter, r *http.Request) {
		if r.PathValue("action") == "forget-many" {
			forgetSelectedLogins(rw, r)
			return
		}
		var in struct {
			Agent, User string
			// Hours is how long an account turned off stays off, 0 for
			// until it is turned on again (infiniter on Discord)
			Hours float64
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		var change func() error
		// a pick of agy's account that what runs held back
		var agyPick *antigravity.Pick
		// what became of a forgotten account's sign-in at its vendor
		var signedOut *provider.Revocation
		switch r.PathValue("action") {
		case "switch":
			change = func() error {
				pick, err := provider.SwitchLoginHow(in.Agent, in.User)
				agyPick = pick
				if err == nil && (pick == nil || !pick.Waiting) {
					provider.NoteReordered(in.Agent)
				}
				return err
			}
		case "forget":
			change = func() error {
				r, err := provider.SignOutLogin(in.Agent, in.User)
				if r.State != "" {
					signedOut = &r
				}
				return err
			}
		case "on", "off":
			change = func() error {
				if r.PathValue("action") == "off" && in.Hours > 0 {
					return provider.SetLoginOffFor(in.Agent, in.User, time.Now().Add(time.Duration(in.Hours*float64(time.Hour))))
				}
				return provider.SetLoginOn(in.Agent, in.User, r.PathValue("action") == "on")
			}
		case "access-only", "renewed":
			// kept access token only, never renewed (EastonXvii on X), or
			// renewed by magpie again
			change = func() error {
				return provider.SetLoginAccessOnly(in.Agent, in.User, r.PathValue("action") == "access-only")
			}
		default:
			http.NotFound(rw, r)
			return
		}
		// the last account signed out or off takes the sign-in's models
		// away: the agents on them are moved to others
		moved, err := reseat(change)
		if err != nil {
			fail(rw, err)
			return
		}
		// an agent on its own models goes through magpie while more of
		// its accounts are on, and straight to its vendor again once not
		st := providersState()
		st.Moved = moved
		st.AgyPick, st.SignedOut = agyPick, signedOut
		writeJSON(rw, st)
		// this answer's alone
		st.AgyPick, st.SignedOut = nil, nil
		keepProviders(st) // as a provider action's: the panel's switch draws it
	})
	// whether a Claude subscription's runs are Claude Code's interactive
	// mode or -p, and why -p, for the Claude Code provider page; read when
	// the page opens, not in /api/providers' polls
	mux.HandleFunc("GET /api/claude/mode", func(rw http.ResponseWriter, r *http.Request) {
		writeJSON(rw, claude.ModeNow())
	})
	// Codex's background app-server, left on the account before a switch
	// or on the model list before a change (the Agents row's Restart):
	// restarting it (Codex 0.162's sessions on it reconnect, after a turn
	// running, for up to a minute; an older Codex's end), or letting it be.
	mux.HandleFunc("POST /api/codex/daemon/{action}", func(rw http.ResponseWriter, r *http.Request) {
		switch r.PathValue("action") {
		case "restart":
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
			defer cancel()
			if err := provider.RestartCodexDaemon(ctx); err != nil {
				fail(rw, err)
				return
			}
		case "dismiss":
			codex.DismissDaemon()
		default:
			http.NotFound(rw, r)
			return
		}
		writeProvidersJSON(rw, providersState())
	})
}
