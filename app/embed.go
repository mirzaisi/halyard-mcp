// Package app holds the window's front end (app/ui) inside the program, so
// the window loads it from memory and never from disk or a web port.
package app

import (
	"embed"
	"io/fs"
)

// The page files, named one by one. demo.js (the made-up data) and
// app/ui/tools (the checks) stay out of the program: if the window's bridge
// were missing, the page must fail to start rather than show invented drafts
// as if they were real. A new front-end file has to be added here on purpose.
//
//go:embed ui/index.html ui/halyard.css ui/text.js ui/core.js ui/art.js ui/app.js ui/start.js ui/fonts/figtree.woff2 ui/fonts/noto-sans-arabic.woff2
var files embed.FS

// Files lists what UI contains, for the window's asset handler and its test.
var Files = []string{"index.html", "halyard.css", "text.js", "core.js", "art.js", "app.js", "start.js",
	"fonts/figtree.woff2", "fonts/noto-sans-arabic.woff2"}

// UI returns the front end with index.html at its root.
func UI() fs.FS {
	sub, err := fs.Sub(files, "ui")
	if err != nil {
		panic(err) // the embed pattern above guarantees the folder
	}
	return sub
}
