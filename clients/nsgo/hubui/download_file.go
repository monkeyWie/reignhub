//go:build !js && !android

package hubui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
)

func pickDownloadDirectory(cx *core.Scope, done func(string, error)) {
	cx.PickDirectories(core.PickDirectoriesOptions{Title: "选择下载目录", Button: "下载到这里"}, func(dirs []core.Directory, err error) {
		if err != nil || len(dirs) == 0 {
			done("", err)
			return
		}
		done(dirs[0].Path, nil)
	})
}

func saveDownloadFile(cx *core.Scope, dir, name, mime string, data []byte, done func(savedDownload, error)) {
	go func() {
		saved, err := writeDownloadFile(dir, name, data)
		var file savedDownload
		if err == nil {
			file = savedDownload{name: filepath.Base(saved), path: saved, folderLabel: filepath.Dir(saved)}
		}
		cx.Post(func() { done(file, err) })
	}()
}

func writeDownloadFile(dir, name string, data []byte) (string, error) {
	ext := filepath.Ext(name)
	for i := 0; i < 10000; i++ {
		candidate := name
		if i > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext)
		}
		dest := filepath.Join(dir, candidate)
		f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(data)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(dest)
			return "", err
		}
		return dest, nil
	}
	return "", fmt.Errorf("目录中的同名文件过多")
}
