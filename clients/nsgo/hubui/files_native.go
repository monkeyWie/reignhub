//go:build !js

package hubui

import (
	"mime"
	"path/filepath"

	"github.com/nsgo-dev/nsgo/core"
)

func droppedFile(uri string) (core.File, error) {
	// Some clipboard providers supply a native path instead of a file URL.
	if filepath.IsAbs(uri) {
		return core.File{Path: uri, Name: filepath.Base(uri), MIME: mime.TypeByExtension(filepath.Ext(uri))}, nil
	}
	return core.FileFromURL(uri)
}

func releaseDroppedFiles([]string) {}
