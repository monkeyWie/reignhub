package hubui

import (
	"context"
	"errors"
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/provider"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

const writerConflict = "无法接续原会话（不会另建会话）: thread fixture already has an active writer (RPC -32600)"

func TestSessionErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		name, raw, provider, source, method string
		guided                              bool
	}{
		{"app", writerConflict, "codex-app", "app", "send", true},
		{"VS Code", writerConflict, "codex-app", "vscode", "send", true},
		{"CLI", writerConflict, "codex-app", "cli", "send", true},
		{"other provider", writerConflict, "claude-code", "custom", "send", false},
		{"generic invalid request", "invalid request (RPC -32600)", "codex-app", "app", "send", false},
		{"network error", "device offline", "codex-app", "app", "send", false},
		{"interrupt", writerConflict, "codex-app", "app", "interrupt", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &sessionOperationError{cause: errors.New(tc.raw), target: "remote", device: "工作电脑", provider: tc.provider, source: tc.source, method: tc.method}
			if tc.provider == "codex-app" && tc.raw == writerConflict {
				f.cause = &provider.Failure{Code: provider.WriterConflict, Cause: f.cause}
			}
			h := sessionAccessHelp(locales.Current(), tc.raw, f)
			if (h.Title != "") != tc.guided {
				t.Fatalf("unexpected guidance: %#v", h)
			}
			if tc.guided && (!strings.Contains(h.Steps[0], "工作电脑") || len(h.Steps) != 3) {
				t.Fatalf("wrong device or source guidance: %#v", h)
			}
		})
	}
}

type writerConflictAPI struct {
	*demoAPI
	sends, activations atomic.Int32
}

func (*writerConflictAPI) CanHost() bool { return false }
func (f *writerConflictAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "host.enable" {
		f.activations.Add(1)
	}
	if method == "client.call" && str(r, "method") == "send" {
		f.sends.Add(1)
		return nil, &provider.Failure{Code: provider.WriterConflict, Cause: errors.New(writerConflict)}
	}
	return f.demoAPI.Call(ctx, method, p, target, r)
}

func TestSessionWriterConflictGuidance(t *testing.T) {
	testSessionWriterConflictGuidance(t, 1320, 880)
}

func TestSessionWriterConflictOnPhone(t *testing.T) {
	testSessionWriterConflictGuidance(t, 390, 844)
}

func globalBounds(v *nsgotest.View) core.Bounds {
	b := v.Frame
	for p := v.Parent; p != nil; p = p.Parent {
		b.Origin.X += p.Frame.Origin.X - p.Offset.X
		b.Origin.Y += p.Frame.Origin.Y - p.Offset.Y
	}
	return b
}

func testSessionWriterConflictGuidance(t *testing.T, width, height core.Points) {
	t.Helper()
	f := &writerConflictAPI{demoAPI: newDemoAPI()}
	app := startRenderedView(t, func(cx *core.Scope) core.Node { return RootWithAPI(cx, f, true) }, nsgotest.Size(width, height), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	openDemoChat(t, app)
	app.Type("id:chat-input", "保留这段未发送的内容")
	conversation := app.Find("id:conversation").Frame
	list := app.Find("id:chat-message-list").Frame
	composer := globalBounds(app.Find("id:composer-card"))
	app.Submit("id:chat-input")
	app.WaitFor("text:发送失败", 3*time.Second)
	if app.Exists("id:error-banner") {
		t.Fatal("message failure opened unsolicited guidance")
	}
	if app.Find("id:conversation").Frame != conversation || app.Find("id:chat-message-list").Frame != list || globalBounds(app.Find("id:composer-card")) != composer {
		t.Fatal("delivery failure moved the conversation")
	}
	if f.sends.Load() != 1 || f.activations.Load() != 0 {
		t.Fatal("failure retried or activated an Agent")
	}
}
