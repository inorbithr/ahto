// Package webui holds the web app (ui/app) that `ahto serve` answers at "/".
//
// scripts/build.sh copies ui/app/dist into dist/ here before it compiles, when that build
// exists, so a release binary carries the web app. A build without it (go build, go test)
// has only the placeholder and FS reports no app.
package webui

import (
	"embed"
	"io/fs"
)

// all: keeps the files whose names start with "_" or ".", which a Vite build can make.
//
//go:embed all:dist
var files embed.FS

// FS returns the built web app and true, or nil and false when this build has none (no
// index.html).
func FS() (fs.FS, bool) {
	sub, err := fs.Sub(files, "dist")
	if err != nil {
		return nil, false
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return nil, false
	}
	return sub, true
}
