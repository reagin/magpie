// magpie gateway: the gateway alone, served in a container. The commands
// live in internal/server; this is only where the binary starts.
package main

import (
	_ "embed"

	"github.com/yetone/magpie/internal/notices"
	"github.com/yetone/magpie/internal/server"
	// the built-in plugins, registered with the runtime (internal/pluginrt)
	_ "github.com/yetone/magpie/plugins/all"
	// the MCP router's servers (gateway.MCPHub)
	_ "github.com/yetone/magpie/internal/library"
)

// version is set at build time: -ldflags "-X main.version=…".
var version = "dev"

// the notices of what is compiled into every build (moejs's Intl data and
// code), carried by the binary itself
//
//go:embed THIRD_PARTY_NOTICES
var thirdParty string

func main() {
	notices.Text = thirdParty
	server.Main(version)
}
