package web

import (
	"embed"
	"io/fs"
)

//go:embed static/*
var staticFS embed.FS

// Static returns the embedded static assets (index.html, app.js, styles.css).
func Static() fs.FS {
	return staticFS
}
