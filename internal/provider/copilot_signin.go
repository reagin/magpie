package provider

// Signing in to a Copilot account from magpie: GitHub's device flow, with
// the OAuth app Copilot's editors sign in with. magpie shows the code, the
// user types it at github.com/login/device, and the token GitHub then
// hands over is kept for magpie alone (see copilot_accounts.go).

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/provider/copilot"
)

func gitHubForm(ctx context.Context, u string, form url.Values, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := Keyed(http.DefaultClient).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != 200 {
		return errors.New("GitHub: " + APIError(b, res.Status))
	}
	return json.Unmarshal(b, v)
}

// startCopilotSignIn signs in on github.com, or on the enterprise's
// <name>.ghe.com the sign-in names (#723).
func startCopilotSignIn(s *signInFlow) error {
	host, err := copilot.CopilotHost(s.site)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(s.via(context.Background()))
	var dc struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
		URI        string `json:"verification_uri"`
		ExpiresIn  int    `json:"expires_in"`
		Interval   int    `json:"interval"`
	}
	if err := gitHubForm(ctx, copilot.DeviceURL(host), url.Values{"client_id": {copilot.ClientID}, "scope": {"read:user"}}, &dc); err != nil {
		cancel()
		return err
	}
	if dc.DeviceCode == "" || dc.UserCode == "" {
		cancel()
		return errors.New("GitHub gave no device code")
	}
	s.st.URL, s.st.Code = dc.URI, dc.UserCode
	if s.st.URL == "" {
		s.st.URL = copilot.DevicePage(host)
	}
	s.stop = cancel
	interval := devicePoll(dc.Interval)
	site := firstNonEmpty(host, "github.com")
	go func() {
		fail := func(msg string) {
			log.Printf("copilot sign-in on %s failed: %s", site, msg)
			s.finish(SignInState{State: "failed", Error: msg})
		}
		misses := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(interval):
			}
			var tok struct {
				Token string `json:"access_token"`
				Error string `json:"error"`
				Desc  string `json:"error_description"`
			}
			err := gitHubForm(ctx, copilot.OAuthURL(host), url.Values{"client_id": {copilot.ClientID}, "device_code": {dc.DeviceCode},
				"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}}, &tok)
			switch {
			case ctx.Err() != nil:
				return
			case err != nil:
				// a hiccup: ask again, unless it keeps failing
				misses++
				log.Printf("copilot sign-in on %s: asking GitHub for the token failed (%d in a row): %v", site, misses, err)
				if misses >= copilot.PollMisses {
					fail("couldn't get the token from GitHub: " + err.Error())
					return
				}
				continue
			}
			misses = 0
			switch {
			case tok.Error == "authorization_pending":
				continue
			case tok.Error == "slow_down":
				interval += 5 * time.Second
				continue
			case tok.Error == "expired_token":
				fail("the code expired; start again")
				return
			case tok.Error == "access_denied":
				fail("the sign-in was declined on GitHub")
				return
			case tok.Error != "" || tok.Token == "":
				fail("GitHub: " + strings.TrimSpace(tok.Error+" "+tok.Desc))
				return
			}
			log.Printf("copilot sign-in on %s: GitHub gave the token; asking whose account it is", site)
			fctx, fcancel := context.WithTimeout(ctx, copilot.FinishWait)
			user, plan, err := copilotUser(fctx, tok.Token, host)
			if err != nil {
				fcancel()
				if ctx.Err() != nil {
					return
				}
				if fctx.Err() != nil {
					err = errors.New("GitHub gave the token, but didn't answer within " + copilot.FinishWait.String() + " whose account it is: " + err.Error())
				}
				fail(err.Error())
				return
			}
			copilotProbeEditor(fctx, user, host)
			fcancel()
			if err := keepLogin(ctx, func() error { return addCopilotLogin(user, plan, tok.Token, host) }); err != nil {
				fail(err.Error())
				return
			}
			// the one Copilot's editors are signed in to, if it is this
			using := false
			if own, ok := copilotLogin(copilot.ConfigDir()); ok && strings.EqualFold(own.User, user) && own.Host == host {
				using = true
			}
			// named as the account list names it, so the window finds it
			s.finish(SignInState{State: "done", User: copilot.CopilotAccountName(user, host), Plan: plan, Using: using})
			return
		}
	}()
	return nil
}
