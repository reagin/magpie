package workbuddy

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/steady"
	"github.com/yetone/magpie/internal/settings"
)

// AppSignIn is one account an app has been signed in to, which magpie can
// sign it in to again.
type AppSignIn struct {
	User   string `json:"user"`
	UID    string `json:"uid"`
	Active bool   `json:"active,omitempty"`
	// Lapsed is a sign-in whose renewal has run out: the app asks to sign
	// in again after a switch to it
	Lapsed bool `json:"lapsed,omitempty"`
}

var (
	AppMu sync.Mutex
	// AppSeen is each auth file read already, by path, size and time,
	// so a read of the list copies nothing that hasn't changed
	AppSeen = map[string]string{}
	// LockWait is how long a switch waits for the app's lock, as long
	// as the app itself waits for it
	LockWait  = 2 * time.Second
	LockStale = 10 * time.Second
)

// AppSite is the WorkBuddy build an agent id is, nil for neither.
func AppSite(agent string) *Site {
	switch agent {
	case "workbuddy":
		return CN
	case "workbuddy-ai":
		return AI
	}
	return nil
}

// AppDir is where magpie keeps its copies of a build's sign-ins.
func AppDir(w *Site) string {
	return filepath.Join(settings.Dir(), "app-signins", w.AuthID)
}

func CopyPath(w *Site, uid string) string {
	h := sha256.Sum256([]byte(uid))
	return filepath.Join(AppDir(w), hex.EncodeToString(h[:8])+".info")
}

// forgottenPath holds the accounts the user forgot, each with the time
// of the newest copy it had then: an older backup of it is not taken again.
func forgottenPath(w *Site) string { return filepath.Join(AppDir(w), "forgotten.json") }

// Session is what magpie reads of a session file: its account id, the
// names when they are plain, and when its renewal runs out.
type Session struct {
	Uid, User string
	Lapsed    bool
}

// Backups are the app's sign-ins it put aside when signed out
// (<authID>.<time>.<pid>.<uuid>.info), the newest of each account last
// signed in to.
func Backups(w *Site) []string {
	dir := filepath.Dir(AuthPath(w))
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range es {
		n := e.Name()
		if e.Type().IsRegular() && strings.HasPrefix(n, w.AuthID+".") && strings.HasSuffix(n, ".info") && n != w.AuthID+".info" {
			out = append(out, filepath.Join(dir, n))
		}
	}
	return out
}

// Keep writes b as uid's copy when it is newer than the one kept, with
// the time it was written by the app.
func Keep(w *Site, uid string, b []byte, at time.Time) {
	p := CopyPath(w, uid)
	if fi, err := os.Stat(p); err == nil && !at.After(fi.ModTime()) {
		return
	}
	if old, err := os.ReadFile(p); err == nil && bytes.Equal(old, b) {
		_ = os.Chtimes(p, at, at)
		return
	}
	if os.MkdirAll(filepath.Dir(p), 0o700) != nil || steady.WriteFile(p, b, 0o600) != nil {
		return
	}
	_ = os.Chtimes(p, at, at)
	if forgot := Forgotten(w); forgot[uid] != 0 {
		delete(forgot, uid)
		SaveForgotten(w, forgot)
	}
}

func Forgotten(w *Site) map[string]int64 {
	m := map[string]int64{}
	if b, err := os.ReadFile(forgottenPath(w)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func SaveForgotten(w *Site, m map[string]int64) {
	b, _ := json.Marshal(m)
	_ = os.MkdirAll(AppDir(w), 0o700)
	_ = steady.WriteFile(forgottenPath(w), b, 0o600)
}

// WithLock runs f under the app's lock on p: proper-lockfile's folder,
// .<name>.workbuddy.lock beside it, taken over once it is stale.
func WithLock(p string, f func() error) error {
	lock := filepath.Join(filepath.Dir(p), "."+filepath.Base(p)+".workbuddy.lock")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	deadline := time.Now().Add(LockWait)
	for {
		err := os.Mkdir(lock, 0o777)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		if fi, serr := os.Stat(lock); serr == nil && time.Since(fi.ModTime()) > LockStale {
			_ = os.Remove(lock)
			continue
		}
		if time.Now().After(deadline) {
			return errors.New("WorkBuddy is writing its sign-in now; try again in a moment")
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer os.Remove(lock)
	return f()
}

func wbUnique() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return strconv.Itoa(os.Getpid()) + "." + hex.EncodeToString(b)
}

// WriteLikeApp writes b to p as the app does: a temp file beside it, in
// p's mode (0600 when new), on the disk before it is renamed over p. The
// mode is set after the create, which the umask would narrow (#9390: a
// 0644 file left 0600 under umask 077), as steady.WriteFile sets its.
func WriteLikeApp(p string, b []byte) error {
	mode := os.FileMode(0o600)
	if fi, err := os.Stat(p); err == nil {
		mode = fi.Mode().Perm()
	}
	tmp := filepath.Join(filepath.Dir(p), "."+filepath.Base(p)+"."+wbUnique()+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, p)
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if d, err := os.Open(filepath.Dir(p)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

// RetireMarker takes away the app's logout marker as the app does when
// it signs in: renamed aside, then removed.
func RetireMarker(p string) error {
	m := p + ".logged-out"
	aside := m + ".retired." + wbUnique()
	if err := os.Rename(m, aside); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	_ = os.Remove(aside)
	return nil
}
