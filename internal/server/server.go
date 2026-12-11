// Package server is the gateway fork's entry point: it serves the gateway
// in a container, set up from the environment, and answers the helper
// commands the gateway starts as child processes of this binary.
package server

import (
	"fmt"
	"os"

	"github.com/yetone/magpie/internal/bridge/claudetui"
	"github.com/yetone/magpie/internal/bridge/tuihelper"
	"github.com/yetone/magpie/internal/bridge/tuitools"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/mcp/coderun"
	"github.com/yetone/magpie/internal/platform/appdir"
	"github.com/yetone/magpie/internal/platform/netproxy"
	"github.com/yetone/magpie/internal/platform/notices"
	"github.com/yetone/magpie/internal/platform/proc"
	"github.com/yetone/magpie/internal/platform/termsafe"
	"github.com/yetone/magpie/internal/plugin"
	"github.com/yetone/magpie/internal/provider/claude"
	"github.com/yetone/magpie/internal/usage/sessions"
)

const helpText = `magpie gateway

  magpie [serve]      serve the gateway, set up by the environment (see config.go)
  magpie healthcheck  exit 0 while the gateway answers
  magpie install <claude-code|cursor>
                      download or update the CLI a subscription runs through
                      into magpie's runtime folder
  magpie version      print the version
  magpie licenses     print the third-party notices
`

// Main runs the command in os.Args and exits with its status.
func Main(version string) {
	if coderun.Helping() {
		os.Exit(coderun.Main())
	}
	if claude.TookOpenedURL(os.Args[1:]) {
		// Claude Code, signing in for magpie, handed over the page to open
		return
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
	case "install":
		return installCmd(args)
	}
	if err := configure(); err != nil {
		return err
	}
	if cmd == "healthcheck" {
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
	// Claude subscription bridge's Claude Code and its tools
	case tuihelper.Command:
		return tuihelper.Run(args)
	case tuitools.Command, claudetui.MCPCommand:
		return tuitools.RunMCP(args)
	case claudetui.Command:
		return claudetui.Run(args)
	case claudetui.StatusCommand:
		return claudetui.RunStatus(args)
	}
	return fmt.Errorf("unknown command %q\n\n%s", cmd, helpText)
}
