package plugin

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/platform/lastgood"
)

type storedAuth struct {
	Type string `json:"type"`
	// Expires is when an OAuth sign-in's token ends, in epoch
	// milliseconds, as the host reads it (a number, or a string of one)
	Expires   json.RawMessage `json:"expires"`
	AccountID string          `json:"accountId"`
	Email     string          `json:"email"`
	Key       string          `json:"key"`
	Metadata  struct {
		Email string `json:"email"`
	} `json:"metadata"`
}

// RenewAt is when the sign-in kept under key, an account of p, comes due
// to be renewed in the background, as host.js's renewAt reckons it: an
// OAuth sign-in's expires less p.RenewLead. False when it never does: p
// doesn't renew in the background, the sign-in isn't OAuth, has no
// expiry or isn't kept.
func RenewAt(p Provider, key string) (time.Time, bool) {
	if !p.Renews {
		return time.Time{}, false
	}
	a, ok := readAuth()[key]
	if !ok || a.Type != "oauth" {
		return time.Time{}, false
	}
	exp, ok := expiresOf(a.Expires)
	if !ok {
		return time.Time{}, false
	}
	return time.UnixMilli(max(1, exp-p.RenewLead)), true
}

// expiresOf is a sign-in's expires as JavaScript's Number reads it, when
// it is a time after the epoch.
func expiresOf(raw json.RawMessage) (int64, bool) {
	v := strings.TrimSpace(string(raw))
	if s, err := strconv.Unquote(v); err == nil {
		v = strings.TrimSpace(s)
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 || f > math.MaxInt64/2 {
		return 0, false
	}
	return int64(f), true
}

// KeptSignedIn is what came of KeepSignedIn: Due false, the sign-in
// wasn't due (renewed meanwhile); Renewed, it is a new one; else Err is
// why it couldn't be, Gone whether the vendor turned it away for good
// (the host marks the account, as OnSignIn tells), and Waiting that a
// renewal failed lately and isn't tried again yet.
type KeptSignedIn struct {
	Due     bool   `json:"due"`
	Renewed bool   `json:"renewed"`
	Waiting bool   `json:"waiting"`
	Gone    bool   `json:"gone"`
	Err     string `json:"error"`
}

// KeepSignedIn renews account's sign-in of provider if it is due, as a
// request on it would, under the same once-at-a-time renewal and lock,
// and waits for it.
func KeepSignedIn(ctx context.Context, provider, account string) (KeptSignedIn, error) {
	var k KeptSignedIn
	err := Call(ctx, "keepSignedIn", map[string]any{"provider": provider, "account": account, "proxy": proxyOf(ctx)}, &k)
	return k, err
}

// ProviderOf is the provider an account key is one of.
func ProviderOf(key string) string {
	id, _, _ := strings.Cut(key, "#")
	return id
}

// accountsOf are provider's accounts in auth, as the host lists them.
func accountsOf(auth map[string]storedAuth, provider string) []Account {
	var out []Account
	for k, a := range auth {
		if ProviderOf(k) != provider {
			continue
		}
		who := firstNonEmpty(a.AccountID, a.Metadata.Email, a.Email)
		acct := Account{Key: k, Type: a.Type, AccountID: who}
		if a.Type == "api" && len(a.Key) >= 12 {
			acct.Hint = a.Key[len(a.Key)-4:]
		}
		out = append(out, acct)
	}
	slices.SortFunc(out, func(a, b Account) int {
		switch {
		case a.Key == provider:
			return -1
		case b.Key == provider:
			return 1
		}
		return strings.Compare(a.Key, b.Key)
	})
	return out
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// readAuth is plugin-auth.json's sign-ins as storedAuth, by key. What it
// returns is shared: the caller must not change it.
func readAuth() map[string]storedAuth {
	m, _ := filememo.Read("plugin-auth:stored", AuthPath(), func(b []byte) (map[string]storedAuth, error) {
		raw, err := parseAuth(b)
		out := make(map[string]storedAuth, len(raw))
		for k, v := range raw {
			var a storedAuth
			_ = json.Unmarshal(v, &a)
			out[k] = a
		}
		return out, err
	})
	return m
}

// authRaw is plugin-auth.json's sign-ins by key, each as it is written.
// What it returns is shared: the caller must not change it.
func authRaw() map[string]json.RawMessage {
	m, _ := filememo.Read("plugin-auth", AuthPath(), parseAuth)
	return m
}

// authParses counts plugin-auth.json's parses, for tests.
var authParses atomic.Int64

// parseAuth is plugin-auth.json's contents b, or its last good generation
// when b doesn't read (#1505). It is parsed once for each version of the
// file (filememo): the providers' every build read it whole, and parsed
// it twice over, for each plugin signed in to, on every request the
// gateway served (#2502).
func parseAuth(b []byte) (map[string]json.RawMessage, error) {
	authParses.Add(1)
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		bak, err := lastgood.Fallback(AuthPath(), b, validAuth)
		if err != nil {
			return nil, err
		}
		m = nil
		_ = json.Unmarshal(bak, &m)
	}
	return m, nil
}

// validAuth is plugin-auth.json's contents: one object of sign-ins.
func validAuth(b []byte) bool {
	var m map[string]json.RawMessage
	return json.Unmarshal(b, &m) == nil
}

// readAuthFile is plugin-auth.json, or its last good generation when a
// crash left it all zero (#1505): sign-ins that don't read are unknown,
// never none.
func readAuthFile() ([]byte, error) { return lastgood.Read(AuthPath(), validAuth) }

// SignedIn is whether a plugin sign-in is kept for provider.
func SignedIn(provider string) bool {
	return len(accountsOf(readAuth(), provider)) > 0
}

// Auths are provider's sign-ins as plugin-auth.json keeps them, by key.
func Auths(provider string) map[string]map[string]any {
	out := map[string]map[string]any{}
	for k, v := range authRaw() {
		if ProviderOf(k) != provider {
			continue
		}
		// the caller's own: decoded afresh from what is shared
		var a map[string]any
		_ = json.Unmarshal(v, &a)
		out[k] = a
	}
	return out
}
