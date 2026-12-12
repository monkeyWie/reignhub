//go:build darwin || windows || (linux && (!android || arm64)) || (js && wasm && !nsgominiprogram && !nsgoharmony)

package hubui

import (
	"context"
	"encoding/base64"
	"errors"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	model "github.com/monkeyWie/reignhub/internal/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type remoteTerminalFixture struct {
	API
	opens atomic.Int32
	input chan string
	echo  chan string
}

func (f *remoteTerminalFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	name := str(r, "method")
	if method != "client.call" || !strings.HasPrefix(name, "terminal.") {
		return f.API.Call(ctx, method, p, target, r)
	}
	params := object(r["params"])
	if target != "fixture-host" || r["provider"] != nil || r["session"] != nil || params["draftId"] != nil {
		return nil, errors.New("unexpected terminal destination")
	}
	if name != "terminal.open" && params["cwd"] != nil {
		return nil, errors.New("directory sent after open")
	}
	switch name {
	case "terminal.open":
		if str(params, "cwd") != "/paired/project" {
			return nil, errors.New("missing project directory")
		}
		f.opens.Add(1)
		return model.Snapshot{ID: str(params, "id"), Attachment: "fixture", Size: model.Size{Cols: 80, Rows: 24},
			Sequence: 1, Data: []byte("\x1b]2;paired-shell\x07ready\r\n")}, nil
	case "terminal.read":
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case echo := <-f.echo:
			return model.Snapshot{ID: str(params, "id"), Attachment: "fixture", Size: model.Size{Cols: 80, Rows: 24}, Sequence: number(params, "after") + 1, Data: []byte(echo)}, nil
		}
	case "terminal.input":
		b, err := base64.StdEncoding.DecodeString(str(params, "data"))
		if err == nil {
			select {
			case f.input <- string(b):
				f.echo <- string(b)
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return nil, err
	case "terminal.resize", "terminal.detach":
		return nil, nil
	default:
		return nil, errors.New("unexpected terminal call: " + name)
	}
}

func TestTerminalViewerUsesPairedHost(t *testing.T) {
	api := &remoteTerminalFixture{API: newDemoAPI(), input: make(chan string, 4), echo: make(chan string, 4)}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetLocale("zh-Hans")
		s = newState(cx, api)
		s.width.Set(390)
		s.target, s.selected = "fixture-host", Object{"providerId": "pi", "id": "fixture-chat", "projectDir": "/paired/project"}
		s.devices = []Object{{"id": "fixture-host", "terminal": true}}
		return core.View{Style: fill.Merge(core.Style{PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea, Bottom: core.EnvSafeArea}}), Children: []core.Node{s.conversation(cx, true)}}
	}, nsgotest.Size(390, 844), nsgotest.Environment(core.Environment{OS: core.OSAndroid, OSVersion: core.OSVersion{Major: 35}, Idiom: core.IdiomPhone}))
	toggle := func(expectedLabel string) {
		app.Press("id:conversation-more")
		if got := app.Find("id:terminal-toggle").Props.Label; got != expectedLabel {
			t.Fatalf("terminal menu label = %q", got)
		}
		app.Press("id:terminal-toggle")
	}
	toggle("终端")
	app.WaitFor("text:paired-shell", 5*time.Second)
	if nsgotest.Target() == "android" {
		app.WaitFor("id:conversation-terminal-key-escape", 3*time.Second)
		app.Settle()
		scroll := globalBounds(app.Find("id:conversation-terminal-scroll"))
		panel := globalBounds(app.Find("id:conversation-terminal"))
		key := globalBounds(app.Find("id:conversation-terminal-key-escape"))
		app.Type("id:conversation-terminal >> role:textbox", "echo")
		app.WaitUntil(3*time.Second, func() bool {
			t := s.selectedTerminal().active.receiver.live.GetUntracked()
			return t != nil && strings.Contains(t.Text(), "echo")
		})
		app.Screenshot("android-terminal-with-keyboard")
		for len(api.input) > 0 {
			<-api.input
		}
		if scroll.Size.Height < 50 || key.Origin.Y+key.Size.Height < panel.Origin.Y+panel.Size.Height-12 {
			t.Fatalf("terminal grid or key bar collapsed with keyboard: panel=%v grid=%v key=%v", panel, scroll, key)
		}
	}
	toggle("终端 (1)")
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:conversation-terminal") })
	toggle("终端 (1)")
	app.WaitFor("id:conversation-terminal", 3*time.Second)
	app.Key("q")
	app.WaitUntil(2*time.Second, func() bool { return len(api.input) > 0 })
	if got := <-api.input; got != "q" || api.opens.Load() != 1 {
		t.Fatalf("received %q after %d shell opens", got, api.opens.Load())
	}
}

type missingTerminalFixture struct{ *remoteTerminalFixture }

func (f missingTerminalFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.call" {
		switch str(r, "method") {
		case "terminal.attach":
			return nil, model.ErrMissing
		case "terminal.close":
			return nil, nil
		}
	}
	return f.remoteTerminalFixture.Call(ctx, method, p, target, r)
}

func TestMissingTerminalCenteredDesktop(t *testing.T) { checkMissingTerminalLayout(t, 900, true) }
func TestMissingTerminalCenteredPhone(t *testing.T)   { checkMissingTerminalLayout(t, 320, false) }

func checkMissingTerminalLayout(t *testing.T, width core.Points, dark bool) {
	t.Helper()
	env := core.Environment{OS: core.OSWindows, Idiom: core.IdiomDesktop, Dark: dark, Locale: "zh-CN"}
	if !dark {
		env.OS, env.Idiom = core.OSAndroid, core.IdiomPhone
	}
	api := missingTerminalFixture{&remoteTerminalFixture{API: newDemoAPI(), echo: make(chan string, 1)}}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, api)
		s.applyColors()
		s.target, s.selected = "fixture-host", Object{"id": "example", "projectDir": "/paired/project"}
		p := s.selectedTerminal()
		p.active.title = "PowerShell"
		p.active.openDone = make(chan struct{})
		close(p.active.openDone)
		return core.View{Style: fill, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{s.terminalPane(cx, p)}}
	}, nsgotest.Size(width, 300), nsgotest.Environment(env), nsgotest.Measure())
	app.WaitFor("text:"+model.ErrMissing.Error(), 2*time.Second)
	bar := globalBounds(app.Find("id:terminal-tab-bar"))
	pane := globalBounds(app.Find("id:terminal-pane"))
	label := globalBounds(app.Find("id:terminal-error"))
	icon := globalBounds(app.Find("id:terminal-reconnect"))
	bodyTop := bar.Origin.Y + bar.Size.Height
	left, right := label.Origin.X, icon.Origin.X+icon.Size.Width
	top, bottom := min(label.Origin.Y, icon.Origin.Y), max(label.Origin.Y+label.Size.Height, icon.Origin.Y+icon.Size.Height)
	if math.Abs(float64((left+right)/2-pane.Origin.X-pane.Size.Width/2)) > 1 || math.Abs(float64((top+bottom-bodyTop-pane.Origin.Y-pane.Size.Height)/2)) > 1 || left < pane.Origin.X || right > pane.Origin.X+pane.Size.Width || label.Origin.X+label.Size.Width > icon.Origin.X {
		t.Fatalf("missing terminal feedback outside center: panel=%v bar=%v message=%v action=%v", pane, bar, label, icon)
	}
	app.Screenshot(choose(dark, "terminal-missing-desktop", "terminal-missing-phone"))
	app.Press("id:terminal-reconnect")
	app.WaitUntil(3*time.Second, func() bool { return app.Exists("id:conversation-terminal") && !app.Exists("id:terminal-error") })
	if api.opens.Load() != 1 {
		t.Fatal("reopening did not start exactly one terminal")
	}
}
