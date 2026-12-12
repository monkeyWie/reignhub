//go:build (darwin && !ios) || (linux && !android) || windows || freebsd || openbsd || netbsd || dragonfly

package codex

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/events"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

func TestCodexReadinessDoesNotRequireDesktopDiscovery(t *testing.T) {
	p := New(config.Config{DataDir: t.TempDir()}, "", events.New())
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) { t.Errorf("status invoked %s", m.Method); return nil, nil })
	attachIPCFixture(t, p, nil)
	// Cancel OS metadata discovery. The already healthy transports remain the
	// authority for readiness, even without a desktop process observation.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := p.Status(ctx)
	if !s.Ready() || !s.Running || s.ID != "codex-app" || s.Name != "Codex" {
		t.Fatalf("healthy unified connection depends on App discovery: %+v", s)
	}
	if err := p.AutoConnect(ctx); err != nil {
		t.Fatalf("healthy connection tried to reconnect: %v", err)
	}
}

func TestRemoteSessionForkWritesOnlyToNewThread(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	p := New(config.Config{DataDir: t.TempDir()}, "", events.New())
	var forks, sends atomic.Int32
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		var params struct {
			ThreadID     string
			ExcludeTurns bool
		}
		if err := json.Unmarshal(m.Params, &params); err != nil {
			t.Error(err)
		}
		switch m.Method {
		case "thread/fork":
			forks.Add(1)
			if params.ThreadID != "source" || !params.ExcludeTurns {
				t.Error("incorrect fork parameters", params)
			}
			return map[string]any{"thread": map[string]any{"id": "branch"}}, nil
		case "turn/start":
			sends.Add(1)
			if params.ThreadID != "branch" {
				t.Error("sent to wrong thread", params.ThreadID)
			}
			return map[string]any{}, nil
		default:
			t.Errorf("unexpected backend operation %s", m.Method)
			return nil, &rpc.Error{Code: -32601, Message: "unexpected operation"}
		}
	})
	receipts := 0
	d := control.Dispatcher{Providers: map[string]provider.Provider{"codex-app": p}, Execute: func(r control.Request, run func() control.Response) control.Response {
		receipts++
		return run()
	}}
	ctx := t.Context()
	fork := d.HandleRemote(ctx, control.Request{ID: "fork", Method: "session.fork", Provider: "codex-app", Session: "source"})
	var branch provider.Session
	if fork.Error != "" || json.Unmarshal(fork.Result, &branch) != nil || branch.ID != "branch" || branch.ProviderID != "codex-app" {
		t.Fatal(fork)
	}
	if p.isCreatedThread("source") || !p.isCreatedThread(branch.ID) {
		t.Fatal("wrong writer registered")
	}
	send := d.HandleRemote(ctx, control.Request{ID: "send", Method: "send", Provider: "codex-app", Session: branch.ID, Text: "fixture"})
	if send.Error != "" || forks.Load() != 1 || sends.Load() != 1 || receipts != 2 {
		t.Fatalf("forks %d sends %d receipts %d: %s", forks.Load(), sends.Load(), receipts, send.Error)
	}
}

func TestRemoteSessionRenameCallsNativeThreadOnce(t *testing.T) {
	p := New(config.Config{DataDir: t.TempDir()}, "", events.New())
	var writes atomic.Int32
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		var args struct{ ThreadID, Name string }
		if json.Unmarshal(m.Params, &args) != nil || m.Method != "thread/name/set" || args.ThreadID != "chosen" || args.Name != "新名称" {
			t.Error("unexpected thread rename", m.Method, args)
		}
		writes.Add(1)
		return map[string]any{}, nil
	})
	d := control.Dispatcher{Providers: map[string]provider.Provider{"codex-app": p}, Execute: func(_ control.Request, run func() control.Response) control.Response { return run() }}
	req := control.Request{ID: "rename", Method: "session.rename", Provider: "codex-app", Session: "chosen", Text: "  新名称  "}
	if r := d.HandleRemote(t.Context(), req); r.Error != "" {
		t.Fatal(r.Error)
	}
	req.Text = "a\nb"
	if r := d.HandleRemote(t.Context(), req); r.Error == "" || writes.Load() != 1 {
		t.Fatal("invalid title reached native Agent", r)
	}
}
