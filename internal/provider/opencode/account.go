package opencode

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"
)

// ClientID is the client OpenCode signs in as.
const ClientID = "opencode-cli"

// openCodeRefreshMargin is how long before it runs out a token is
// refreshed (Credential.expiring).
const openCodeRefreshMargin = 5 * time.Minute

// RefreshPause is how long a refresh that failed (not refused) is
// not tried again; the token goes on while it lasts.
const RefreshPause = 30 * time.Second

// Account is the sign-in, as OpenCode keeps its oauth credential.
type Account struct {
	Access  string `json:"access"`
	Refresh string `json:"refresh"`
	// Expires is when the access token runs out, in Unix milliseconds;
	// 0 when the Console said nothing.
	Expires   int64  `json:"expires"`
	Server    string `json:"server"`
	AccountID string `json:"accountId,omitempty"`
	Email     string `json:"email,omitempty"`
	OrgID     string `json:"orgId,omitempty"`
	OrgName   string `json:"orgName,omitempty"`
	// Ended: the Console refused the refresh token (invalid_grant), so
	// the account signs nothing until the user signs in again.
	Ended bool `json:"ended,omitempty"`
}

// AccountMu guards the file's writes.
var AccountMu sync.Mutex

// Refreshing lets one refresh run at a time; a request waits for
// it no longer than its own context.
var Refreshing = make(chan struct{}, 1)

// RefreshFailed is when a refresh last failed for want of an
// answer, under Refreshing.
var RefreshFailed time.Time

// OpenCodeAccountState is the sign-in as the GUI shows it: never a token.
type OpenCodeAccountState struct {
	SignedIn bool   `json:"signedIn"`
	Email    string `json:"email,omitempty"`
	Org      string `json:"org,omitempty"`
	// Ended: the Console ended the sign-in; sign in again
	Ended bool `json:"ended,omitempty"`
}

// TokenReply is the Console's device/token answer: a token, or
// an error.
type TokenReply struct {
	Access    string  `json:"access_token"`
	Refresh   string  `json:"refresh_token"`
	ExpiresIn float64 `json:"expires_in"`
	OrgID     *string `json:"org_id"`
	Error     string  `json:"error"`
	Detail    string  `json:"error_description"`
}

// a sign-in under way: there is one at a time
type Flow struct {
	Url, Code  string
	State, Err string // "pending", "done" or "failed"
	Cancel     context.CancelFunc
}

var Flows struct {
	sync.Mutex
	Now *Flow
}

// SlowDown is what slow_down adds to the wait (OpenCode's 5s); a
// var for tests.
var SlowDown = 5 * time.Second

// OpenCodeSignInState is how the sign-in under way goes: "pending",
// "done" or "failed" with why, or "" when none is.
func OpenCodeSignInState() (state, why string) {
	Flows.Lock()
	defer Flows.Unlock()
	if f := Flows.Now; f != nil {
		return f.State, f.Err
	}
	return "", ""
}

// CancelOpenCodeSignIn stops waiting on the sign-in.
func CancelOpenCodeSignIn() {
	Flows.Lock()
	defer Flows.Unlock()
	if f := Flows.Now; f != nil {
		if f.Cancel != nil {
			f.Cancel()
		}
		Flows.Now = nil
	}
}

// Org is one of the account's organizations, as /api/orgs lists it.
type Org struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func Expiring(a Account, now time.Time) bool {
	return a.Expires != 0 && a.Expires <= now.Add(openCodeRefreshMargin).UnixMilli()
}

// ErrOpenCodeEnded: signed out, or the Console ended the sign-in; its
// token is never sent again.
var ErrOpenCodeEnded = errors.New("OpenCode ended the sign-in: sign in again")

// SignWith puts the account's token on req in place of the key
// it was signed with, in every header the key went in.
func SignWith(req *http.Request, access string) {
	set := false
	for _, k := range []string{"x-api-key", "x-goog-api-key"} {
		if req.Header.Get(k) != "" {
			req.Header.Set(k, access)
			set = true
		}
	}
	if req.Header.Get("Authorization") != "" || !set {
		req.Header.Set("Authorization", "Bearer "+access)
	}
}

// bytesReader is a body for the Console's requests.
func bytesReader(b []byte) io.Reader {
	if b == nil {
		return nil
	}
	return bytes.NewReader(b)
}
