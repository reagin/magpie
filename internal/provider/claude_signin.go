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
		seen := false
		for sc.Scan() {
			line := strings.TrimSpace(cursor.Ansi.ReplaceAllString(sc.Text(), ""))
			if u := cursor.LoginURL.FindString(line); u != "" {
				// its state is kept here, as it is read, and not by the
				// loop that waits for a link, which may be gone by then
				if !seen {
					seen = true
					cl.Mu.Lock()
					cl.CodeState = linkState(u)
					cl.Mu.Unlock()
				}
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
		// Claude Code's own words for a token exchange that failed, after
		// the browser came back to it or a code was typed in: Claude's
		// page was done by then
		afterPage := claude.ExchangeFailed(msg)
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
		s.finish(SignInState{State: "failed", Error: msg, AfterPage: afterPage && err != nil})
	}()

	// Claude Code makes two links: the one it opens, which sends the
	// browser back to its listener on this machine, and the one it prints,
	// whose page shows a code to type in. The browser is never on the
	// gateway's machine, which the listener's address can't be reached
	// from, so the printed one is given, with a field for its code. The
	// opened one is read too, so its address, pasted, finishes the sign-in
	// as well, and it is given when nothing is printed.
	var link, openedURL string
	graceUp := false
	grace := time.After(grok.LinkWait)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	show := func(u string, code bool) {
		s.mu.Lock()
		s.st.URL, s.st.PasteCallback, s.st.PasteCode = u, !code, code
		s.mu.Unlock()
	}
	for {
		if openedURL == "" {
			if b, err := os.ReadFile(opened); err == nil && len(b) > 0 {
				openedURL = strings.TrimSpace(string(b))
				port, path := claude.Callback(openedURL)
				cl.Mu.Lock()
				cl.Port, cl.Path, cl.State = port, path, linkState(openedURL)
				cl.Mu.Unlock()
				if link == "" {
					// the printed one is on its way
					grace = time.After(3 * time.Second)
				}
			}
		}
		switch {
		case link != "" && (graceUp || openedURL != ""):
			show(link, true)
			return nil
		case graceUp && openedURL != "":
			show(openedURL, false)
			return nil
		case graceUp:
			cancel()
			return claudeNoLink(cli, said.Get())
		}
		select {
		case u := <-printed:
			link = u
			if openedURL == "" {
				// the page it opens, if it opens one, is on its way
				grace = time.After(3 * time.Second)
			}
		case msg := <-exited:
			return errors.New(msg)
		case <-grace:
			graceUp = true
		case <-tick.C:
		}
	}
}

// linkState is the state a sign-in link carries.
func linkState(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	return u.Query().Get("state")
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

// claudePaste finishes a Claude sign-in from what its page left, in any
// of the shapes a user copies it: the code Claude's page shows, as
// code#state, on its own, or in the platform.claude.com address that page
// has, typed into `claude auth login` as one types it; or the address a
// browser sent back to this machine's listener ended on (with or without
// its http://), handed to the `claude auth login` waiting for it there. A
// code on its own goes where the link the sign-in gave sends it: typed in
// for the printed one's, to the listener for the opened one's. A code is
// held to the printed link's state only when that link carries one
// (CodeState): Claude Code itself types in whatever follows the #, and
// Anthropic's token exchange is what refuses another sign-in's code.
func (s *signInFlow) claudePaste(raw string) error {
	raw = strings.TrimSpace(raw)
	s.mu.Lock()
	st, cl := s.st, s.claude
	s.mu.Unlock()
	if st.State != "waiting" {
		return errors.New("this sign-in is over; start it again")
	}
	cl.Mu.Lock()
	port, path, state, codeState, in := cl.Port, cl.Path, cl.State, cl.CodeState, cl.In
	cl.Mu.Unlock()
	// what another `claude auth login` gave: an earlier try, another tab,
	// or another sign-in
	notOurs := errors.New("that is from another Claude sign-in, not the link this sign-in shows: start the sign-in again and open only its link")
	noHash := errors.New("paste the whole code Claude's page shows, with the part after its #")
	var back url.Values // for the listener
	var typed string    // for its prompt
	if u, ok := pastedAddress(raw); ok {
		q := u.Query()
		switch {
		case claude.IsLoopback(u.Hostname()):
			if port == "" || u.Port() != port || q.Get("code") == "" || state != "" && q.Get("state") != state {
				return notOurs
			}
			back = q
		case strings.EqualFold(u.Hostname(), claudeTokenHost) && u.Path == "/oauth/code/callback" && codeLike(q.Get("code")):
			got := q.Get("state")
			switch {
			case got == "" && codeState == "":
				return noHash
			case got == "":
				got = codeState
			case codeState != "" && got != codeState:
				return notOurs
			}
			typed = q.Get("code") + "#" + got
		default:
			return errors.New("that address is neither Claude's code page nor the one this sign-in's listener takes: paste the code Claude's page shows")
		}
	} else if code, got, hash := strings.Cut(raw, "#"); codeLike(code) && (!hash || codeLike(got)) {
		switch {
		case hash && codeState != "" && got != codeState:
			return notOurs
		case hash:
			typed = raw
		case st.PasteCallback && port != "" && state != "":
			back = url.Values{"code": {code}, "state": {state}}
		case codeState == "":
			return noHash
		default:
			typed = code + "#" + codeState
		}
	} else {
		return errors.New("paste the code Claude's page shows, or the whole address the browser ended on")
	}
	if back != nil {
		if path == "" {
			path = "/callback"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost:"+port+path+"?"+back.Encode(), nil)
		if err != nil {
			return err
		}
		c := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := c.Do(req)
		if err != nil {
			return errors.New("Claude Code didn't take that address: " + err.Error())
		}
		res.Body.Close()
	} else if _, err := io.WriteString(in, typed+"\n"); err != nil {
		return errors.New("the sign-in is over; start it again")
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

// pastedAddress is a pasted sign-in address: an http(s) one, or one to
// this machine copied without its scheme ("localhost:54545/callback?…",
// as some address bars give it).
func pastedAddress(raw string) (*url.URL, bool) {
	if strings.ContainsAny(raw, " \t\n") {
		return nil, false
	}
	lo := strings.ToLower(raw)
	for _, h := range []string{"localhost:", "127.0.0.1:", "[::1]:"} {
		if strings.HasPrefix(lo, h) {
			raw = "http://" + raw
			break
		}
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, false
	}
	return u, true
}

// codeLike says whether s could be an OAuth code or state: the URL-safe
// characters they are made of, and nothing else (a sentence pasted by
// mistake isn't typed into a sign-in).
func codeLike(s string) bool {
	if s == "" || len(s) > 4096 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("-._~", r):
		default:
			return false
		}
	}
	return true
}
