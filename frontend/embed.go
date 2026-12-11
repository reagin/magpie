// Package frontend is the admin page: a Vite app in this folder, built
// into dist and embedded in the binary. A binary built without it (dist
// holds only .gitkeep) serves no page.
package frontend

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS is the built page, index.html at its root.
func FS() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // dist is embedded: it is always there
	}
	return sub
}
