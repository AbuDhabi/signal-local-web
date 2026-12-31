package web

import (
	"embed"
	"io/fs"
)

//go:embed static
var staticFS embed.FS

// Static returns the embedded static assets (index.html, styles.css,
// js/*.js ES modules).
func Static() fs.FS {
	return staticFS
}
