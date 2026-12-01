// Package web embeds the optional builtin dashboard assets. The assets
// are served only when FLOWSPACE_ENABLE_WEB=true.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:assets
var assetsFS embed.FS

// Assets returns the embedded web dashboard filesystem rooted at the
// assets directory.
func Assets() (fs.FS, error) {
	return fs.Sub(assetsFS, "assets")
}
