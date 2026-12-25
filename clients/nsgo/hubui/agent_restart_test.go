package hubui

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type restartingHost struct {
	*localDemo
	calls  atomic.Int32
	result chan error
}

func (h *restartingHost) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method != "host.agent.restart" {
		return h.localDemo.Call(ctx, method, p, target, r)
	}
	if str(p, "provider") != "codex-app" || target != "" {
		return nil, errors.New("wrong restart target")
	}
	h.calls.Add(1)
	select {
	case err := <-h.result:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func TestAgentSettingsRestartsOnlyAfterConfirmation(t *testing.T) {
	h := &restartingHost{localDemo: &localDemo{newDemoAPI()}, result: make(chan error, 1)}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, h)
		s.localProviders = []Object{{"id": "codex-app", "name": "Codex", "installed": true, "state": "connected", "capabilities": Object{"runtimeRestart": true}}, {"id": "pi", "name": "Pi", "installed": true, "state": "connected"}}
		s.openSettings("agents")
		return core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })
	}, nsgotest.Size(900, 640), nsgotest.Measure())
	app.WaitFor("id:restart-agent-codex-app", time.Second)
	list := app.Find("id:agent-settings-list").ID
	checkList := func() {
		t.Helper()
		if app.Find("id:agent-settings-list").ID != list {
			t.Fatal("restart replaced settings")
		}
	}
	app.Screenshot("agent-backend-settings")
	if app.Exists("id:restart-agent-pi") {
		t.Fatal("unsupported action")
	}
	app.Hover("id:settings-agent-codex-app")
	app.Press("id:restart-agent-codex-app")
	checkList()
	app.Screenshot("agent-backend-confirm")
	app.Press("id:cancel-agent-restart")
	checkList()
	if h.calls.Load() != 0 {
		t.Fatal("cancel restarted the runtime")
	}
	app.Hover("id:settings-agent-codex-app")
	app.Press("id:restart-agent-codex-app")
	app.Press("id:confirm-agent-restart")
	app.WaitFor("id:confirm-agent-restart-loading", time.Second)
	h.result <- errors.New("fixture restart failed")
	app.WaitFor("text:fixture restart failed", time.Second)
	checkList()
	app.Press("id:confirm-agent-restart")
	h.result <- nil
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:confirm-agent-restart") })
	checkList()
	if h.calls.Load() != 2 || s.localRuntimeRevision != 1 || s.notice != "" {
		t.Fatal("restart feedback or model refresh missing")
	}
}
