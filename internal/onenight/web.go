package onenight

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var files embed.FS

func Client() fs.FS {
	f, err := fs.Sub(files, "dist")
	if err != nil {
		panic(err)
	}
	return f
}
