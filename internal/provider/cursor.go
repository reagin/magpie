package provider

// Cursor is a built-in subscription on this branch (gateway): upstream
// retired its built-in for @magpie-community/opencode-cursor-auth
// (e405315d7), and the gateway serves it here instead, with no plugin.
// A Cursor subscription is served through the API cursor-agent talks to
// (gateway/cursor.go), with the account it is signed in to; here is who that
// account is, the models it offers, the sign-in, which is cursor-agent's own
// `login`, and the token that sign-in keeps.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/provider/catalog"
	"github.com/yetone/magpie/internal/provider/cursor"
	"github.com/yetone/magpie/internal/provider/grok"
	"github.com/yetone/magpie/internal/settings"
)

var cursorStatus = &cliIdentity{name: "cursor", exe: func() string { return cursor.Executable() }, ask: askCursorStatus, mark: cursorSignInMark}

// cursorSignInMark is who cli-config.json says signed in, its authInfo, as
// the mark cliIdentity asks again on a change of: about rewrites the file
// on every run, so its size and time can't be the mark. "" when it can't
// be read.
func cursorSignInMark() string {
	path := filepath.Join(cursorHome(), "cursor", "cli-config.json")
	if !ownAccountHomes() {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, ".cursor", "cli-config.json")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "none"
		}
		return ""
	}
	var c struct {
		AuthInfo json.RawMessage `json:"authInfo"`
	}
	if json.Unmarshal(b, &c) != nil {
		return "" // half-written: asked
	}
	return "auth:" + string(c.AuthInfo)
}

// cursorIdentity is who Cursor's CLI says is signed in; see cliIdentity.
func cursorIdentity() (user, plan string, ok bool) {
	if settings.AccountDiscoveryOff() {
		return "", "", false
	}
	return cursorStatus.get()
}

// forgetCursorStatus has who is signed in read afresh.
func forgetCursorStatus() { cursorStatus.forget() }

func askCursorIdentity() (user, plan string, ok bool) {
	user, plan, ok, _ = askCursorStatus()
	return user, plan, ok
}

// askCursorStatus asks `cursor-agent about` who is signed in. It is sure of
// nobody only when the CLI says so or keeps no token: an about that fails,
// runs out of time (it asks Cursor's servers) or prints something other
// than its JSON couldn't tell, and the account stays as it was (#154).
func askCursorStatus() (user, plan string, ok bool, err error) {
	if settings.AccountDiscoveryOff() {
		return "", "", false, nil
	}
	path := cursor.Executable()
	if path == "" {
		return "", "", false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := cursorProbe(ctx, path, "about", "--format", "json").Output()
	user, plan, said := cursor.ParseAbout(out)
	switch {
	case user != "":
		return user, plan, true, nil
	case said && err == nil, cursorSignedOut():
		return "", "", false, nil
	case err == nil:
		err = errors.New("cursor-agent about printed no account")
	}
	return "", "", false, err
}

// cursorSignedOut is cursor-agent keeping no token, which is signed out
// whatever about said; a var so tests can fake it.
var cursorSignedOut = func() bool { return readCursorToken() == "" }

func cursorAccount() (Provider, bool) {
	user, plan, ok := cursorIdentity()
	if !ok {
		return Provider{}, false
	}
	acct := &Account{Agent: "cursor", User: user, Plan: plan}
	acct.models = func() []catalog.Model { return []catalog.Model{{ID: "auto", Name: "Auto"}} }
	acct.fetch = func(ctx context.Context) ([]catalog.Model, error) {
		ms, err := cursorModels(ctx)
		if err != nil {
			return nil, err
		}
		// and the picker's models `cursor-agent models` leaves out
		if tok, err := cursorToken(); err == nil {
			ms = append(ms, cursor.PickerModels(ctx, tok, ms)...)
		}
		return ms, catalog.SaveLive("cursor", "", ms)
	}
	return Provider{ID: "cursor", Name: "Cursor", Icon: "cursor", Website: "https://cursor.com", Account: acct}, true
}

// cursorModels lists what the account can use, as `cursor-agent models`
// prints it: "id - Name", one a line.
func cursorModels(ctx context.Context) ([]catalog.Model, error) {
	path := cursor.Executable()
	if path == "" {
		return nil, errorf("cursor-agent is not installed")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := cursorProbe(ctx, path, "models").Output()
	if err != nil {
		return nil, errorf("cursor-agent models: %v", err)
	}
	return cursor.ParseModels(string(out)), nil
}

// startCursorSignIn runs `cursor-agent login` without its browser, hands its
// link to the window, and finishes when the CLI says the account is in.
func startCursorSignIn(s *signInFlow) error {
	path := cursor.Executable()
	if path == "" {
		return errorf("the Cursor CLI isn't installed: run `magpie install cursor`, then sign in again")
	}
	return runCLISignIn(s, "cursor-agent login", append(cursorEnv(os.Environ()), "NO_OPEN_BROWSER=1"), true, nil, func() (string, string, bool) {
		forgetCursorStatus()
		return askCursorIdentity()
	}, cursor.LinkWhole, path, "login")
}

// cursorProbe is grok.AgentProbe for cursor-agent, run in magpie's folder for
// it (cursorEnv).
func cursorProbe(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := grok.AgentProbe(ctx, path, args...)
	cmd.Env = cursorEnv(cmd.Env)
	return cmd
}

// cursorAuthFile is where cursor-agent keeps its sign-in: on the gateway,
// in magpie's folder for it (cursorEnv); before that, where cursor-agent
// keeps it by default.
func cursorAuthFile() string {
	if ownAccountHomes() {
		return filepath.Join(cursorHome(), "cursor", "auth.json")
	}
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		dir := appdir.Getenv("APPDATA")
		if dir == "" {
			dir = filepath.Join(home, "AppData", "Roaming")
		}
		return filepath.Join(dir, "Cursor", "auth.json")
	case "darwin":
		return filepath.Join(home, ".cursor", "auth.json")
	}
	dir := appdir.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "cursor", "auth.json")
}

// readCursorToken is the access token cursor-agent signed in with.
func readCursorToken() string {
	if settings.AccountDiscoveryOff() {
		return ""
	}
	b, err := readAccountFile(cursorAuthFile())
	if err != nil {
		return ""
	}
	var a struct {
		AccessToken string `json:"accessToken"`
	}
	json.Unmarshal(b, &a)
	return a.AccessToken
}

// CursorToken is the token to call Cursor's API with. One about to run
// out is renewed by cursor-agent, which does that whenever it runs.
func CursorToken() (string, error) {
	tok := readCursorToken()
	if exp := cursor.TokenExpiry(tok); tok != "" && (exp.IsZero() || time.Until(exp) > 5*time.Minute) {
		return tok, nil
	}
	if path := cursor.Executable(); path != "" {
		cursor.Refresh.Lock()
		if t := readCursorToken(); t != tok && t != "" {
			tok = t // renewed while this waited
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_ = cursorProbe(ctx, path, "status").Run()
			cancel()
			tok = readCursorToken()
		}
		cursor.Refresh.Unlock()
	}
	if tok == "" {
		return "", errors.New("Cursor isn't signed in; sign in from magpie's Providers page or run `cursor-agent login`")
	}
	if exp := cursor.TokenExpiry(tok); !exp.IsZero() && time.Until(exp) <= 0 {
		return "", errors.New("Cursor's sign-in has run out; sign in again from magpie's Providers page or run `cursor-agent login`")
	}
	return tok, nil
}
