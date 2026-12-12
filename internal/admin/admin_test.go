package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/yetone/magpie/internal/settings"
)

var creds = Credentials{User: "admin", Password: "correct horse battery"}

func call(t *testing.T, h http.Handler, method, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "203.0.113.7:4321"
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func sessionCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName {
			return c
		}
	}
	t.Fatalf("no session cookie: %d %s", w.Code, w.Body)
	return nil
}

// The API answers a signed-in session alone; a sign-in gives one in an
// HttpOnly, SameSite=Strict cookie on the admin page's path, and signing
// out ends it.
func TestSignInAndOut(t *testing.T) {
	h := New(creds, http.NotFoundHandler(), fstest.MapFS{}).Handler()
	if w := call(t, h, "GET", Prefix+"api/session", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("not signed in: %d", w.Code)
	}
	if w := call(t, h, "POST", Prefix+"api/login", `{"user":"admin","password":"wrong password!"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("a wrong password: %d", w.Code)
	}
	w := call(t, h, "POST", Prefix+"api/login", `{"user":"admin","password":"correct horse battery"}`)
	c := sessionCookie(t, w)
	if w.Code != 200 || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != Prefix {
		t.Fatalf("signed in: %d %+v", w.Code, c)
	}
	if w := call(t, h, "GET", Prefix+"api/session", "", c); w.Code != 200 || !strings.Contains(w.Body.String(), `"admin"`) {
		t.Fatalf("session: %d %s", w.Code, w.Body)
	}
	if w := call(t, h, "POST", Prefix+"api/logout", "{}", c); w.Code != http.StatusNoContent {
		t.Fatalf("sign out: %d", w.Code)
	}
	if w := call(t, h, "GET", Prefix+"api/session", "", c); w.Code != http.StatusUnauthorized {
		t.Fatalf("after signing out: %d", w.Code)
	}
}

// A client that gets the password wrong maxFails times is refused, the
// right one too, until failWindow has passed.
func TestWrongSignInsLockTheClientOut(t *testing.T) {
	a := New(creds, http.NotFoundHandler(), fstest.MapFS{})
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return now }
	h := a.Handler()
	for range maxFails {
		call(t, h, "POST", Prefix+"api/login", `{"user":"admin","password":"guess guess guess"}`)
	}
	w := call(t, h, "POST", Prefix+"api/login", `{"user":"admin","password":"correct horse battery"}`)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("locked out: %d %v", w.Code, w.Header())
	}
	now = now.Add(failWindow)
	if w := call(t, h, "POST", Prefix+"api/login", `{"user":"admin","password":"correct horse battery"}`); w.Code != 200 {
		t.Fatalf("after the window: %d", w.Code)
	}
}

// A request that changes something carries a JSON body: a form another
// site posts is refused before anything reads it.
func TestFormPostsRefused(t *testing.T) {
	h := New(creds, http.NotFoundHandler(), fstest.MapFS{}).Handler()
	r := httptest.NewRequest("POST", Prefix+"api/login", strings.NewReader("user=admin&password=correct+horse+battery"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("form post: %d", w.Code)
	}
}

// A session ends sessionTTL after it began.
func TestSessionsEnd(t *testing.T) {
	a := New(creds, http.NotFoundHandler(), fstest.MapFS{})
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return now }
	h := a.Handler()
	c := sessionCookie(t, call(t, h, "POST", Prefix+"api/login", `{"user":"admin","password":"correct horse battery"}`))
	now = now.Add(sessionTTL)
	if w := call(t, h, "GET", Prefix+"api/session", "", c); w.Code != http.StatusUnauthorized {
		t.Fatalf("after its time: %d", w.Code)
	}
}

// The credentials are both needed, and the password long and not the
// user's name.
func TestCredentialsFromEnv(t *testing.T) {
	for _, c := range []struct{ user, password, says string }{
		{"", "", "are needed"},
		{"admin", "short", "shorter than"},
		{"administrator", "ADMINISTRATOR", "user's name"},
	} {
		t.Setenv(UserEnv, c.user)
		t.Setenv(PasswordEnv, c.password)
		if _, err := CredentialsFromEnv(); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%q/%q: %v", c.user, c.password, err)
		}
	}
	t.Setenv(UserEnv, " admin ")
	t.Setenv(PasswordEnv, "correct horse battery")
	if c, err := CredentialsFromEnv(); err != nil || c.User != "admin" {
		t.Fatalf("set: %+v %v", c, err)
	}
}

// The page's data is served behind the sign-in alone, under /api/ as the
// data handler routes it.
func TestDataBehindSignIn(t *testing.T) {
	data := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(r.Method + " " + r.URL.Path))
	})
	h := New(creds, data, fstest.MapFS{}).Handler()
	if w := call(t, h, "GET", Prefix+"api/settings", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("not signed in: %d %s", w.Code, w.Body)
	}
	c := sessionCookie(t, call(t, h, "POST", Prefix+"api/login", `{"user":"admin","password":"correct horse battery"}`))
	if w := call(t, h, "GET", Prefix+"api/settings", "", c); w.Code != 200 || w.Body.String() != "GET /api/settings" {
		t.Fatalf("signed in: %d %q", w.Code, w.Body)
	}
	if w := call(t, h, "POST", Prefix+"api/groups/save", `{}`, c); w.Body.String() != "POST /api/groups/save" {
		t.Fatalf("a change: %d %q", w.Code, w.Body)
	}
}

// The page is served to anyone: its files as they are, and index.html for
// a path the page routes itself.
func TestPageServed(t *testing.T) {
	page := fstest.MapFS{
		"index.html":       {Data: []byte("<!doctype html>page")},
		"assets/app-1.js":  {Data: []byte("js")},
		"icons/openai.svg": {Data: []byte("<svg/>")},
	}
	h := New(creds, http.NotFoundHandler(), page).Handler()
	for path, want := range map[string]string{
		Prefix:                      "<!doctype html>page",
		Prefix + "index.html":       "<!doctype html>page",
		Prefix + "providers/openai": "<!doctype html>page",
		Prefix + "assets/app-1.js":  "js",
		Prefix + "icons/openai.svg": "<svg/>",
	} {
		w := call(t, h, "GET", path, "")
		if w.Code != 200 || w.Body.String() != want {
			t.Errorf("%s: %d %q", path, w.Code, w.Body)
		}
	}
	if w := call(t, h, "GET", Prefix+"assets/app-1.js", ""); !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("assets kept: %q", w.Header().Get("Cache-Control"))
	}
	if w := call(t, h, "GET", Prefix, ""); w.Header().Get("Content-Security-Policy") != "frame-ancestors 'none'" {
		t.Errorf("framed: %q", w.Header().Get("Content-Security-Policy"))
	}
}

// The look is read before signing in, and the page's first paint is drawn
// in it: the theme on <html>, the accent's colours in its head.
func TestPageDrawnInTheLook(t *testing.T) {
	s := settings.Load()
	s.Theme, s.Accent = "dark", "#16a34a"
	if err := settings.Save(s); err != nil {
		t.Fatal(err)
	}
	page := fstest.MapFS{"index.html": {Data: []byte("<!doctype html><html lang=\"zh-CN\"><head><title>magpie</title></head><body></body></html>")}}
	h := New(creds, http.NotFoundHandler(), page).Handler()
	w := call(t, h, "GET", Prefix+"api/appearance", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"theme":"dark"`) || !strings.Contains(w.Body.String(), "--primary:") {
		t.Fatalf("the look, signed out: %d %s", w.Code, w.Body)
	}
	body := call(t, h, "GET", Prefix+"providers", "").Body.String()
	if !strings.Contains(body, `<html data-theme="dark" class="dark" lang="zh-CN">`) {
		t.Fatalf("the theme isn't on <html>: %s", body)
	}
	if !strings.Contains(body, `<style id="magpie-appearance">:root:not(.dark){--primary:`) || strings.Index(body, "magpie-appearance") > strings.Index(body, "</head>") {
		t.Fatalf("the accent isn't in the head: %s", body)
	}
}
