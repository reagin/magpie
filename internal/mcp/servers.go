// Package mcp is the MCP router: the MCP servers the user adds, served to
// every client of the gateway as one server's tools at
// gateway.HubMCPAll. The gateway lists their tools and hands each call to
// the server it is of (gateway/hub_mcp.go); the servers are run and
// reached here (hub.go), each one connected to once for every client:
//
//   - a command is started for its first call, or to list its tools when
//     they were never listed (they are kept from the last list, cards.go),
//     and ended once no call has used it for hubIdle (or its own
//     IdleTimeout; never with KeepAlive);
//   - a server that fails to start or to list is left alone a while
//     (hubBackoff), its tools listed as it last listed them;
//   - a URL is reached over streamable HTTP, with magpie's OAuth sign-in
//     to it when it asks for one (signin.go), or over its event stream
//     (SSE).
//
// The servers are kept in mcp.json, beside providers.json.
package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/platform/capre"
	"github.com/yetone/magpie/internal/platform/edit"
	"github.com/yetone/magpie/internal/platform/filememo"
	"github.com/yetone/magpie/internal/settings"
)

// Server is one MCP server of the router.
type Server struct {
	Name string `json:"name"`
	// Transport is stdio for a command, http (streamable) or sse for a URL.
	Transport string            `json:"transport"`
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	// DisabledTools are the server's tools the router leaves out, by the
	// names the server gives them.
	DisabledTools []string `json:"disabledTools,omitempty"`
	// OAuth is an OAuth app of the user's own that magpie signs in to the
	// server as, for one whose sign-in doesn't let magpie register itself.
	OAuth *OAuthApp `json:"oauth,omitempty"`
	// Accounts are further sets of headers for the server, each laid over
	// Headers, and Account is the one in use ("" for Headers as they are).
	// magpie's own OAuth sign-ins to the server have their accounts in
	// mcpauth.
	Accounts []Account `json:"accounts,omitempty"`
	Account  string    `json:"account,omitempty"`
	// CallTimeout is the seconds a call of one of the server's tools may
	// take, 0 for the router's own (gateway.HubCallWait).
	CallTimeout int `json:"callTimeout,omitempty"`
	// IdleTimeout is the seconds a command is kept with no call before it
	// is ended, 0 for hubIdle; KeepAlive keeps it until magpie stops or
	// the server is edited.
	IdleTimeout int  `json:"idleTimeout,omitempty"`
	KeepAlive   bool `json:"keepAlive,omitempty"`
	// Off leaves the server out of the router without removing it.
	Off bool `json:"off,omitempty"`
	// Note is the user's own word on what the server is for.
	Note string `json:"note,omitempty"`
}

// OAuthApp is an OAuth app made with a server's vendor.
type OAuthApp struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret,omitempty"`
	// CallbackPort is the port of the callback URL the app was made with;
	// 0 for one made with http://localhost/callback, which takes any.
	CallbackPort int `json:"callbackPort,omitempty"`
}

// Remote reports whether the server is reached by URL.
func (s *Server) Remote() bool { return s.Transport == "http" || s.Transport == "sse" }

// callWait is how long the router waits for a call of one of s's tools:
// its CallTimeout, 0 for the router's own.
func (s *Server) callWait() time.Duration {
	return time.Duration(s.CallTimeout) * time.Second
}

// idleFor is how long a command is kept with no call: its own
// IdleTimeout, else def; 0 with KeepAlive, which is never ended for it.
func (s *Server) idleFor(def time.Duration) time.Duration {
	switch {
	case s.KeepAlive:
		return 0
	case s.IdleTimeout > 0:
		return time.Duration(s.IdleTimeout) * time.Second
	}
	return def
}

// maxTimeout is the longest timeout a server is given: a day.
const maxTimeout = 86400

// maxNote is the longest note a server keeps, in characters.
const maxNote = 500

var nameRe = capre.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`, 64)

// check tidies s and says what is wrong with it.
func (s *Server) check() error {
	if !nameRe.MatchString(s.Name) {
		return fmt.Errorf("server name %q: use letters, digits, - and _ only", s.Name)
	}
	s.Command, s.URL = strings.TrimSpace(s.Command), strings.TrimSpace(s.URL)
	switch s.Transport {
	case "stdio":
		if s.Command == "" {
			return fmt.Errorf("%s: a command is needed", s.Name)
		}
		s.URL, s.Headers, s.OAuth = "", nil, nil
	case "http", "sse":
		if !strings.HasPrefix(s.URL, "http://") && !strings.HasPrefix(s.URL, "https://") {
			return fmt.Errorf("%s: the URL has to start with http:// or https://", s.Name)
		}
		s.Command, s.Args, s.Env = "", nil, nil
	default:
		return fmt.Errorf("%s: unknown transport %q", s.Name, s.Transport)
	}
	// magpie signs in only to a streamable HTTP server
	if s.Transport != "http" {
		s.OAuth = nil
	} else if s.OAuth != nil {
		a := *s.OAuth
		a.ClientID, a.ClientSecret = strings.TrimSpace(a.ClientID), strings.TrimSpace(a.ClientSecret)
		if a.CallbackPort < 0 || a.CallbackPort > 65535 {
			return fmt.Errorf("%s: the callback port has to be from 1 to 65535", s.Name)
		}
		s.OAuth = &a
		if a.ClientID == "" {
			if a.ClientSecret != "" || a.CallbackPort != 0 {
				return fmt.Errorf("%s: the OAuth app needs its client ID", s.Name)
			}
			s.OAuth = nil
		}
	}
	s.Note = strings.TrimSpace(s.Note)
	if len([]rune(s.Note)) > maxNote {
		return fmt.Errorf("%s: the note is longer than %d characters", s.Name, maxNote)
	}
	if s.IdleTimeout < 0 || s.IdleTimeout > maxTimeout {
		return fmt.Errorf("%s: the idle timeout is between 0 (magpie's own) and %d seconds", s.Name, maxTimeout)
	}
	if s.CallTimeout < 0 || s.CallTimeout > maxTimeout {
		return fmt.Errorf("%s: the call timeout is between 0 (magpie's own) and %d seconds", s.Name, maxTimeout)
	}
	for k := range s.Env {
		if strings.TrimSpace(k) == "" {
			delete(s.Env, k)
		}
	}
	for k := range s.Headers {
		if strings.TrimSpace(k) == "" {
			delete(s.Headers, k)
		}
	}
	return s.checkAccounts()
}

// ---- mcp.json --------------------------------------------------------------

// file is mcp.json.
type file struct {
	Servers []*Server `json:"servers"`
}

// Path is mcp.json, where the router's servers are kept.
func Path() string { return filepath.Join(settings.Dir(), "mcp.json") }

// mu keeps a change of mcp.json one at a time.
var mu sync.Mutex

// load reads mcp.json; with none yet, the servers of the desktop app's
// library.json, which kept them before, are taken from it once.
func load() (*file, error) {
	b, err := edit.Read(Path())
	if err != nil {
		return nil, err
	}
	if b == nil {
		return fromLibrary()
	}
	var f file
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", Path(), err)
	}
	return &f, nil
}

// fromLibrary is the servers library.json kept, a server turned off there
// off here too. A library.json that isn't there, or can't be read, gives
// none.
func fromLibrary() (*file, error) {
	b, err := os.ReadFile(filepath.Join(settings.Dir(), "library.json"))
	if err != nil {
		return &file{}, nil
	}
	var l struct {
		MCP []struct {
			Server
			Hidden bool `json:"hidden"`
		} `json:"mcp"`
	}
	if json.Unmarshal(b, &l) != nil {
		return &file{}, nil
	}
	f := &file{}
	for _, s := range l.MCP {
		c := s.Server
		c.Off = s.Hidden
		if c.check() == nil {
			f.Servers = append(f.Servers, &c)
		}
	}
	return f, nil
}

// loaded is mcp.json as load reads it, parsed once until the file
// changes (filememo), for a look that changes nothing: the router asks it
// several times for each request. What it returns is shared: the caller
// must not change it.
func loaded() (*file, error) {
	f, err := filememo.Read("mcp-servers", Path(), func(b []byte) (*file, error) {
		var f file
		if err := json.Unmarshal(edit.TrimBOM(b), &f); err != nil {
			return nil, fmt.Errorf("%s: %w", Path(), err)
		}
		return &f, nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return fromLibrary()
	}
	return f, err
}

func save(f *file) error {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if err := edit.WriteAtomic(Path(), append(b, '\n')); err != nil {
		return err
	}
	hubGen.Add(1)
	go hubPrune()
	return nil
}

// change applies fn to mcp.json and saves it.
func change(fn func(f *file) error) error {
	mu.Lock()
	defer mu.Unlock()
	f, err := load()
	if err != nil {
		return err
	}
	if err := fn(f); err != nil {
		return err
	}
	return save(f)
}

// server is the server called name in f, nil when there is none.
func (f *file) server(name string) *Server {
	for _, s := range f.Servers {
		if s.Name == name {
			return s
		}
	}
	return nil
}

// List is the router's servers, in mcp.json's order.
func List() ([]Server, error) {
	f, err := load()
	if err != nil {
		return nil, err
	}
	out := make([]Server, len(f.Servers))
	for i, s := range f.Servers {
		out[i] = *s
	}
	return out, nil
}

// Put adds s, or replaces the server of its name.
func Put(s Server) error {
	if err := s.check(); err != nil {
		return err
	}
	return change(func(f *file) error {
		if i := slices.IndexFunc(f.Servers, func(o *Server) bool { return o.Name == s.Name }); i >= 0 {
			f.Servers[i] = &s
		} else {
			f.Servers = append(f.Servers, &s)
		}
		return nil
	})
}

// Remove takes the server called name out of the router.
func Remove(name string) error {
	return change(func(f *file) error {
		n := len(f.Servers)
		f.Servers = slices.DeleteFunc(f.Servers, func(s *Server) bool { return s.Name == name })
		if len(f.Servers) == n {
			return fmt.Errorf("no server called %s", name)
		}
		return nil
	})
}

// SetToolOn turns the tool of the server called name on or off in the
// router, as the one change made to mcp.json: two tools switched at once
// both hold, where the page writing the server whole, as it last read it,
// lost the first.
func SetToolOn(name, tool string, on bool) error {
	if strings.TrimSpace(tool) == "" {
		return errors.New("which tool to turn on or off is missing")
	}
	return change(func(f *file) error {
		s := f.server(name)
		if s == nil {
			return fmt.Errorf("no server called %s", name)
		}
		off := slices.DeleteFunc(slices.Clone(s.DisabledTools), func(t string) bool { return t == tool })
		if !on {
			off = append(off, tool)
		}
		if len(off) == 0 {
			off = nil
		}
		s.DisabledTools = off
		return nil
	})
}

// Order puts the servers in the order names gives; those it leaves out
// keep theirs, after them.
func Order(names []string) error {
	return change(func(f *file) error {
		at := map[string]int{}
		for i, n := range names {
			at[n] = i
		}
		slices.SortStableFunc(f.Servers, func(a, b *Server) int {
			i, iok := at[a.Name]
			j, jok := at[b.Name]
			switch {
			case iok && jok:
				return i - j
			case iok:
				return -1
			case jok:
				return 1
			}
			return 0
		})
		return nil
	})
}

// errNoServer is a call for a server the router doesn't have.
var errNoServer = errors.New("it isn't one of the MCP router's servers")

// Relayed is the server called name as the relay (/mcp/<name>) gives it,
// as mcp.json has it now.
func Relayed(name string) (mcpserver.RelayedServer, bool) {
	f, err := loaded()
	if err != nil {
		return mcpserver.RelayedServer{}, false
	}
	s := f.server(name)
	if s == nil {
		return mcpserver.RelayedServer{}, false
	}
	return mcpserver.RelayedServer{URL: s.URL, HTTP: s.Transport == "http", Off: s.Off, Disabled: slices.Clone(s.DisabledTools)}, true
}
