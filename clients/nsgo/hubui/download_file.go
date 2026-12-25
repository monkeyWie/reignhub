//go:build !js && !android

package hubui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
)

func pickDownloadDirectory(cx *core.Scope, done func(string, error)) {
	l := locales.For(cx)
	cx.PickDirectories(core.PickDirectoriesOptions{Title: l.ChooseDownloadDir(), Button: l.ChooseDownloadDirButton()}, func(dirs []core.Directory, err error) {
		if err != nil || len(dirs) == 0 {
			done("", err)
			return
		}
		done(dirs[0].Path, nil)
	})
}

func downloadStageDirectory(_ *core.Scope, dir string) string { return dir }

func saveDownloadFile(cx *core.Scope, dir, name, mime string, tmp *downloadTemp, done func(savedDownload, error)) {
	go func() {
		saved, err := publishDownloadFile(dir, name, tmp.Name())
		tmp.remove()
		var file savedDownload
		if err == nil {
			file = savedDownload{name: filepath.Base(saved), path: saved, folderLabel: filepath.Dir(saved)}
		}
		cx.Post(func() { done(file, err) })
	}()
}

func publishDownloadFile(dir, name, source string) (string, error) {
	ext := filepath.Ext(name)
	for i := 0; i < 10000; i++ {
		candidate := name
		if i > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext)
		}
		dest := filepath.Join(dir, candidate)
		// A hard link publishes the verified file atomically without
		// replacing an existing name. Some removable volumes require a copy.
		if err := os.Link(source, dest); err == nil {
			return dest, nil
		} else if errors.Is(err, os.ErrExist) {
			continue
		}
		f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		in, err := os.Open(source)
		if err == nil {
			_, err = io.Copy(f, in)
			in.Close()
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(dest)
			return "", err
		}
		return dest, nil
	}
	return "", fmt.Errorf("%s", locales.Current().TooManySameNameFiles())
}
