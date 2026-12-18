package access

import "strings"

// A key held to some of the Library's MCP servers is held to them under
// the names they have now: a renamed server's "<server>" and
// "<server>/<tool>" move with it, and a removed server's go. Left on the
// old name, the key lost the server it was given, and kept a claim on
// whatever server was later added by that name.

// MoveMCPServer gives every key that names the MCP server from to
// instead; to "" forgets it. A key whose list names nothing else then is
// held to no server (NoMCP), not to every one, as an empty list would be.
func MoveMCPServer(from, to string) error {
	if from == "" || from == to {
		return nil
	}
	mu.Lock()
	defer mu.Unlock()
	keys, err := load()
	if err != nil {
		return err
	}
	changed := false
	for i := range keys {
		k := &keys[i]
		if len(k.MCP) == 0 {
			continue
		}
		var out []string
		moved := false
		for _, e := range k.MCP {
			server, tool, hasTool := strings.Cut(e, "/")
			if server != from {
				out = append(out, e)
				continue
			}
			moved = true
			if to == "" {
				continue
			}
			if hasTool {
				out = append(out, to+"/"+tool)
			} else {
				out = append(out, to)
			}
		}
		if !moved {
			continue
		}
		if out, err = CleanMCP(out); err != nil {
			return err
		}
		if len(out) == 0 {
			out = []string{NoMCP}
		}
		k.MCP, changed = out, true
	}
	if !changed {
		return nil
	}
	return save(keys)
}
