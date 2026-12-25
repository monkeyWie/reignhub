//go:build !js

package hubui

import (
	"context"
	"errors"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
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
					done(errors.New(locales.For(cx).SystemClipboardRejectedImage()))
					return
				}
				done(nil)
			})
		})
	}()
}
