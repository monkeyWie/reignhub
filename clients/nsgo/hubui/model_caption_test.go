package hubui

import (
	"context"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type delayedCaptionAPI struct {
	*demoAPI
	settings, models chan chan []Object
}

func (a *delayedCaptionAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	m := str(r, "method")
	if method == "client.cached" && m == "models" && str(r, "session") == "first" {
		return []Object{{"id": "gpt-5.4", "name": "Stale"}}, nil
	}
	if method == "client.cached" {
		return nil, nil
	}
	if method != "client.call" || (m != "composer.settings" && m != "models") {
		return a.demoAPI.Call(ctx, method, p, target, r)
	}
	requests := a.models
	if m == "composer.settings" {
		requests = a.settings
	}
	reply := make(chan []Object, 1)
	select {
	case requests <- reply:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case v := <-reply:
		return v, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestModelCaptionRestoredBeforeOwnerReplies(t *testing.T) {
	api := &delayedCaptionAPI{newDemoAPI(), make(chan chan []Object, 16), make(chan chan []Object, 16)}
	var s *State
	selectChat := func(id string) {
		s.selectSession(Object{"deviceId": "demo-device", "id": id, "providerId": "codex-app", "model": "gpt-5.4"})
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, api)
		s.target = "demo-device"
		s.providers = []Object{{"id": "codex-app", "capabilities": Object{"composerSettings": true}}}
		s.devices = []Object{{"id": s.target, "connected": true}}
		selectChat("first")
		gen := core.NewMemo(cx, func() uint64 { s.read(); return s.sessionGeneration })
		return core.Dynamic(func(cx *core.Scope) core.Node {
			gen.Get()
			s.watchComposerControls(cx)
			return s.composerModelPicker(cx, func() bool { return false }, core.NewSignal(cx, false))
		})
	}, nsgotest.Environment(core.Environment{Locale: "zh-CN"}))
	label := func() string { return app.Find("id:model-selector").Props.Label }
	confirm := func(name, id, want string) {
		t.Helper()
		app.WaitUntil(2*time.Second, func() bool {
			select {
			case r := <-api.models:
				r <- []Object{{"id": "gpt-5.4", "name": name}}
			default:
			}
			select {
			case r := <-api.settings:
				r <- []Object{{"id": "effort", "selected": id, "choices": []Object{{"id": id, "label": id}}}}
			default:
			}
			return label() == name+" "+want
		})
	}
	confirm("First", "high", "高")
	app.Post(func() { selectChat("second") })
	app.WaitUntil(time.Second, func() bool { return label() == "gpt-5.4" })
	confirm("Second", "low", "低")
	app.Post(func() { selectChat("first") })
	app.WaitUntil(time.Second, func() bool { return label() == "First 高" })
	if s.modelEffortControl() != nil {
		t.Fatal("cached caption enabled editing")
	}
	app.WaitUntil(time.Second, func() bool { return len(s.models) > 0 })
	if label() != "First 高" {
		t.Fatal("stale disk model replaced caption", label())
	}
	confirm("Updated", "medium", "中")
	app.Post(func() { s.composerControlsRevision++; s.changed() })
	app.WaitUntil(time.Second, func() bool {
		select {
		case r := <-api.settings:
			r <- []Object{}
		default:
		}
		return label() == "Updated"
	})
}
