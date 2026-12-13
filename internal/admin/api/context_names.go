package api

import (
	"github.com/yetone/magpie/internal/usage"
	"github.com/yetone/magpie/internal/usage/clients"
)

// ctxName is an agent as the page draws it (usage.AgentName): Claude Code
// and its logo for claude.
type ctxName struct {
	Name string `json:"name"`
	Icon string `json:"icon,omitempty"`
}

// ctxNamedJSON is the Context page's answer with the name and logo of each
// agent it lists, the page having no other table of them.
type ctxNamedJSON struct {
	ctxJSON
	Names map[string]ctxName `json:"names"`
}

func namedContext(out ctxJSON) ctxNamedJSON {
	names := map[string]ctxName{}
	name := func(id string) {
		if _, ok := names[id]; !ok && id != scriptsAgent {
			names[id] = ctxName{Name: usage.AgentName(id), Icon: clients.Icon(id)}
		}
	}
	for _, a := range out.Agents {
		name(a.Agent)
	}
	for _, s := range out.Sessions {
		name(s.Agent)
	}
	return ctxNamedJSON{ctxJSON: out, Names: names}
}
