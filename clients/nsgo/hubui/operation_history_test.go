package hubui

import (
	"context"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/core"
)

type historyFeed struct{ API }

func (f historyFeed) Call(ctx context.Context, m string, p Object, target string, r Object) (any, error) {
	if m != "client.call" || str(r, "method") != control.OperationHistory {
		return f.API.Call(ctx, m, p, target, r)
	}
	op := Object{"parentAgent": str(r, "provider"), "parentSession": str(r, "session"), "parentTurn": "fixture", "target": "remote", "kind": "exec", "state": "completed", "name": "test", "id": "second", "order": 2}
	if str(r, "cursor") == "" {
		return Object{"operations": []Object{op}, "next": "2"}, nil
	}
	op["id"], op["order"] = "first", 1
	return Object{"operations": []Object{op}}, nil
}

func TestOperationHistorySelection(t *testing.T) {
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = historyFeed{s.api}
		s.activitySources = map[string]*activitySource{"local": {history: "initial"}}
		s.selected = s.sessions[0]
		s.rebuildMessages()
		return s.workspaceView(cx)
	})
	app.WaitFor("id:device-link-first", 2*time.Second)
	app.Press("id:device-link-toggle-first")
	app.WaitFor("id:device-operation-second", time.Second)
	app.Post(func() { s.selected = nil; s.rebuildMessages(); s.changed() })
	app.WaitForGone("id:device-link-first", time.Second)
	if previewValue(app, func() int { return len(s.operationHistory) }) != 0 {
		t.Fatal("retained history after leaving session")
	}
	app.Post(func() { s.selected = s.sessions[0]; s.rebuildMessages(); s.changed() })
	app.WaitFor("id:device-link-first", 2*time.Second)
}
