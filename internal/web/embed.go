// Package web embeds the built Vue frontend (web/dist) into the hub binary.
package web

import (
	"embed"
	"io/fs"
)

// dist is populated by `pnpm build` in web/ before running `go build`.
// A checked-in placeholder keeps `go build` working before the first build.
//
//go:embed all:dist
var dist embed.FS

// Assets returns the embedded frontend rooted at dist/.
func Assets() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}
