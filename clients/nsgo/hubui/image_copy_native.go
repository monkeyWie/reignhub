//go:build !js

package hubui

import (
	"context"
	"errors"

	"github.com/nsgo-dev/nsgo/core"
)

func writeClipboardImage(cx *core.Scope, ctx context.Context, load func() ([]byte, error), done func(error)) {
	go func() {
		data, err := load()
		cx.Post(func() {
			if ctx.Err() != nil {
				done(ctx.Err())
				return
			}
			if err != nil {
				done(err)
				return
			}
			cx.SetClipboardImage(data)
			cx.HasClipboardImage(func(ok bool) {
				if !ok {
					done(errors.New("系统剪贴板未接受这张图片"))
					return
				}
				done(nil)
			})
		})
	}()
}
