package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var rawAssets embed.FS

var Assets fs.FS

func init() {
	sub, err := fs.Sub(rawAssets, "dist")
	if err != nil {
		panic(err)
	}
	Assets = sub
}
