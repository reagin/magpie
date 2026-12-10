package admin

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// The admin page signs in one user, whose name and password the
// container's environment holds: MAGPIE_ADMIN_USER and
// MAGPIE_ADMIN_PASSWORD, checked each time the server starts. A session is
// a random token in an HttpOnly cookie, kept in memory: a restart, which a
// new password takes, signs everyone out.

// UserEnv and PasswordEnv name the admin's credentials in the environment.
const (
	UserEnv     = "MAGPIE_ADMIN_USER"
	PasswordEnv = "MAGPIE_ADMIN_PASSWORD"
)

// minPassword is the shortest password the admin page takes.
const minPassword = 12

// Credentials are the admin's name and password.
type Credentials struct{ User, Password string }

// CredentialsFromEnv reads and checks the admin's credentials: both set,
// the password at least minPassword characters and not the user's name.
func CredentialsFromEnv() (Credentials, error) {
	c := Credentials{User: strings.TrimSpace(os.Getenv(UserEnv)), Password: os.Getenv(PasswordEnv)}
	switch {
	case c.User == "" || c.Password == "":
		return c, fmt.Errorf("%s and %s are needed: the admin page's sign-in", UserEnv, PasswordEnv)
	case len([]rune(c.Password)) < minPassword:
		return c, fmt.Errorf("%s is shorter than %d characters", PasswordEnv, minPassword)
	case strings.EqualFold(c.Password, c.User):
		return c, fmt.Errorf("%s is the user's name", PasswordEnv)
	}
	return c, nil
}

// matches compares name and password with c in constant time, both
// compared whatever the first says.
func (c Credentials) matches(name, password string) bool {
	u := sha256.Sum256([]byte(name))
	p := sha256.Sum256([]byte(password))
	wu := sha256.Sum256([]byte(c.User))
	wp := sha256.Sum256([]byte(c.Password))
	return subtle.ConstantTimeCompare(u[:], wu[:])&subtle.ConstantTimeCompare(p[:], wp[:]) == 1
}

// sessionTTL is how long a sign-in lasts.
const sessionTTL = 7 * 24 * time.Hour

// sessions are the signed-in tokens and when each ends.
type sessions struct {
	mu sync.Mutex
	m  map[string]time.Time
}

func (s *sessions) start(now time.Time) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	t := base64.RawURLEncoding.EncodeToString(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]time.Time{}
	}
	for k, end := range s.m {
		if !now.Before(end) {
			delete(s.m, k)
		}
	}
	s.m[t] = now.Add(sessionTTL)
	return t, nil
}

func (s *sessions) valid(token string, now time.Time) bool {
	if token == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	end, ok := s.m[token]
	if ok && !now.Before(end) {
		delete(s.m, token)
		return false
	}
	return ok
}

func (s *sessions) end(token string) {
	s.mu.Lock()
	delete(s.m, token)
	s.mu.Unlock()
}

// Sign-in tries are limited by who sends them: after maxFails wrong ones
// within failWindow, that client is refused until failWindow has passed
// since the first of them.
const (
	maxFails   = 5
	failWindow = 15 * time.Minute
)

// errLocked is a sign-in refused for too many wrong tries.
var errLocked = errors.New("too many wrong sign-ins: try again later")

type fails struct {
	n     int
	first time.Time
}

// limiter counts the wrong sign-ins by client.
type limiter struct {
	mu sync.Mutex
	m  map[string]fails
}

// locked is whether who may not try now, and for how long.
func (l *limiter) locked(who string, now time.Time) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, ok := l.m[who]
	if !ok || now.Sub(f.first) >= failWindow {
		return 0, false
	}
	if f.n < maxFails {
		return 0, false
	}
	return failWindow - now.Sub(f.first), true
}

func (l *limiter) failed(who string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string]fails{}
	}
	for k, f := range l.m {
		if now.Sub(f.first) >= failWindow {
			delete(l.m, k)
		}
	}
	f := l.m[who]
	if f.n == 0 {
		f.first = now
	}
	f.n++
	l.m[who] = f
}

func (l *limiter) passed(who string) {
	l.mu.Lock()
	delete(l.m, who)
	l.mu.Unlock()
}
