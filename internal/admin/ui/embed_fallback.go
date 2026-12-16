//go:build !ui

package ui

import (
	"embed"
	"io/fs"
)

//go:embed fallback
var fallback embed.FS

// assets serves a notice when the binary was built without the admin UI (go build -tags ui).
func assets() fs.FS {
	sub, err := fs.Sub(fallback, "fallback")
	if err != nil {
		panic(err)
	}
	return sub
}
