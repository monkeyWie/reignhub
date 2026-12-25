//go:build js && wasm

package hubui

import (
	"errors"
	"strings"
	"syscall/js"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
)

func droppedFile(uri string) (core.File, error) {
	if !strings.HasPrefix(uri, "blob:") {
		return core.File{}, errors.New(locales.Current().OnlyLocalFileDrops())
	}
	return core.FileFromURL(uri)
}

func releaseDroppedFiles(uris []string) {
	for _, uri := range uris {
		if strings.HasPrefix(uri, "blob:") {
			raw, _, _ := strings.Cut(uri, "#")
			js.Global().Get("URL").Call("revokeObjectURL", raw)
		}
	}
}
