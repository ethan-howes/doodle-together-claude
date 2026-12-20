// Package web embeds the browser frontend (HTML/CSS/JS) so the server ships
// as a single binary with no external asset directory.
package web

import (
	"embed"
	"io/fs"
)

//go:embed static
var files embed.FS

// Static returns the frontend files rooted at the static directory, ready to
// hand to http.FileServerFS.
func Static() fs.FS {
	sub, err := fs.Sub(files, "static")
	if err != nil {
		// The directory is embedded at compile time; failure here is a build bug.
		panic(err)
	}
	return sub
}
