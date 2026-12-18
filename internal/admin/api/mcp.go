package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/gateway/mcpserver"
	"github.com/yetone/magpie/internal/mcp"
	"github.com/yetone/magpie/internal/mcp/mcpauth"
	"github.com/yetone/magpie/internal/provider"
)

// mcpServerJSON is a server of the MCP router as the page reads it: its
// env values, headers and OAuth secret masked, and magpie's sign-in to it.
type mcpServerJSON struct {
	mcp.Server
	SignIn *mcpauth.Status `json:"signIn,omitempty"`
}

type mcpJSON struct {
	Servers []mcpServerJSON `json:"servers"`
	// Path is where the gateway serves the router to its clients, a
	// gateway key needed (gateway.HubMCPAll)
	Path string `json:"path"`
	// Own is whether each of magpie's own tools that needs a model is
	// listed now, by name: the router gives them beside the servers
	Own map[string]bool `json:"own"`
}

func maskedValues(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = provider.Mask(v)
	}
	return out
}

// masked is s with every secret it keeps masked: env values, headers, its
// accounts' headers and its OAuth app's secret.
func masked(s mcp.Server) mcp.Server {
	s.Env, s.Headers = maskedValues(s.Env), maskedValues(s.Headers)
	s.Accounts = slices.Clone(s.Accounts)
	for i := range s.Accounts {
		s.Accounts[i].Headers = maskedValues(s.Accounts[i].Headers)
	}
	if s.OAuth != nil {
		app := *s.OAuth
		if app.ClientSecret != "" {
			app.ClientSecret = provider.Mask(app.ClientSecret)
		}
		s.OAuth = &app
	}
	return s
}

// unmaskedValues is m as the page sent it, a value it sent back as the
// mask of the one kept being the one kept.
func unmaskedValues(m, was map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := maps.Clone(m)
	for k, v := range out {
		if old, ok := was[k]; ok && v == provider.Mask(old) {
			out[k] = old
		}
	}
	return out
}

// unmasked is in, as the page saves it, with the secrets it sent back
// masked taken from was, the server as it was kept.
func unmasked(in, was mcp.Server) mcp.Server {
	in.Env, in.Headers = unmaskedValues(in.Env, was.Env), unmaskedValues(in.Headers, was.Headers)
	for i, a := range in.Accounts {
		if j := slices.IndexFunc(was.Accounts, func(o mcp.Account) bool { return o.ID == a.ID }); j >= 0 {
			in.Accounts[i].Headers = unmaskedValues(a.Headers, was.Accounts[j].Headers)
		}
	}
	if in.OAuth != nil && was.OAuth != nil && in.OAuth.ClientSecret == provider.Mask(was.OAuth.ClientSecret) {
		in.OAuth.ClientSecret = was.OAuth.ClientSecret
	}
	return in
}

func mcpState() (mcpJSON, error) {
	list, err := mcp.List()
	if err != nil {
		return mcpJSON{}, err
	}
	out := mcpJSON{Servers: []mcpServerJSON{}, Path: mcpserver.HubAll, Own: gateway.OwnToolsOn()}
	for _, s := range list {
		j := mcpServerJSON{Server: masked(s)}
		if s.Transport == "http" {
			st := mcpauth.StatusOf(s.Name, s.URL)
			if st.SignedIn || len(st.Accounts) > 0 {
				j.SignIn = &st
			}
		}
		out.Servers = append(out.Servers, j)
	}
	return out, nil
}

func writeMCPState(rw http.ResponseWriter) {
	st, err := mcpState()
	if err != nil {
		fail(rw, err)
		return
	}
	writeJSON(rw, st)
}

func findMCP(name string) (mcp.Server, bool) {
	list, err := mcp.List()
	if err != nil {
		return mcp.Server{}, false
	}
	i := slices.IndexFunc(list, func(s mcp.Server) bool { return s.Name == name })
	if i < 0 {
		return mcp.Server{}, false
	}
	return list[i], true
}

var errNoMCPServer = errors.New("no such MCP server")

// mcpRoutes are the MCP router's servers: listed, added and edited,
// switched on and off, ordered, checked, and signed in to.
func mcpRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/mcp", func(rw http.ResponseWriter, r *http.Request) {
		writeMCPState(rw)
	})
	// a server added, or edited: From is the name it had, another being a
	// rename, and the secrets sent back masked are kept as they were
	mux.HandleFunc("POST /api/mcp/save", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Server mcp.Server `json:"server"`
			From   string     `json:"from"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		s := in.Server
		if in.From != "" {
			was, ok := findMCP(in.From)
			if !ok {
				fail(rw, errNoMCPServer)
				return
			}
			s = unmasked(s, was)
		}
		if err := mcp.Put(s); err != nil {
			fail(rw, err)
			return
		}
		if in.From != "" && in.From != s.Name {
			if err := mcp.Remove(in.From); err != nil {
				fail(rw, err)
				return
			}
			_ = mcpauth.Rename(in.From, s.Name)
			// a key held to the server is held to it by its new name
			if err := access.MoveMCPServer(in.From, s.Name); err != nil {
				fail(rw, err)
				return
			}
		}
		writeMCPState(rw)
	})
	mux.HandleFunc("POST /api/mcp/{action}", func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Name  string   `json:"name"`
			Order []string `json:"order"`
			// a tool of the server turned on or off (tool)
			Tool string `json:"tool"`
			On   bool   `json:"on"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		var err error
		switch r.PathValue("action") {
		case "remove":
			if err = mcp.Remove(in.Name); err == nil {
				_ = mcpauth.Forget(in.Name)
				// and no key keeps a claim on a server added later by
				// its name
				err = access.MoveMCPServer(in.Name, "")
			}
		case "arrange":
			err = mcp.Order(in.Order)
		case "tool":
			err = mcp.SetToolOn(in.Name, in.Tool, in.On)
		case "on", "off":
			s, ok := findMCP(in.Name)
			if !ok {
				err = errNoMCPServer
				break
			}
			s.Off = r.PathValue("action") == "off"
			err = mcp.Put(s)
		case "check":
			// connects to it as the router does and lists its tools
			s, ok := findMCP(in.Name)
			if !ok {
				fail(rw, errNoMCPServer)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
			defer cancel()
			writeJSON(rw, mcp.Check(ctx, s))
			return
		case "signin":
			// magpie's OAuth sign-in to a streamable HTTP server: the page
			// opens its URL, and pastes back where the browser ends up
			st, err := mcp.SignIn(r.Context(), in.Name, "")
			if err != nil {
				fail(rw, err)
				return
			}
			writeJSON(rw, st)
			return
		case "signout":
			err = mcp.SignOut(in.Name)
		default:
			http.NotFound(rw, r)
			return
		}
		if err != nil {
			fail(rw, err)
			return
		}
		writeMCPState(rw)
	})
	mux.HandleFunc("GET /api/mcp/signin/{id}", func(rw http.ResponseWriter, r *http.Request) {
		st, ok := mcpauth.Progress(r.PathValue("id"))
		if !ok {
			http.NotFound(rw, r)
			return
		}
		writeJSON(rw, st)
	})
	mux.HandleFunc("POST /api/mcp/signin/{id}/cancel", func(rw http.ResponseWriter, r *http.Request) {
		mcpauth.Cancel(r.PathValue("id"))
		rw.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/mcp/signin/{id}/callback", func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ URL string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := mcpauth.Submit(r.PathValue("id"), in.URL); err != nil {
			fail(rw, err)
			return
		}
		st, _ := mcpauth.Progress(r.PathValue("id"))
		writeJSON(rw, st)
	})
}
