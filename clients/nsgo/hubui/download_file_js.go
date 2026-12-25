package hubui

import (
	"crypto/rand"
	"fmt"
	"syscall/js"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/browserclient"
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
)

func pickDownloadDirectory(_ *core.Scope, done func(string, error)) { done("browser", nil) }
func downloadStageDirectory(_ *core.Scope, _ string) string         { return "" }

type downloadTemp struct {
	dir, file, writer, blob js.Value
	parts                   []any
}

func browserDownloadError(err *error) {
	if v := recover(); v != nil {
		*err = fmt.Errorf("%s", locales.Current().BrowserDownloadFailed(fmt.Sprint(v)))
	}
}

// Keep large files on disk in origin-private storage. Browsers without a
// writable file system can still compose a Blob from immutable Blob parts.
func newDownloadTemp(_ string) (_ *downloadTemp, err error) {
	defer browserDownloadError(&err)
	f := &downloadTemp{}
	storage := js.Global().Get("navigator").Get("storage")
	if !storage.Truthy() || !storage.Get("getDirectory").Truthy() {
		return f, nil
	}
	f.dir, err = browserclient.Await(storage.Call("getDirectory"))
	if err != nil {
		return f, nil
	}
	f.file, err = browserclient.Await(f.dir.Call("getFileHandle", "rh-download-"+rand.Text(), map[string]any{"create": true}))
	if err != nil {
		return nil, err
	}
	if !f.file.Get("createWritable").Truthy() {
		f.remove()
		return &downloadTemp{}, nil
	}
	f.writer, err = browserclient.Await(f.file.Call("createWritable"))
	if err != nil {
		f.remove()
		return nil, err
	}
	return f, nil
}

func (f *downloadTemp) Write(data []byte) (_ int, err error) {
	defer browserDownloadError(&err)
	b := js.Global().Get("Uint8Array").New(len(data))
	js.CopyBytesToJS(b, data)
	if f.writer.Truthy() {
		if _, err = browserclient.Await(f.writer.Call("write", b)); err != nil {
			return 0, err
		}
	} else {
		f.parts = append(f.parts, js.Global().Get("Blob").New([]any{b}))
	}
	return len(data), nil
}

func (f *downloadTemp) close() (err error) {
	defer browserDownloadError(&err)
	if !f.writer.Truthy() {
		f.blob = js.Global().Get("Blob").New(f.parts)
		f.parts = nil
		return nil
	}
	if _, err = browserclient.Await(f.writer.Call("close")); err != nil {
		return err
	}
	f.writer = js.Undefined()
	f.blob, err = browserclient.Await(f.file.Call("getFile"))
	return err
}

func (f *downloadTemp) remove() {
	var err error
	defer browserDownloadError(&err)
	if f.writer.Truthy() {
		_, _ = browserclient.Await(f.writer.Call("abort"))
	}
	if f.file.Truthy() {
		_, _ = browserclient.Await(f.dir.Call("removeEntry", f.file.Get("name")))
	}
}

func saveDownloadFile(_ *core.Scope, _, name, mime string, f *downloadTemp, done func(savedDownload, error)) {
	err := f.downloadBlob(name, mime)
	if err != nil {
		go f.remove()
	}
	done(savedDownload{}, err)
}

func (f *downloadTemp) downloadBlob(name, mime string) (err error) {
	defer browserDownloadError(&err)
	w := js.Global()
	blob := f.blob.Call("slice", 0, f.blob.Get("size"), mime)
	doc := w.Get("document")
	link := doc.Call("createElement", "a")
	link.Set("download", name)
	doc.Get("body").Call("appendChild", link)
	defer link.Call("remove")
	url := w.Get("URL")
	href := url.Call("createObjectURL", blob).String()
	defer time.AfterFunc(time.Minute, func() { url.Call("revokeObjectURL", href); f.remove() })
	link.Set("href", href)
	link.Call("click")
	return nil
}
