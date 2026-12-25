package im

import (
	"embed"
	"io/fs"
)

//go:embed ui/*
var embeddedUI embed.FS

func uiAssets() fs.FS {
	sub, err := fs.Sub(embeddedUI, "ui")
	if err != nil {
		return embeddedUI
	}
	return sub
}
