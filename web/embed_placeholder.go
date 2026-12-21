//go:build !console

package web

import (
	"embed"
	"io/fs"
)

//go:embed placeholder
var placeholderFS embed.FS

// Assets returns the placeholder console shown when the binary was built
// without the "console" build tag (no frontend bundle embedded).
func Assets() fs.FS {
	sub, err := fs.Sub(placeholderFS, "placeholder")
	if err != nil {
		panic(err)
	}
	return sub
}
