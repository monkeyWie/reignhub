package hubui

import (
	"fmt"
	"syscall/js"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

func pickDownloadDirectory(_ *core.Scope, done func(string, error)) { done("browser", nil) }

func saveDownloadFile(_ *core.Scope, _, name, mime string, data []byte, done func(savedDownload, error)) {
	err := downloadBlob(name, mime, data)
	done(savedDownload{}, err)
}

func downloadBlob(name, mime string, data []byte) (err error) {
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("浏览器下载失败：%v", e)
		}
	}()
	w := js.Global()
	b := w.Get("Uint8Array").New(len(data))
	js.CopyBytesToJS(b, data)
	blob := w.Get("Blob").New([]any{b}, map[string]any{"type": mime})
	url := w.Get("URL")
	href := url.Call("createObjectURL", blob).String()
	defer time.AfterFunc(time.Minute, func() { url.Call("revokeObjectURL", href) })
	doc := w.Get("document")
	link := doc.Call("createElement", "a")
	link.Set("download", name)
	link.Set("href", href)
	doc.Get("body").Call("appendChild", link)
	defer link.Call("remove")
	link.Call("click")
	return nil
}
