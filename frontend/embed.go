// Package frontend embeds the built Vite SPA (frontend/dist) into the control-plane binary (SEC-UI-05).
// dist holds only a .gitkeep until `make build-ui` runs; with no index.html the server serves no UI.
package frontend

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS returns the SPA files rooted at dist/ (embed.FS + fs.Sub; no directory listing is exposed by the server).
func FS() (fs.FS, error) { return fs.Sub(dist, "dist") }
