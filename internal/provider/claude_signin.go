package provider

// Adding a Claude account is Claude Code's own `claude auth login`, run by
// magpie in a config directory of its own: the sign-in page, the tokens and
// who signed in are all Claude Code's, and magpie asks Anthropic nothing.
// magpie takes the link Claude Code would open (it is the browser Claude
// Code is given), hands it to its window, and keeps the account Claude Code
// signed in to once it is done.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/bridge/claudecode"
	"github.com/yetone/magpie/internal/platform/wslrun"
	"github.com/yetone/magpie/internal/provider/claude"
	"github.com/yetone/magpie/internal/provider/cursor"
	"github.com/yetone/magpie/internal/provider/grok"
)

// claudeSignInEnv is env for a Claude Code that signs in to config
// directory dir: none of the wiring that would point it elsewhere.
func claudeSignInEnv(env []string, dir string) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range withoutClaudeWiring(env) {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "CLAUDE_CONFIG_DIR", "CLAUDE_SECURESTORAGE_CONFIG_DIR", "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "BROWSER", claude.OpenedURLEnv:
			continue
		}
		out = append(out, kv)
	}
	return append(out, "CLAUDE_CONFIG_DIR="+dir)
}

func findClaudeCLI() (claude.CLI, bool) {
	if p := claudeExecutable(); p != "" {
		return claude.CLI{Path: p}, true
	}
	if t, ok := wslrun.Find("claude"); ok {
		return claude.CLI{Wsl: &t}, true
	}
	return claude.CLI{}, false
}

// ClaudeInWSL is the WSL distro the gateway runs Claude Code in, when there
// is none on Windows itself and one was found there; "" otherwise. It never
// waits on WSL: until a look has been made, one starts and "" comes back.
func ClaudeInWSL() string {
	if !wslrun.On || claudeExecutable() != "" {
		return ""
	}
	if t, ok := wslrun.Known("claude"); ok {
		return t.Distro
	}
	if claude.LookingInWSL.CompareAndSwap(false, true) {
		go func() {
			defer claude.LookingInWSL.Store(false)
			wslrun.Find("claude")
		}()
	}
	return ""
}

// startClaudeSignIn runs `claude auth login` and gives the window the page
// to open: the one Claude Code would have opened, which comes back to it on
// this machine, or, when it opened none, the one it prints, whose page
// shows a code to paste.
func startClaudeSignIn(s *signInFlow) error {
	cli, ok := findClaudeCLI()
	if !ok {
		return errors.New("install Claude Code first, the `claude` command line (the Claude desktop app is not it): magpie signs in to Claude through it; " + claudecode.InstallHint)
	}
	if err := os.MkdirAll(claudeDirsRoot(), 0o700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(claudeDirsRoot(), "signin-")
	if err != nil {
		return err
	}
	cleanup := func() {
		clearClaudeDir(dir)
		_ = os.RemoveAll(dir)
	}
	opened := filepath.Join(dir, ".opened-url")
	env := append(claudeSignInEnv(os.Environ(), dir), "BROWSER="+claude.URLOpener(), claude.OpenedURLEnv+"="+opened)
	ctx, cancel := context.WithCancel(context.Background())
	cmd := cli.Command(ctx, "auth", "login", "--claudeai")
	cmd.Dir = dir
	// through the proxy the account's requests will go through (#1663)
	env, err = cli.Proxied(s.proxy, env)
	if err != nil {
		cancel()
		cleanup()
		return err
	}
	cmd.Env = cli.Env(env)
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		cleanup()
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		cleanup()
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		cancel()
		cleanup()
		return err
	}
	cl := &claude.CLISignIn{In: in}
	s.mu.Lock()
	s.stop, s.claude = cancel, cl
	s.mu.Unlock()

	printed := make(chan string, 1)
	exited := make(chan string, 1)
	var said claude.LastSaid
	claude.Logins.Add(1)
	go func() {
		defer claude.Logins.Done()
		sc := bufio.NewScanner(out)
		var tail []string
		for sc.Scan() {
			line := strings.TrimSpace(cursor.Ansi.ReplaceAllString(sc.Text(), ""))
			if u := cursor.LoginURL.FindString(line); u != "" {
				select {
				case printed <- u:
				default:
				}
				continue
			}
			if line = strings.TrimSpace(strings.TrimPrefix(line, "Paste code here if prompted >")); line != "" {
				tail = append(tail, line)
				said.Set(line)
			}
		}
		err := cmd.Wait()
		cancel()
		forgetAccountCaches()
		msg := "claude auth login didn't finish"
		if n := len(tail); n > 0 {
			msg = tail[n-1]
		}
		if old := claude.TooOld(cli, tail); old != "" {
			msg = old
		}
		// a proxy that failed the token exchange says which, and what to do
		msg = claudeProxySaid(msg, s.proxy)
		if err == nil {
			l, lerr := claudeSignedIn(cli, dir, s.proxy)
			if lerr == nil {
				var using bool
				if lerr = s.keep(func() (err error) { using, err = addLogin(l); return err }); lerr == nil {
					cleanup()
					s.finish(SignInState{State: "done", User: l.User, Plan: l.Plan, Using: using})
					return
				}
			}
			msg = lerr.Error()
		}
		cleanup()
		exited <- msg
		s.finish(SignInState{State: "failed", Error: msg})
	}()

	var link string
	grace := time.After(grok.LinkWait)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if b, err := os.ReadFile(opened); err == nil && len(b) > 0 {
			u := strings.TrimSpace(string(b))
			cl.Mu.Lock()
			cl.Port = claude.CallbackPort(u)
			cl.Mu.Unlock()
			s.mu.Lock()
			s.st.URL, s.st.PasteCallback, s.st.PasteCode = u, true, false
			s.mu.Unlock()
			return nil
		}
		select {
		case u := <-printed:
			// the page it opens, if it opens one, is on its way
			link = u
			grace = time.After(3 * time.Second)
		case msg := <-exited:
			return errors.New(msg)
		case <-grace:
			if link == "" {
				cancel()
				return claudeNoLink(cli, said.Get())
			}
			s.mu.Lock()
			s.st.URL, s.st.PasteCode = link, true
			s.mu.Unlock()
			return nil
		case <-tick.C:
		}
	}
}

// claudeNoLink is the error of a `claude auth login` that gave no link in
// grok.LinkWait: what it last printed, or, when it printed nothing at all, the
// program that was run, which may be a script that never starts Claude
// Code (deluxe on Discord: a mise wrapper running itself), and how to see
// what it does.
func claudeNoLink(cli claude.CLI, last string) error {
	if last != "" {
		return errors.New("claude auth login gave no link to open: " + last)
	}
	if cli.Path == "" {
		return fmt.Errorf("claude auth login gave no link to open and printed nothing in %s", grok.LinkWait)
	}
	return fmt.Errorf("claude auth login gave no link to open: %s printed nothing in %s; run `%s auth login` in a terminal to see what it does", cli.Path, grok.LinkWait, cli.Path)
}

// claudeSignedIn is the account `claude auth login` signed in to in config
// directory dir, as magpie keeps it: the sign-in Claude Code kept, and who
// it says that is, asked through the sign-in's proxy.
func claudeSignedIn(cli claude.CLI, dir, proxy string) (savedLogin, error) {
	c, ok := readClaudeDir(dir)
	if !ok {
		return savedLogin{}, errors.New("Claude Code signed in, but kept no sign-in magpie can read")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := cli.Probe(ctx, "auth", "status", "--json")
	cmd.Dir = dir
	env, err := cli.Proxied(proxy, claudeSignInEnv(os.Environ(), dir))
	if err != nil {
		return savedLogin{}, err
	}
	cmd.Env = cli.Env(env)
	b, _ := cmd.Output()
	var status struct {
		Email            string `json:"email"`
		OrgName          string `json:"orgName"`
		SubscriptionType string `json:"subscriptionType"`
	}
	_ = json.Unmarshal(b, &status)
	acct := map[string]any{}
	if pb, err := os.ReadFile(filepath.Join(dir, ".claude.json")); err == nil {
		var profile struct {
			OAuthAccount map[string]any `json:"oauthAccount"`
		}
		if json.Unmarshal(pb, &profile) == nil && profile.OAuthAccount != nil {
			acct = profile.OAuthAccount
		}
	}
	if _, ok := acct["emailAddress"].(string); !ok && status.Email != "" {
		acct["emailAddress"] = status.Email
	}
	if _, ok := acct["organizationName"].(string); !ok && status.OrgName != "" {
		acct["organizationName"] = status.OrgName
	}
	if c.OAuth.SubscriptionType == "" {
		c.OAuth.SubscriptionType = status.SubscriptionType
	}
	return claudeLogin(c, acct)
}

// claudePaste finishes a Claude sign-in from what its page left: the code
// Claude's page shows, typed into `claude auth login` as one types it, or
// the address a browser that couldn't reach this machine ended on, handed
// to the `claude auth login` waiting for it.
func (s *signInFlow) claudePaste(raw string) error {
	raw = strings.TrimSpace(raw)
	s.mu.Lock()
	st, cl := s.st, s.claude
	s.mu.Unlock()
	if st.State != "waiting" {
		return errors.New("this sign-in is over; start it again")
	}
	cl.Mu.Lock()
	port, in := cl.Port, cl.In
	cl.Mu.Unlock()
	if u, err := url.Parse(raw); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		if port == "" || u.Port() != port || !claude.IsLoopback(u.Hostname()) || u.Query().Get("code") == "" {
			return errors.New("that address isn't from this sign-in: paste the one its browser tab ended on")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost:"+port+u.RequestURI(), nil)
		if err != nil {
			return err
		}
		c := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := c.Do(req)
		if err != nil {
			return errors.New("Claude Code didn't take that address: " + err.Error())
		}
		res.Body.Close()
	} else if code, state, ok := strings.Cut(raw, "#"); ok && code != "" && state != "" && !strings.ContainsAny(raw, " \n") {
		if _, err := io.WriteString(in, raw+"\n"); err != nil {
			return errors.New("the sign-in is over; start it again")
		}
	} else {
		return errors.New("paste the code Claude's page shows, or the whole address the browser ended on")
	}
	select {
	case <-s.done:
	case <-time.After(time.Minute):
		return errors.New("the sign-in is still finishing; magpie shows the account when it's done")
	}
	switch st := s.status(); st.State {
	case "done":
		return nil
	case "failed":
		return errors.New(st.Error)
	}
	return errors.New("the sign-in was canceled")
}
