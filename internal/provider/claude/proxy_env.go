package claude

import (
	"path/filepath"
	"sync"

	"github.com/yetone/magpie/internal/platform/appdir"
)

// ProxyAddr are the keys Claude Code takes its proxy from (Node's
// and Bun's, each in both cases); one the user set says the route is
// theirs.
var ProxyAddr = []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"}

// ProxyWrites are the keys magpie writes the account's proxy to.
var ProxyWrites = []string{"HTTPS_PROXY", "HTTP_PROXY"}

// NoProxy keeps loopback off the proxy: magpie's gateway, and an
// MCP server on this machine, are reached straight.
const NoProxy = "localhost,127.0.0.1,::1"

var ProxyEnvMu sync.Mutex

func SettingsFile() string { return filepath.Join(appdir.ClaudeDir(), "settings.json") }
