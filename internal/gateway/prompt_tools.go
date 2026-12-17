package gateway

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/yetone/magpie/internal/gateway/fastjson"
	"github.com/yetone/magpie/internal/platform/lazyre"
)

var (
	// the tools that read a file, and where they take its path
	readTools = map[string]bool{"Read": true, "read": true, "read_file": true, "ReadFile": true, "view": true,
		"View": true, "NotebookRead": true, "readFile": true, "open_file": true, "cat": true}
	pathKeys  = []string{"file_path", "path", "filePath", "target_file", "notebook_path", "file", "filename", "uri"}
	cmdOfExec = lazyre.New(`\bcmd\s*:\s*"((?:[^"\\]|\\.)*)"`)
	toolOfJS  = lazyre.New(`\btools\.(\w+)\s*\(`)
	readCmds  = map[string]bool{"cat": true, "head": true, "tail": true, "nl": true, "bat": true, "less": true, "more": true}
)

// filesOfCommand is the files a shell command reads, when all it does is
// read files: cat, head, tail, nl, bat, sed -n.
func filesOfCommand(cmd string) []string {
	cmd = strings.TrimSpace(cmd)
	// bash -lc "…", as Codex sends its shell tool's
	for _, pre := range []string{"bash -lc ", "bash -c ", "sh -c ", "zsh -lc "} {
		if strings.HasPrefix(cmd, pre) {
			cmd = strings.Trim(strings.TrimSpace(cmd[len(pre):]), `"'`)
		}
	}
	if strings.ContainsAny(cmd, "|;&><`$") {
		// a pipeline or more than one command: not a plain read; but
		// "cd dir && cat x" still is
		if i := strings.Index(cmd, "&&"); i >= 0 && strings.HasPrefix(cmd, "cd ") && !strings.ContainsAny(cmd[i+2:], "|;&><`$") {
			cmd = strings.TrimSpace(cmd[i+2:])
		} else {
			return nil
		}
	}
	f := strings.Fields(cmd)
	if len(f) < 2 {
		return nil
	}
	sed := f[0] == "sed" && slices.Contains(f, "-n")
	if !readCmds[f[0]] && !sed {
		return nil
	}
	var files []string
	for i := 1; i < len(f); i++ {
		a := strings.Trim(f[i], `"'`)
		if strings.HasPrefix(a, "-") {
			if (a == "-n" || a == "-c") && !sed && i+1 < len(f) {
				i++ // head -n 40
			}
			continue
		}
		if sed && strings.HasSuffix(a, "p") && strings.ContainsAny(a, "0123456789,") && !strings.Contains(a, "/") && !strings.Contains(a, ".") {
			continue // sed -n 1,80p
		}
		if _, err := strconv.Atoi(a); err == nil {
			continue
		}
		files = append(files, a)
	}
	return files
}

// callOf reads what a tool call does from its name and input: the files
// it reads, and the name its results go by.
func callOf(name string, input []byte) toolCall {
	c := toolCall{name: name}
	trimmed := fastjson.Trim(input)
	if len(trimmed) > 0 && trimmed[0] == '{' && (fastjson.InHeld(trimmed) || fastjson.Valid(trimmed)) {
		read := readTools[name]
		var pathVals [8][]byte
		var cmdRaw, cmdShortRaw []byte
		fastjson.EachMember(trimmed, func(k, v []byte) bool {
			if read {
				for i, pk := range pathKeys {
					if fastjson.KeyIs(k, pk) {
						pathVals[i] = v
						return true
					}
				}
			}
			switch {
			case fastjson.KeyIs(k, "command"):
				cmdRaw = v
			case fastjson.KeyIs(k, "cmd"):
				cmdShortRaw = v
			}
			return true
		})
		if read {
			for _, v := range pathVals {
				if len(v) > 2 && v[0] == '"' {
					if s, ok := fastjson.Unquote(v); ok && s != "" {
						c.files = []string{s}
						return c
					}
				}
			}
		}
		var cmd string
		if len(cmdRaw) > 2 && cmdRaw[0] == '"' {
			cmd, _ = fastjson.Unquote(cmdRaw)
		}
		if cmd == "" && len(cmdShortRaw) > 2 && cmdShortRaw[0] == '"' {
			cmd, _ = fastjson.Unquote(cmdShortRaw)
		}
		if cmd == "" && len(cmdRaw) > 0 && cmdRaw[0] == '[' {
			var argv []string
			if fastjson.DecodeView(cmdRaw, &argv) == nil {
				cmd = strings.Join(argv, " ")
			}
		}
		if cmd != "" {
			c.files = filesOfCommand(cmd)
		}
		return c
	}
	var args map[string]json.RawMessage
	_ = fastjson.DecodeView(input, &args)
	if args == nil {
		// Codex's exec takes JavaScript: text(await tools.exec_command({cmd:"cat x"}))
		s := string(input)
		if m := toolOfJS.FindStringSubmatch(s); m != nil {
			c.name = m[1]
		}
		var cmd string
		if m := cmdOfExec.FindStringSubmatch(s); m != nil {
			cmd, _ = strconv.Unquote(`"` + m[1] + `"`)
		}
		if cmd != "" {
			c.files = filesOfCommand(cmd)
		}
	}
	return c
}

// result adds what a tool answered: the files it read, or its output.
func (b *promptBuilder) result(callID string, tokens int, pc PromptPiece) {
	c, ok := b.calls[callID]
	if !ok {
		c.name = "tool"
	}
	if pc.Name == "" {
		pc.Name = c.name
	}
	// read for its text, it goes on in its turn too, after the call it
	// answers, so a turn reads as it went; counted only as the tools'
	// (PartResults, PartFiles), not again as the conversation's
	if b.keep && b.turn > 0 {
		k := PartChat + "\x00" + itemKey("turn", strconv.Itoa(b.turn))
		b.pieces[k] = append(b.pieces[k], pc)
	}
	if len(c.files) > 0 {
		each := tokens / len(c.files)
		for i, f := range c.files {
			n := each
			if i == 0 {
				n += tokens - each*len(c.files)
			}
			tag := "read"
			if !readTools[c.name] {
				tag = "shell"
			}
			b.again = i > 0
			b.add(PartFiles, f, tag, n, pc)
		}
		b.again = false
		return
	}
	b.add(PartResults, c.name, "result", tokens, pc)
}

// tool adds a tool definition: an MCP server's tools as one.
func (b *promptBuilder) tool(name string, tokens int, def []byte) {
	pc := rawPiece("tool", name, def)
	if strings.HasPrefix(name, "mcp__") {
		rest := strings.TrimPrefix(name, "mcp__")
		server := rest
		if i := strings.Index(rest, "__"); i > 0 {
			server = rest[:i]
		}
		b.add(PartTools, server, "mcp", tokens, pc)
		return
	}
	b.add(PartTools, name, "", tokens, pc)
}
