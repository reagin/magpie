package provider

// PLUGIN-SERVED (see AGENTS.md): Grok ("grok") is a retired built-in
// subscription, served by its plugin alone,
// @magpie-community/opencode-grok-auth (provider.BuiltinRetired). Its
// sign-in, models, requests and usage are the plugin's; what is left here
// reads the accounts signed in to the built-in for the move onto the plugin
// (migrate_side.go), installs and finds the Grok CLI the plugin signs in
// with, and shapes the plugin's request bodies (grokBody). A fix belongs in
// the plugin (github.com/magpie-community/plugins, packages/grok), with the
// mover's min raised in internal/provider/migrate_side.go.

// A Grok subscription (SuperGrok, X Premium+) is served straight from the
// backend xAI's Grok Build CLI talks to, OpenAI's Responses API at
// cli-chat-proxy.grok.com, with the CLI's sign-in. Here is who the CLI is
// signed in to, the models it offers, the sign-in, which is the CLI's own
// `login`, and the requests' signing.

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/provider/cursor"
	"github.com/yetone/magpie/internal/provider/grok"
)

// GrokExecutable finds the Grok Build CLI; a var so tests can fake it.
var GrokExecutable = func() string {
	home, _ := os.UserHomeDir()
	path := append(filepath.SplitList(os.Getenv("PATH")), registryPath()...)
	for _, c := range grok.Candidates(runtime.GOOS, home, grok.Home(), appdir.Getenv("GROK_BIN_DIR"), path) {
		if grok.IsFile(c.Path) && (c.Own || grok.IsGrokBuild(c.Path)) {
			return c.Path
		}
	}
	return ""
}

// readGrokCredential reads the sign-in the CLI keeps in its home. magpie
// only reads it: the CLI refreshes it with a token that changes each time.
func readGrokCredential(home string) (grok.Credential, bool) {
	var all map[string]grok.Credential
	if !readJSON(filepath.Join(home, "auth.json"), &all) {
		return grok.Credential{}, false
	}
	keys := make([]string, 0, len(all))
	for k := range all {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if c := all[k]; c.Key != "" {
			return c, true
		}
	}
	return grok.Credential{}, false
}

// runCLISignIn runs an agent's own login command, hands the first link it
// prints to the window, and finishes when the command does and identity
// says who is signed in. using says whether the agent now uses that
// account; failed, when there is one, undoes what a sign-in that did not
// finish left behind. whole, when there is one, says a link has all it
// needs: one that hasn't is the start of a link the CLI wrapped, and the
// lines after it that are nothing but more of it are joined on.
func runCLISignIn(s *signInFlow, what string, env []string, using bool, failed func(), identity func() (user, plan string, ok bool), whole func(link string) bool, path string, args ...string) error {
	ctx, cancel := context.WithCancel(context.Background())
	cmd := proc.CommandContext(ctx, path, args...)
	cmd.Dir, _ = os.UserHomeDir()
	cmd.Env = netproxy.EnvWith(s.proxy, env)
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		cancel()
		return err
	}
	s.mu.Lock()
	s.stop = cancel
	s.mu.Unlock()
	got := make(chan string, 1)
	var partial struct {
		sync.Mutex
		link string
		last string // the last line it printed, which says why there's no link
	}
	noLink := func() error {
		partial.Lock()
		defer partial.Unlock()
		if partial.last != "" {
			return fmt.Errorf("%s gave no link to open: %s", what, partial.last)
		}
		return fmt.Errorf("%s gave no link to open", what)
	}
	go func() {
		rd := bufio.NewReader(out)
		sent := false
		link := ""
		send := func() {
			if !sent && link != "" {
				sent = true
				got <- link
			}
		}
		var tail []string
		for {
			raw, rerr := rd.ReadString('\n')
			line := cursor.Ansi.ReplaceAllString(strings.TrimRight(raw, "\r\n"), "")
			switch {
			case sent:
			case link == "":
				if !grok.FailedLine.MatchString(line) {
					link = cursor.LoginURL.FindString(line)
				}
			case grok.LinkRest.MatchString(strings.TrimSpace(line)) && (!whole(link) || grok.QueryRest.MatchString(strings.TrimSpace(line))):
				// a whole link takes only more of its query, not "Waiting..." printed after it
				link += strings.TrimSpace(line)
			default:
				send() // what came after it isn't more of it
			}
			// a whole link is handed on once what came with it is read,
			// so the rest of one wrapped after its last param joins too
			if whole == nil || whole(link) && rd.Buffered() == 0 {
				send()
			}
			if !sent {
				partial.Lock()
				partial.link = link
				partial.Unlock()
			}
			if strings.TrimSpace(line) != "" {
				tail = append(tail, strings.TrimSpace(line))
				partial.Lock()
				partial.last = strings.TrimSpace(line)
				partial.Unlock()
			}
			if rerr != nil {
				break
			}
		}
		send()
		if !sent {
			close(got)
		}
		err := cmd.Wait()
		cancel()
		forgetAccountCaches()
		if err == nil {
			// a second account's identity is its keeping (addGrokLogin):
			// not once the sign-in is canceled
			var user, plan string
			if s.keep(func() error {
				var ok bool
				if user, plan, ok = identity(); !ok {
					return fmt.Errorf("%s finished without an account", what)
				}
				return nil
			}) == nil {
				s.finish(SignInState{State: "done", User: user, Plan: plan, Using: using})
				return
			}
		}
		if failed != nil {
			failed()
		}
		msg := what + " didn't finish"
		if n := len(tail); n > 0 {
			msg = tail[n-1]
		}
		s.finish(SignInState{State: "failed", Error: msg})
	}()
	var u string
	select {
	case l, ok := <-got:
		if !ok {
			return noLink()
		}
		u = l
	case <-time.After(grok.LinkWait):
		// a link that never came whole is still the one there is
		partial.Lock()
		u = partial.link
		partial.Unlock()
		if u == "" {
			cancel()
			return noLink()
		}
	}
	s.mu.Lock()
	s.st.URL = u
	s.mu.Unlock()
	return nil
}

// AgentUser is who an agent is signed in to itself, as its own files say,
// for an agent whose vendor a plugin serves too; "" when not known.
func AgentUser(agent string) string {
	if agent == "grok" {
		u, _ := GrokUser(grok.Home())
		return u
	}
	return ""
}

// GrokUser is who the grok with this home is signed in to.
func GrokUser(home string) (string, bool) {
	c, ok := readGrokCredential(home)
	return c.Email, ok
}
