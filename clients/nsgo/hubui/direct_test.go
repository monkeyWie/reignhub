//go:build (darwin && !ios) || windows || (linux && !android)

package hubui

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type directFixture struct {
	API
	enabled atomic.Int32
	sent    atomic.Int32
}

func (f *directFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "host.deviceLink.enabled" && flag(p, "enabled") {
		f.enabled.Add(1)
		return nil, nil
	}
	if method == "client.call" && str(r, "method") == "send" {
		f.sent.Add(1)
	}
	return f.API.Call(ctx, method, p, target, r)
}

func TestDirectSendWithoutLocalAccess(t *testing.T) {
	var s *State
	var f *directFixture
	const text = "把最新的安装包传到另一台 Mac 并安装"
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.setAppearance("light")
		s.selected = s.sessions[0]
		s.recordWriteAccess("local", "codex-app", "build", writeAllowed)
		s.host["deviceLinkEnabled"] = false
		s.draft.Set(text)
		f = &directFixture{API: s.api}
		s.api = f
		return s.workspaceView(cx)
	}, nsgotest.Size(900, 640), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "zh-CN", Idiom: core.IdiomDesktop}))
	app.Settle()
	app.Post(func() { s.send("send") })
	app.WaitUntil(time.Second*3, func() bool { return f.sent.Load() == 1 })
	if f.enabled.Load() != 0 || flag(s.host, "deviceLinkEnabled") {
		t.Fatal("outgoing request changed incoming access")
	}
}

func TestDirectSettings(t *testing.T) {
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			var s *State
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s = workspaceLayoutFixture(cx)
				s.setAppearance(theme)
				s.host["delegationEnabled"] = true
				s.host["deviceLinkEnabled"] = true
				s.host["remoteTerminalEnabled"] = false
				return s.workspaceView(cx)
			}, nsgotest.Size(1180, 850), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Locale: "zh-CN", Idiom: core.IdiomDesktop}))
			app.Settle()
			app.Post(func() { s.openSettings("connection") })
			app.WaitFor("id:direct-enabled", 2*time.Second)
			app.Advance(450 * time.Millisecond)
			if !app.Find("id:direct-enabled").Props.Checked || app.Exists("id:delegation-enabled") || app.Find("id:remote-terminal-enabled").Props.Checked {
				t.Fatal("direct control must reflect its own setting")
			}
			app.Screenshot("direct-settings-" + theme)
			app.Press("id:settings-nav-swarm")
			if !app.Find("id:delegation-enabled").Props.Checked || app.Exists("id:direct-enabled") {
				t.Fatal("Agent Swarm must have an independent settings page")
			}
		})
	}
}
