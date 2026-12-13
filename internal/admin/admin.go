// Package admin is the admin page's server: its sign-in, the API the
// page reads and writes through, and the page itself. It is served on the
// gateway's port under Prefix (gateway.Server.Mount).
package admin

import (
	"encoding/json"
	"io/fs"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/settings"
)

// Prefix is where the admin page is served.
const Prefix = "/admin/"

// cookieName is the session's cookie, sent back on Prefix alone.
const cookieName = "magpie_admin"

// Admin serves the admin page for one user.
type Admin struct {
	creds    Credentials
	sessions sessions
	limiter  limiter
	now      func() time.Time
	mux      *http.ServeMux
}

// New is the admin page of the user creds names. data serves the page's
// data, under /api/ (admin/api's Handler): a signed-in request to
// Prefix+"api/..." reaches it as "/api/...". page is the built page
// (frontend.FS), served to anyone: it signs in through the API.
func New(creds Credentials, data http.Handler, page fs.FS) *Admin {
	a := &Admin{creds: creds, now: time.Now, mux: http.NewServeMux()}
	a.mux.HandleFunc("POST "+Prefix+"api/login", a.login)
	a.mux.HandleFunc("POST "+Prefix+"api/logout", a.logout)
	a.mux.HandleFunc("GET "+Prefix+"api/session", a.signedIn(a.session))
	// the signed-in user's picture (avatar.go)
	a.mux.HandleFunc("GET "+Prefix+"api/avatar", a.signedIn(a.avatar))
	a.mux.HandleFunc("POST "+Prefix+"api/avatar", a.signedIn(a.setAvatar))
	// the look, before signing in too: the sign-in page is drawn in it
	a.mux.HandleFunc("GET "+Prefix+"api/appearance", a.appearance)
	a.mux.Handle(Prefix+"api/", a.signedIn(http.StripPrefix(strings.TrimSuffix(Prefix, "/"), data).ServeHTTP))
	a.mux.Handle(Prefix, servePage(page, func() appearance { return appearanceOf(settings.Load()) }))
	return a
}

// Handler is the admin page's routes. A request that changes something
// carries a JSON body: a form another site's page posts can't, so the
// session cookie, SameSite=Strict besides, never acts for that page; and
// no other site may frame the page.
func (a *Admin) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		if strings.HasPrefix(r.URL.Path, Prefix+"api/") {
			h.Set("Cache-Control", "no-store")
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !jsonBody(r) {
			writeError(w, http.StatusUnsupportedMediaType, "send the request as application/json")
			return
		}
		a.mux.ServeHTTP(w, r)
	})
}

func jsonBody(r *http.Request) bool {
	t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && t == "application/json"
}

// signedIn serves next to a request of a signed-in session, and 401
// otherwise.
func (a *Admin) signedIn(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(cookieName)
		if err != nil || !a.sessions.valid(c.Value, a.now()) {
			writeError(w, http.StatusUnauthorized, "sign in first")
			return
		}
		next(w, r)
	}
}

func (a *Admin) login(w http.ResponseWriter, r *http.Request) {
	who := gateway.ClientAddr(r)
	now := a.now()
	if wait, locked := a.limiter.locked(who, now); locked {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, errLocked.Error())
		return
	}
	var in struct {
		User     string `json:"user"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "send the user and the password")
		return
	}
	if !a.creds.matches(strings.TrimSpace(in.User), in.Password) {
		a.limiter.failed(who, now)
		writeError(w, http.StatusUnauthorized, "wrong user or password")
		return
	}
	a.limiter.passed(who)
	token, err := a.sessions.start(now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: token, Path: Prefix,
		Expires: now.Add(sessionTTL), MaxAge: int(sessionTTL.Seconds()),
		HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, a.sessionJSON())
}

func (a *Admin) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		a.sessions.end(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: Prefix, MaxAge: -1, HttpOnly: true, Secure: secure(r), SameSite: http.SameSiteStrictMode})
	w.WriteHeader(http.StatusNoContent)
}

func (a *Admin) session(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.sessionJSON())
}

// secure is whether the page was reached over HTTPS, the gateway's own or
// a proxy's in front of it: the cookie then goes over HTTPS alone.
func secure(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
