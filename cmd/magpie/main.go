// magpie gateway: the gateway alone, served in a container. The commands
// live in internal/server; this is only where the binary starts.
package main

import "github.com/yetone/magpie/internal/server"

// version is set at build time: -ldflags "-X main.version=…", the
// commit's hash in the image (Dockerfile); "local" is a build from source
// by hand.
var version = "local"

func main() { server.Main(version) }
