// Package web holds the prebuilt UI, embedded so users never need Node
package web

//go:generate sh -c "cd ui && npm ci && npm run build"

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Files is the built UI: index.html and assets/
func Files() fs.FS {
	sub, _ := fs.Sub(dist, "dist")
	return sub
}
