// Package server is the gateway fork's entry point: it serves the gateway
// in a container, set up from the environment, and answers the helper
// commands the gateway starts as child processes of this binary.
package server

import (
	"errors"
	"fmt"
	"os"

	"github.com/yetone/magpie/internal/appdir"
	"github.com/yetone/magpie/internal/browsermcp"
	"github.com/yetone/magpie/internal/claudetui"
	"github.com/yetone/magpie/internal/coderun"
	"github.com/yetone/magpie/internal/codexrelay"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/imagemcp"
	"github.com/yetone/magpie/internal/netproxy"
	"github.com/yetone/magpie/internal/notices"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/proc"
	"github.com/yetone/magpie/internal/sessions"
	"github.com/yetone/magpie/internal/termsafe"
	"github.com/yetone/magpie/internal/tuihelper"
	"github.com/yetone/magpie/internal/tuitools"
)

const helpText = `magpie gateway

  magpie [serve]      serve the gateway (configured by environment variables)
  magpie healthcheck  exit 0 while the gateway answers
  magpie version      print the version
  magpie licenses     print the third-party notices
`

// Main runs the command in os.Args and exits with its status.
func Main(version string) {
	if coderun.Helping() {
		os.Exit(coderun.Main())
	}
	gateway.Version = version
	plugin.MagpieVersion = version
	err := run(version, os.Args[1:])
	proc.EndProbes()
	sessions.Saved()
	if err != nil {
		if msg := err.Error(); msg != "" {
			fmt.Fprintln(os.Stderr, "magpie:", termsafe.Text(msg))
		}
		os.Exit(1)
	}
}

func run(version string, args []string) error {
	cmd := ""
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	// what needs no config folder
	switch cmd {
	case "-v", "--version", "version":
		fmt.Println("magpie", version)
		return nil
	case "-h", "--help", "help":
		fmt.Print(helpText)
		return nil
	case "licenses":
		fmt.Print(notices.Text)
		return nil
	case "healthcheck":
		return healthcheck()
	}
	ignored, err := appdir.CheckEnv()
	if err != nil {
		return err
	}
	for _, v := range ignored {
		fmt.Fprintf(os.Stderr, "magpie: ignoring %s: not an absolute path\n", v)
	}
	netproxy.Install()
	switch cmd {
	case "", "serve":
		if len(args) > 0 {
			return fmt.Errorf("serve takes no arguments; it is configured by environment variables")
		}
		return serve(version)
	// the helpers the gateway runs as child processes of this binary: the
	// Claude subscription bridge's Claude Code and its tools, and the MCP
	// servers of magpie's own tools behind the MCP router
	case tuihelper.Command:
		return tuihelper.Run(args)
	case tuitools.Command, claudetui.MCPCommand:
		return tuitools.RunMCP(args)
	case claudetui.Command:
		return claudetui.Run(args)
	case claudetui.StatusCommand:
		return claudetui.RunStatus(args)
	case codexrelay.Command:
		return codexrelay.Main(args, gateway.CodexRelay())
	case "mcp":
		return mcpServer(args)
	}
	return fmt.Errorf("unknown command %q\n\n%s", cmd, helpText)
}

// mcpServer runs one of magpie's own MCP servers over stdio.
func mcpServer(args []string) error {
	if len(args) == 0 {
		return errors.New("mcp: name a server: image, search or vision")
	}
	switch args[0] {
	case "image":
		return imagemcp.Run(args[1:])
	case "search":
		return browsermcp.RunSearch(args[1:])
	case "vision":
		return browsermcp.RunVision(args[1:])
	}
	return fmt.Errorf("mcp: unknown server %q", args[0])
}
