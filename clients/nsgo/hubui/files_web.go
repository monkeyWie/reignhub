//go:build js && wasm

package hubui

import (
	"errors"
	"strings"
	"syscall/js"

	"github.com/nsgo-dev/nsgo/core"
)

func droppedFile(uri string) (core.File, error) {
	if !strings.HasPrefix(uri, "blob:") {
		return core.File{}, errors.New("仅接受拖入的本地文件")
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
