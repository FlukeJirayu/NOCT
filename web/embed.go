//go:build embed

// Package web holds the built SvelteKit app. Release builds use -tags embed after
// `pnpm build`; without the tag the binary serves the API only (dev uses Vite).
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:build
var files embed.FS

// FS returns the built app rooted at build/.
func FS() fs.FS {
	sub, err := fs.Sub(files, "build")
	if err != nil {
		panic(err) // the embed pattern guarantees the directory
	}
	return sub
}
