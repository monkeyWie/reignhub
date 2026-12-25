//go:build !android

package hubui

import (
	"errors"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

func openSavedDownload(cx *core.Scope, file savedDownload, folder bool, done func(error)) {
	if folder {
		desktop.RevealFile(cx, file.path, done)
		return
	}
	cx.OpenFile(core.SharedFile{Path: file.path}, func(opened bool, err error) {
		if err == nil && !opened {
			err = errors.New(locales.For(cx).NoAppToOpenFile())
		}
		done(err)
	})
}
