package provider

// The standalone Copilot CLI keeps its sign-in apart from the editors: who
// is signed in in ~/.copilot/config.json, the token in the system keyring
// (service copilot-cli), or in that file when the user chose plaintext. Its
// token is not traded for a session token the way an editor's is (that
// exchange answers 403): the CLI sends it as is, under its own integration.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/jsonc"

	"github.com/yetone/magpie/internal/provider/copilot"
	"github.com/yetone/magpie/internal/settings"
)

var copilotWSL struct {
	sync.Mutex
	at    time.Time
	app   copilotApp
	ok    bool
	done  *inFlight // the read in flight, nil with none
	start time.Time // when it started
}

// copilotCLILogin is the account the Copilot CLI is signed in to, with its
// token: on this machine, or, for magpie on Windows, in a WSL distro that
// runs now. A distro's token is read only from its config.json, where the
// CLI keeps it when the distro has no keyring to put it in (WSL has none
// unless one is set up): magpie can't reach a distro's keyring.
func copilotCLILogin() (copilotApp, bool) {
	if settings.AccountDiscoveryOff() {
		return copilotApp{}, false
	}
	if app, ok := copilotCLILoginIn(copilot.CLIHome(), copilot.CLISecret); ok {
		return app, true
	}
	if copilot.CopilotWSLDirs == nil {
		return copilotApp{}, false
	}
	c := &copilotWSL
	c.Lock()
	if !c.at.IsZero() && time.Since(c.at) < copilot.WSLAge {
		defer c.Unlock()
		return c.app, c.ok
	}
	if c.done == nil {
		done, dirs := newInFlight(), copilot.CopilotWSLDirs
		c.done, c.start = done, time.Now()
		go func() {
			var found copilotApp
			ok := false
			for _, dir := range dirs() {
				if app, in := copilotCLILoginIn(dir, nil); in {
					found, ok = app, true
					break
				}
			}
			c.Lock()
			c.app, c.ok, c.at, c.done = found, ok, time.Now(), nil
			c.Unlock()
			done.end()
		}()
	}
	if !c.at.IsZero() {
		// what was read before is answered while it is read again: each
		// read waiting for it held a page's first ask (the Sessions page's,
		// on a slow WSL) copilot.WSLWait every copilot.WSLAge (shangyuan0818
		// on X)
		defer c.Unlock()
		return c.app, c.ok
	}
	done, start := c.done, c.start
	c.Unlock()
	t := time.NewTimer(time.Until(start.Add(copilot.WSLWait)))
	defer t.Stop()
	ended, stop := done.ended()
	defer stop()
	select {
	case <-ended:
	case <-t.C:
	}
	c.Lock()
	defer c.Unlock()
	return c.app, c.ok
}

// copilotCLILoginIn is the account the Copilot CLI whose settings are in
// dir is signed in to, with its token: from its config.json, else from
// secret (the system keyring), when given.
func copilotCLILoginIn(dir string, secret func(string) string) (copilotApp, bool) {
	raw, err := readAccountFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return copilotApp{}, false
	}
	var cfg struct {
		Last   *copilot.CLIUser  `json:"lastLoggedInUser"`
		Users  []copilot.CLIUser `json:"loggedInUsers"`
		Tokens map[string]string `json:"copilotTokens"`
	}
	if json.Unmarshal(jsonc.ToJSON(raw), &cfg) != nil {
		return copilotApp{}, false
	}
	users := cfg.Users
	if cfg.Last != nil {
		users = append([]copilot.CLIUser{*cfg.Last}, users...)
	}
	// a github.com account first, as before; then one an enterprise's
	// `copilot login --host <name>.ghe.com` signed in (#723). A GitHub
	// Enterprise Server's own host is left out: its API isn't GHE.com's.
	for _, ghe := range []bool{false, true} {
		for _, u := range users {
			host, ok := copilot.HostOf(u.Host)
			if u.Login == "" || !ok || (host != "") != ghe {
				continue
			}
			key := "https://github.com:" + u.Login
			if ghe {
				key = strings.TrimSuffix(u.Host, "/") + ":" + u.Login
			}
			tok := cfg.Tokens[key]
			if tok == "" && secret != nil {
				tok = secret(key)
			}
			if tok != "" {
				return copilotApp{User: u.Login, Token: tok, Host: host, cli: true}, true
			}
		}
	}
	return copilotApp{}, false
}

// copilotDirect is the session a CLI token makes: the token itself, at the
// API its account is served from.
func copilotDirect(ctx context.Context, app copilotApp) (copilotSession, error) {
	github := app.Token
	copilotMu.Lock()
	defer copilotMu.Unlock()
	if s, ok := copilotSessions[github]; ok && time.Until(time.Unix(s.ExpiresAt, 0)) > 2*time.Minute {
		return s, nil
	}
	if err := copilot.Held(github); err != nil {
		return copilotSession{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, copilot.UserURLFor(app.Host), nil)
	if err != nil {
		return copilotSession{}, err
	}
	req.Header.Set("Authorization", "token "+github)
	req.Header.Set("Accept", "application/json")
	res, err := Keyed(http.DefaultClient).Do(req)
	if err != nil {
		return copilotSession{}, errors.New("Copilot sign-in: " + err.Error())
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var u struct {
		Endpoints struct {
			API string `json:"api"`
		} `json:"endpoints"`
	}
	if res.StatusCode != 200 || json.Unmarshal(b, &u) != nil {
		if copilot.ToSRefused(res.StatusCode, b) {
			// the account's use, not its token (copilot_tos.go)
			return copilotSession{}, copilotToSHeld(github, res.Header, res.Status, b)
		}
		// 401 is GitHub refusing the token itself; a 403 here can be an
		// account without Copilot, and a 5xx is GitHub's own trouble
		if res.StatusCode == http.StatusUnauthorized {
			copilotRefuse(github, res.StatusCode)
		}
		return copilotSession{}, errors.New("the Copilot CLI's sign-in was refused (" + APIError(b, res.Status) + "); run `copilot login` again")
	}
	copilotRefusals.Lock()
	delete(copilotRefusals.at, github)
	delete(copilotRefusals.status, github)
	copilotRefusals.Unlock()
	s := copilotSession{Token: github, ExpiresAt: time.Now().Add(30 * time.Minute).Unix(), direct: true}
	s.Endpoints.API = u.Endpoints.API
	copilotSessions[github] = s
	return s, nil
}
