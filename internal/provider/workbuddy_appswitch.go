package provider

// Switching the WorkBuddy app's own sign-in (Kevendryr on X): magpie keeps
// a copy of each account the app has been signed in to, and puts one back
// when the user picks it, the way Only switch does for Claude Code and agy.
// It sends no request anywhere: nothing is renewed, checked or used by
// magpie. The app reads the swapped file itself, since it watches its auth
// folder.
//
// The copies are the app's own bytes, never decoded: a sealed field
// (credential protection on) is copied as the app sealed it, for the app on
// this computer to open. A file sealed whole, or with no account id, is
// neither copied nor written over.
//
// The swap takes the app's own lock and writes as the app does
// (credential-protection's writeCredentialFileAtomicallySync and
// FileAuthenticationStorage.store in WorkBuddy 5.5.6 and WorkBuddy AI
// 5.6.2): a mkdir lock at .<file>.workbuddy.lock, stale after 10s; a temp
// file renamed over the old one, with its mode kept; then the logout
// marker, <file>.logged-out, renamed away and removed, since the app reads
// no session while it is there.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/workbuddy"
)

// wbReadSession reads an auth file's bytes; ok is false for one sealed
// whole, not JSON, or with no account id.
func wbReadSession(b []byte) (workbuddy.Session, bool) {
	var s workbuddy.StoredSession
	if json.Unmarshal(b, &s) != nil || strings.TrimSpace(s.Account.UID) == "" {
		return workbuddy.Session{}, false
	}
	at := s.Auth.RefreshExpiresAt
	return workbuddy.Session{
		Uid:    s.Account.UID,
		User:   wbWho(workbuddy.PlainString(s.Account.Nickname), workbuddy.PlainString(s.Account.PhoneNumber), s.Account.UID),
		Lapsed: at > 0 && at < time.Now().UnixMilli(),
	}, true
}

// wbCapture keeps a copy of each sign-in newer than the one kept: the
// app's file and its backups. Under workbuddy.AppMu.
func wbCapture(w *workbuddy.Site) {
	forgot := workbuddy.Forgotten(w)
	for _, src := range append(workbuddy.Backups(w), workbuddy.AuthPath(w)) {
		fi, err := os.Stat(src)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
			continue
		}
		key := fmt.Sprint(fi.Size(), fi.ModTime().UnixNano())
		if workbuddy.AppSeen[src] == key {
			continue
		}
		b, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		workbuddy.AppSeen[src] = key
		s, ok := wbReadSession(b)
		if !ok {
			continue
		}
		if t, ok := forgot[s.Uid]; ok && !fi.ModTime().After(time.Unix(0, t)) {
			continue
		}
		workbuddy.Keep(w, s.Uid, b, fi.ModTime())
	}
}

// wbCurrentUID is the account the app is signed in to now, "" for none:
// no file, one it can't read, or signed out (its logout marker).
func wbCurrentUID(w *workbuddy.Site) string {
	p := workbuddy.AuthPath(w)
	if _, err := os.Stat(p + ".logged-out"); err == nil {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	s, _ := wbReadSession(b)
	return s.Uid
}

// AppSignIns is every sign-in of the agent's app magpie keeps, the one the
// app is signed in to marked: WorkBuddy's and WorkBuddy AI's, nil for any
// other agent. Reading it keeps a copy of a sign-in the app has now.
func AppSignIns(agent string) []workbuddy.AppSignIn {
	w := workbuddy.AppSite(agent)
	if w == nil {
		return nil
	}
	workbuddy.AppMu.Lock()
	defer workbuddy.AppMu.Unlock()
	return wbList(w)
}

// wbList is AppSignIns under workbuddy.AppMu.
func wbList(w *workbuddy.Site) []workbuddy.AppSignIn {
	wbCapture(w)
	es, err := os.ReadDir(workbuddy.AppDir(w))
	if err != nil {
		return nil
	}
	cur := wbCurrentUID(w)
	var out []workbuddy.AppSignIn
	for _, e := range es {
		if !strings.HasSuffix(e.Name(), ".info") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(workbuddy.AppDir(w), e.Name()))
		if err != nil {
			continue
		}
		if s, ok := wbReadSession(b); ok {
			out = append(out, workbuddy.AppSignIn{User: s.User, UID: s.Uid, Active: s.Uid == cur, Lapsed: s.Lapsed})
		}
	}
	// two of one name told apart by the end of their ids
	seen := map[string]int{}
	for _, s := range out {
		seen[strings.ToLower(s.User)]++
	}
	for i, s := range out {
		if seen[strings.ToLower(s.User)] > 1 && s.User != s.UID {
			out[i].User += " (…" + s.UID[max(0, len(s.UID)-4):] + ")"
		}
	}
	slices.SortStableFunc(out, func(a, b workbuddy.AppSignIn) int {
		return strings.Compare(strings.ToLower(a.User), strings.ToLower(b.User))
	})
	return out
}

// appSignIn finds a kept sign-in by its id or its name.
// Under workbuddy.AppMu.
func appSignIn(w *workbuddy.Site, who string) (workbuddy.AppSignIn, error) {
	ls := wbList(w)
	for _, l := range ls {
		if l.UID == who {
			return l, nil
		}
	}
	for _, l := range ls {
		if strings.EqualFold(l.User, who) {
			return l, nil
		}
	}
	return workbuddy.AppSignIn{}, fmt.Errorf("%s has no sign-in %q that magpie keeps", w.Name, who)
}

// SwitchAppSignIn signs the agent's app in to one of its sign-ins magpie
// keeps, by its id or name. The app's sign-in now is kept first, as it is
// at this moment.
func SwitchAppSignIn(agent, who string) error {
	w := workbuddy.AppSite(agent)
	if w == nil {
		return fmt.Errorf("magpie doesn't switch %s's sign-in", agent)
	}
	workbuddy.AppMu.Lock()
	defer workbuddy.AppMu.Unlock()
	l, err := appSignIn(w, who)
	if err != nil {
		return err
	}
	want, err := os.ReadFile(workbuddy.CopyPath(w, l.UID))
	if err != nil {
		return err
	}
	p := workbuddy.AuthPath(w)
	return workbuddy.WithLock(p, func() error {
		if b, err := os.ReadFile(p); err == nil {
			s, ok := wbReadSession(b)
			if !ok {
				// sealed whole, or not a session magpie knows: written
				// over, it would be lost
				return fmt.Errorf("%s keeps its sign-in in a form magpie can't read, so it is left as it is", w.Name)
			}
			if fi, err := os.Stat(p); err == nil {
				workbuddy.Keep(w, s.Uid, b, fi.ModTime())
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := workbuddy.WriteLikeApp(p, want); err != nil {
			return err
		}
		if err := workbuddy.RetireMarker(p); err != nil {
			return err
		}
		if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, want) {
			return fmt.Errorf("%s's sign-in changed while it was switched; try again", w.Name)
		}
		return nil
	})
}

// ForgetAppSignIn drops magpie's copy of one of the agent's app's sign-ins.
// The one the app is signed in to stays with the app.
func ForgetAppSignIn(agent, who string) error {
	w := workbuddy.AppSite(agent)
	if w == nil {
		return fmt.Errorf("magpie doesn't switch %s's sign-in", agent)
	}
	workbuddy.AppMu.Lock()
	defer workbuddy.AppMu.Unlock()
	l, err := appSignIn(w, who)
	if err != nil {
		return err
	}
	if l.Active {
		return fmt.Errorf("%s is signed in as %s now; sign out there, or switch to another first", w.Name, l.User)
	}
	p := workbuddy.CopyPath(w, l.UID)
	fi, err := os.Stat(p)
	if err != nil {
		return err
	}
	forgot := workbuddy.Forgotten(w)
	forgot[l.UID] = fi.ModTime().UnixNano()
	workbuddy.SaveForgotten(w, forgot)
	return os.Remove(p)
}
