package hubui

import (
	"bytes"
	"context"
	"errors"
	"path"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type inlinePhotoAPI struct {
	*downloadFixture
	attempts atomic.Int32
}

func (f *inlinePhotoAPI) Call(ctx context.Context, method string, p Object, target string, req Object) (any, error) {
	if method != "client.call" || str(req, "method") != "attachment.resolve" {
		return f.downloadFixture.Call(ctx, method, p, target, req)
	}
	params := object(req["params"])
	source := str(params, "source")
	if target != "fixture" || str(req, "provider") != "codex-app" || str(req, "session") != "session" || str(req, "turn") != "turn" || str(params, "item") != "reply" {
		return nil, errors.New("incorrect message scope")
	}
	f.attempts.Add(1)
	if source == "detail.png" && f.attempts.Load() <= 2 {
		return nil, errors.New("offline")
	}
	a := f.attachment()
	a["source"], a["id"], a["name"], a["mime"], a["kind"], a["inline"] = source, path.Base(source), path.Base(source), "image/png", "image", true
	return a, nil
}

func TestInlineImageResolvesCachedTextAndRetries(t *testing.T) {
	photo := gridPhotoPNG(t, 100, 70)
	f := &inlinePhotoAPI{downloadFixture: &downloadFixture{demoAPI: newDemoAPI(), data: photo}}
	var finish func()
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, f)
		s.target, s.selected = "fixture", Object{"id": "session", "providerId": "codex-app"}
		m := Message{ID: "turn|reply", Turn: "turn", Role: "assistant", Live: true, Text: "**默认状态**  \n![顶部概要](/Pictures/summary.png)\n\n**点击展开**  \n![会话详情](detail.png)"}
		reply := core.NewSignalFunc(cx, m, nil)
		finish = func() { m.Live = false; reply.Set(m) }
		return core.View{Style: fill, Children: []core.Node{s.message(cx, reply.Get), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(360, 780), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}))
	app.Settle()
	if f.attempts.Load() != 0 {
		t.Fatal("resolved an unfinished message")
	}
	app.Post(finish)
	app.WaitFor("id:retry-linked-image", 2*time.Second)
	app.WaitFor("role:image summary.png", 2*time.Second)
	app.Press("id:retry-linked-image")
	app.WaitFor("role:image detail.png", 2*time.Second)
	app.WaitUntil(2*time.Second, func() bool { return bytes.Equal(app.Find("role:image detail.png").Image.Source.Data, photo) })
	app.Screenshot("recovered-inline-images")
	app.Press("id:attachment-detail.png")
	app.WaitFor("id:image-preview", time.Second)
	app.Find("text:2 / 2")
	if f.attempts.Load() != 3 {
		t.Fatal("unexpected lookup count", f.attempts.Load())
	}
}
