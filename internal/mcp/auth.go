package mcp

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/mcp/mcpauth"
)

// A remote server can hold several accounts: sets of headers of its own
// (Server.Accounts), laid over its Headers, and magpie's OAuth sign-ins to
// it, kept in mcpauth. The one in use is what the router reaches it with.

const maxAccountName = 60

// Account is one set of headers a server is asked with.
type Account struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Headers map[string]string `json:"headers,omitempty"`
}

// live is the server as the router reaches it: with the headers of the
// account in use laid over its own, a name either has by any case going
// to the account's.
func (s *Server) live() *Server {
	i := slices.IndexFunc(s.Accounts, func(a Account) bool { return a.ID == s.Account })
	if s.Account == "" || i < 0 {
		return s
	}
	c := *s
	c.Headers = maps.Clone(s.Headers)
	if c.Headers == nil {
		c.Headers = map[string]string{}
	}
	for k, v := range s.Accounts[i].Headers {
		for have := range c.Headers {
			if strings.EqualFold(have, k) {
				delete(c.Headers, have)
			}
		}
		c.Headers[k] = v
	}
	return &c
}

// checkAccounts cleans the accounts: a server by command has none, each
// has a name (not another's, at most maxAccountName characters) and an id,
// and the one in use is one of them.
func (s *Server) checkAccounts() error {
	if !s.Remote() {
		s.Accounts, s.Account = nil, ""
		return nil
	}
	seenName, seenID := map[string]bool{}, map[string]bool{}
	for i := range s.Accounts {
		a := &s.Accounts[i]
		a.Name = strings.TrimSpace(a.Name)
		if a.Name == "" || len([]rune(a.Name)) > maxAccountName {
			return fmt.Errorf("%s: an account's name is from 1 to %d characters", s.Name, maxAccountName)
		}
		if key := strings.ToLower(a.Name); seenName[key] {
			return fmt.Errorf("%s: two accounts are called %s", s.Name, a.Name)
		} else {
			seenName[key] = true
		}
		if a.ID == "" || seenID[a.ID] {
			return fmt.Errorf("%s: an account has no id of its own", s.Name)
		}
		seenID[a.ID] = true
		for k := range a.Headers {
			if strings.TrimSpace(k) == "" {
				delete(a.Headers, k)
			}
		}
	}
	if len(s.Accounts) == 0 {
		s.Accounts = nil
	}
	if s.Account != "" && !seenID[s.Account] {
		s.Account = ""
	}
	return nil
}

// errNotHTTP is a sign-in asked for a server not reached over streamable
// HTTP.
var errNotHTTP = errors.New("magpie signs in only to a server reached over streamable HTTP")

func init() {
	// a sign-in, or another account put in use, is another server to run
	mcpauth.Changed = func(string) {
		hubGen.Add(1)
		go hubPrune()
	}
}

// SignIn starts signing magpie in to the server called name, as the
// account label when it isn't "": the State's URL is the page to open in a
// browser, and the address it lands on can be pasted back when that
// browser is on another computer (mcpauth.State.PasteCallback).
func SignIn(ctx context.Context, name, label string) (mcpauth.State, error) {
	f, err := load()
	if err != nil {
		return mcpauth.State{}, err
	}
	s := f.server(name)
	if s == nil {
		return mcpauth.State{}, fmt.Errorf("no server called %s", name)
	}
	if s.Transport != "http" {
		return mcpauth.State{}, errNotHTTP
	}
	var app *mcpauth.App
	if s.OAuth != nil {
		app = &mcpauth.App{ClientID: s.OAuth.ClientID, ClientSecret: s.OAuth.ClientSecret, CallbackPort: s.OAuth.CallbackPort}
	}
	if label != "" {
		return mcpauth.StartAccount(ctx, s.Name, s.URL, app, label)
	}
	return mcpauth.StartWith(ctx, s.Name, s.URL, app)
}

// SignOut forgets magpie's sign-ins to the server called name.
func SignOut(name string) error { return mcpauth.SignOut(name) }

// UseSignIn puts one of magpie's sign-ins to the server in use.
func UseSignIn(name, id string) error { return mcpauth.Use(name, id) }

// RemoveSignIn forgets one of magpie's sign-ins to the server.
func RemoveSignIn(name, id string) error { return mcpauth.RemoveAccount(name, id) }
