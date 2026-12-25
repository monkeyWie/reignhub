package hubui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"syscall/js"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
)

// Start the browser write inside the menu gesture. Safari accepts a promised
// PNG even when retrieving a remote original takes longer than user activation.
func writeClipboardImage(cx *core.Scope, ctx context.Context, load func() ([]byte, error), done func(error)) {
	clipboard := js.Global().Get("navigator").Get("clipboard")
	item := js.Global().Get("ClipboardItem")
	if !clipboard.Truthy() || !clipboard.Get("write").Truthy() || !item.Truthy() {
		done(errors.New(locales.Current().BrowserClipboardUnsupported()))
		return
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			done(fmt.Errorf("%s", locales.Current().BrowserClipboardWriteError(fmt.Sprint(recovered))))
		}
	}()
	var loadErr error
	executor := js.FuncOf(func(_ js.Value, args []js.Value) any {
		resolve, reject := args[0], args[1]
		go func() {
			data, err := load()
			if err == nil && http.DetectContentType(data) != "image/png" {
				data, err = clipboardPNG(ctx, data)
			}
			cx.Post(func() {
				if ctx.Err() != nil {
					err = ctx.Err()
				}
				if err != nil {
					loadErr = err
					reject.Invoke(js.Global().Get("Error").New(err.Error()))
					return
				}
				array := js.Global().Get("Uint8Array").New(len(data))
				js.CopyBytesToJS(array, data)
				resolve.Invoke(js.Global().Get("Blob").New([]any{array}, map[string]any{"type": "image/png"}))
			})
		}()
		return nil
	})
	promise := js.Global().Get("Promise").New(executor)
	executor.Release()
	write := clipboard.Call("write", []any{item.New(map[string]any{"image/png": promise})})
	var success, failure js.Func
	finish := func(err error) {
		success.Release()
		failure.Release()
		cx.Post(func() { done(err) })
	}
	success = js.FuncOf(func(js.Value, []js.Value) any { finish(nil); return nil })
	failure = js.FuncOf(func(_ js.Value, args []js.Value) any {
		err := loadErr
		if err == nil {
			err = fmt.Errorf("%s", locales.Current().BrowserClipboardWriteError(args[0].Get("message").String()))
		}
		finish(err)
		return nil
	})
	write.Call("then", success, failure)
}

func clipboardPNG(ctx context.Context, data []byte) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if int64(cfg.Width)*int64(cfg.Height) > 32_000_000 {
		return nil, errors.New(locales.Current().ImageDimensionsTooLarge())
	}
	img, _, err := image.Decode(&imageInputReader{ctx: ctx, Reader: bytes.NewReader(data)})
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	err = encoder.Encode(&imageInputWriter{ctx: ctx, out: &out}, img)
	return out.Bytes(), err
}
