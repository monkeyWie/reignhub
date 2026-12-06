package hubui

import (
	"os"

	"github.com/nsgo-dev/nsgo/core"
)

func openSavedDownload(cx *core.Scope, file savedDownload, folder bool, done func(error)) {
	cx.CallHost("ras.open-download", Object{"uri": file.path, "folder": folder}, func(_ any, err error) { done(err) })
}

func pickDownloadDirectory(cx *core.Scope, done func(string, error)) {
	cx.CallHostTimeout("ras.download-directory", nil, 0, func(v any, err error) { dir, _ := v.(string); done(dir, err) })
}

func saveDownloadFile(cx *core.Scope, dir, name, mime string, data []byte, done func(savedDownload, error)) {
	cache := cx.CacheDir()
	go func() {
		f, err := os.CreateTemp(cache, "rh-download-*")
		if err != nil {
			cx.Post(func() { done(savedDownload{}, err) })
			return
		}
		_, err = f.Write(data)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(f.Name())
			cx.Post(func() { done(savedDownload{}, err) })
			return
		}
		cx.Post(func() {
			cx.CallHostTimeout("ras.save-download", Object{"source": f.Name(), "name": name, "mime": mime, "directory": dir}, 0, func(v any, err error) {
				os.Remove(f.Name())
				result := object(v)
				if flag(result, "directoryExpired") {
					done(savedDownload{}, errDownloadDirectoryExpired)
					return
				}
				done(savedDownload{name: str(result, "name"), path: str(result, "uri")}, err)
			})
		})
	}()
}
