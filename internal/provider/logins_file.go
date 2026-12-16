package provider

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/edit"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/platform/lastgood"
	"github.com/yetone/magpie/internal/platform/steady"
	"github.com/yetone/magpie/internal/settings"
)

func loginsPath() string { return appdir.Join(filepath.Dir(Path()), "logins.json") }

// lastLogins is the accounts last read from logins.json: a read that fails
// (a file half there, one magpie can't open for a moment) is them, not no
// accounts, which the next change of an account would write back over
// every account. loginsKnown is whether there are any such, read or
// written by this magpie.
var (
	lastLoginsMu sync.Mutex
	lastLogins   []savedLogin
	loginsKnown  bool
)

// parseLogins is logins.json's accounts.
func parseLogins(b []byte) ([]savedLogin, error) {
	var out []savedLogin
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	// DimAgent's accounts: magpie no longer signs in to it (DimAgent
	// doesn't allow its subscription used outside its client), so one
	// signed in before is left out, and gone from the file at its next write
	out = slices.DeleteFunc(out, func(l savedLogin) bool { return l.Agent == "dimagent" })
	for i := range out {
		// a Max 20x saved before it was named Ultra, and a Pro account
		// saved before its tier said it was upgraded (claudePlanShown),
		// or before its profile said it is Ultra now (claudeUltraSince)
		if out[i].Agent == "claude" && (out[i].Plan == "max" || out[i].Plan == "pro") {
			if c, ok := parseClaudeCredentials(out[i].Auth); ok {
				var acct map[string]any
				_ = json.Unmarshal(out[i].Profile, &acct)
				tier := c.OAuth.RateLimitTier
				if profileTier := claudeProfileTier(acct, out[i].User); profileTier != "" {
					tier = profileTier
				}
				out[i].Plan = claudePlanShown(out[i].Plan, tier, claudeShownPlan(acct))
				if claudeUltraSince(out[i].Plan, acct) && claudeProfileIs(acct, out[i].User) {
					out[i].Plan = "ultra"
				}
			}
		}
	}
	return nameAlike(dedupeLogins(out)), nil
}

// validLogins is logins.json's contents read as accounts: valid JSON can
// still have field types they don't take.
func validLogins(b []byte) bool {
	var ls []savedLogin
	return json.Unmarshal(b, &ls) == nil
}

func readLogins() []savedLogin {
	loginsCopied.Add(1)
	return slices.Clone(sharedLogins()) // callers change theirs
}

// loginsCopied counts readLogins' copies, for a test.
var loginsCopied atomic.Int64

// sharedLogins is readLogins without the caller's own copy: the accounts
// as kept, read only. A page's state lists a dozen agents' accounts, and
// a copy of the whole list for each was 61 MB of what twenty window polls
// allocated.
func sharedLogins() []savedLogin {
	if settings.AccountDiscoveryOff() {
		return nil
	}
	// an account whose timed stop is over is on again for every reader
	// at once, before the next write keeps it so (KeepTimedOffWoken)
	ls, _ := wakeDue(rawLogins(), offClock())
	return slices.Clip(ls) // an append makes the caller's own
}

// rawLogins is sharedLogins as the file has it, an account whose timed
// stop is over still off.
func rawLogins() []savedLogin {
	// parsed once until the file changes: a state of the page asks for it
	// dozens of times (every agent's drift and models), and with the
	// accounts' credentials in it the file is large — a Save of a profile
	// waited seconds on it
	ls, err := filememo.Read("logins", loginsPath(), parseLogins)
	lastLoginsMu.Lock()
	defer lastLoginsMu.Unlock()
	switch {
	case err == nil:
		lastLogins, loginsKnown = ls, true
	case errors.Is(err, fs.ErrNotExist):
		lastLogins, loginsKnown = nil, true
	case loginsKnown:
		log.Printf("logins.json: %v; the accounts read before are kept", err)
		ls = lastLogins
	default:
		// magpie just started on a file that doesn't read (all zero after
		// a crash, #1505): the accounts are its last good generation's
		ls = nil
		if b, ferr := lastgood.Fallback(loginsPath(), unreadBytes(loginsPath()), validLogins); ferr == nil {
			ls, _ = parseLogins(b)
			lastLogins, loginsKnown = ls, true
		} else {
			log.Printf("logins.json: %v; %v", err, ferr)
		}
	}
	return slices.Clip(ls) // an append makes the caller's own
}

// unreadBytes are a file's bytes, nil when it can't be read: for the log
// to say what was wrong with it.
func unreadBytes(path string) []byte {
	b, _ := os.ReadFile(path)
	return b
}

func writeLogins(ls []savedLogin) error { return writeLoginsTold(ls, true) }

// writeLoginsTold writes the accounts, and with tell has every catalog
// built anew (Changed). Without it the write moved only when accounts
// were last seen, which nothing built from the accounts reads: told, an
// idle magpie built every catalog again each seenEvery, ~42 MB for dsh's
// round alone. A reader still finds the file's new time and size.
func writeLoginsTold(ls []savedLogin, tell bool) error {
	if settings.AccountDiscoveryOff() {
		return errAccountDiscoveryOff
	}
	// every account gets its stable id before it is written (#905): the
	// one it has, or the stand-in made of its name, there to stay
	for i := range ls {
		ls[i].ID = loginID(ls[i])
	}
	sortLogins(ls)
	// a Copilot account renamed on read is written under its new name
	// once its settings have moved to it; until they can, under its old
	disk := renameSettled(ls)
	b, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return err
	}
	if tell {
		defer Changed() // an account added, switched or gone: All builds anew
	}
	beforeLoginsWrite()
	b = append(b, '\n')
	if fileHolds(loginsPath(), b, 0o600) {
		// the bytes are on the disk already (#6289): no new generation, no
		// new mtime, and what filememo parsed stays
		lastLoginsMu.Lock()
		lastLogins, loginsKnown = slices.Clone(ls), true
		lastLoginsMu.Unlock()
		return nil
	}
	// the file there now is kept first: as its last good generation, or
	// copied aside when it doesn't read, never written over unkept
	if err := lastgood.Keep(loginsPath(), validLogins, 0o600); err != nil {
		return err
	}
	write := writePrivate
	if !tell {
		write = writePrivateQuiet
	}
	if err := write(loginsPath(), b); err != nil {
		return err
	}
	lastLoginsMu.Lock()
	lastLogins, loginsKnown = slices.Clone(ls), true
	lastLoginsMu.Unlock()
	return nil
}

// beforeLoginsWrite is called as logins.json is about to be written: for a
// test to have another magpie write it then.
var beforeLoginsWrite = func() {}

// sortLogins puts accounts in the order logins.json keeps them: by agent,
// then the order the user gave, then by name.
func sortLogins(ls []savedLogin) {
	sort.SliceStable(ls, func(i, j int) bool {
		if ls[i].Agent != ls[j].Agent {
			return ls[i].Agent < ls[j].Agent
		}
		if ls[i].Order != ls[j].Order {
			if ls[i].Order == 0 {
				return false
			}
			if ls[j].Order == 0 {
				return true
			}
			return ls[i].Order < ls[j].Order
		}
		return strings.ToLower(ls[i].User) < strings.ToLower(ls[j].User)
	})
}

// writePrivate replaces a file readable by the user alone, atomically, so
// an agent reading it at that moment sees either version, never half; the
// new one is on the disk before it is renamed over the old (#1505).
func writePrivate(path string, b []byte) error {
	if fileHolds(path, b, 0o600) { // the file has these bytes (#6289): nothing moves
		return nil
	}
	defer filememo.Forget() // read again, where a request holds it
	return writePrivateQuiet(path, b)
}

// writePrivateQuiet is writePrivate with nothing read forgotten: a
// request holding the file reads the old bytes for up to a second.
func writePrivateQuiet(path string, b []byte) error {
	if fileHolds(path, b, 0o600) {
		return nil
	}
	path, err := edit.Target(path) // a symlink stays, its target written
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return steady.WriteFile(path, b, 0o600)
}

// fileHolds reports whether path is a file of exactly b, with the mode
// the write would give it. A read that fails is "no": it is written.
// writeChanged is steady.WriteFile for a file that is left alone, mtime
// and all, when it already holds b (#6289).
func writeChanged(path string, b []byte, perm os.FileMode) error {
	if fileHolds(path, b, perm) {
		return nil
	}
	return steady.WriteFile(path, b, perm)
}

func fileHolds(path string, b []byte, perm os.FileMode) bool {
	path, err := edit.Target(path)
	if err != nil {
		return false
	}
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != int64(len(b)) {
		return false
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != perm {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	// compared a piece at a time: reading the whole file to compare it
	// made a copy of it on every write that found nothing to write, the
	// quota history's ~500 KB once a minute, 1.5 GB of a live magpie's
	// 111 GB in 10 hours
	buf := pieceBuf.Get().(*[32 << 10]byte)
	defer pieceBuf.Put(buf)
	for rest := b; ; {
		n, err := f.Read(buf[:])
		if n > len(rest) || !bytes.Equal(buf[:n], rest[:n]) {
			return false
		}
		rest = rest[n:]
		switch {
		case err == io.EOF:
			return len(rest) == 0
		case err != nil:
			return false
		}
	}
}

// pieceBuf is a file read a piece at a time.
var pieceBuf = sync.Pool{New: func() any { return new([32 << 10]byte) }}

func upsertLogin(ls []savedLogin, l savedLogin) []savedLogin {
	l.User = codexName(ls, l)
	if claudeSignInOfAnother(ls, l) {
		return ls
	}
	for i := range ls {
		if sameLogin(ls[i], l) {
			// a refused Claude credential stays refused while it is the
			// one the account has
			if l.Agent == "claude" && l.Lapsed == "" && ls[i].Refused != "" && ls[i].Refused == claudeLoginVersion(l) {
				l.Lapsed, l.Refused = ls[i].Lapsed, ls[i].Refused
			}
			// so does a revoked sign-in's mark (signin_revoked.go), while
			// the credential is the same: a sign-in anew or a refresh
			// clears it, as does a request it serves
			if l.Lapsed == "" && strings.HasPrefix(ls[i].Refused, revokedPrefix) && sameAuth(l.Auth, ls[i].Auth) && l.Home == ls[i].Home {
				l.Lapsed, l.Refused = ls[i].Lapsed, ls[i].Refused
			}
			l.On = l.On || ls[i].On
			l.Paused = l.Paused || ls[i].Paused
			// and so does a stop for a while (login_off_until.go)
			l.OffUntil = cmp.Or(l.OffUntil, ls[i].OffUntil)
			l.Order = ls[i].Order
			ls[i] = l
			return ls
		}
	}
	return append(ls, l)
}
