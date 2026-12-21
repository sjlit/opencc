//go:build console

package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var consoleFS embed.FS

// Assets returns the embedded Vite build output. The build tag "console" is
// set by `make release` after `make web-build` has produced web/dist.
func Assets() fs.FS {
	sub, err := fs.Sub(consoleFS, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}
