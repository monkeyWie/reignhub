package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/terminal"
)

type terminalProvider struct {
	provider.Provider
	dir string
}

func (p terminalProvider) Transcript(_ context.Context, session, _ string) (provider.Transcript, error) {
	return provider.Transcript{Session: provider.Session{ID: session, CWD: p.dir}}, nil
}
func (p terminalProvider) Status(context.Context) provider.Status {
	return provider.Status{State: "ready", Capabilities: provider.Capabilities{Create: true}}
}

func TestTerminalDeviceDirectoryAndAuthorization(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var opened string
	engineReached := errors.New("fixture reached shell creation")
	manager := terminal.New(ctx, func(_ context.Context, path string, _ terminal.Size, _ string) (terminal.Engine, error) {
		opened = path
		return nil, engineReached
	})
	defer manager.Close()
	d := Dispatcher{Terminals: manager, ProviderEnabled: func(string) bool {
		t.Fatal("device terminal consulted Agent settings")
		return false
	}}
	p := terminal.Params{ID: strings.Repeat("cd", 32), Size: terminal.Size{Cols: 80, Rows: 24}}
	req := func(cwd string) Request {
		p.CWD = cwd
		raw, _ := json.Marshal(p)
		return Request{Method: "terminal.open", Params: raw}
	}
	peer := WithRemoteIdentity(ctx, "paired-controller")
	if out := d.HandleRemote(peer, req(dir)); out.Code != "TERMINAL_DENIED" || opened != "" {
		t.Fatal("remote permission not enforced", out)
	}
	if out := d.HandleRequest(ctx, req(dir)); out.Error != engineReached.Error() || opened != dir {
		t.Fatal("local terminal depended on remote permission", out, opened)
	}
	opened = ""
	d.RemoteTerminalAllowed = func() bool { return true }
	if out := d.HandleRemote(ctx, req(dir)); out.Code != "TERMINAL_DENIED" || opened != "" {
		t.Fatal("missing identity accepted", out)
	}
	for _, cwd := range []string{"", "relative", file, filepath.Join(dir, "absent")} {
		if out := d.HandleRemote(peer, req(cwd)); out.Error == "" || opened != "" {
			t.Fatal("invalid device directory accepted", cwd, out)
		}
	}
	mixed := req(dir)
	mixed.Session = "chat"
	if out := d.HandleRemote(peer, mixed); out.Error == "" || opened != "" {
		t.Fatal("mixed scope accepted", out)
	}
	if out := d.HandleRemote(peer, req(dir)); out.Error != engineReached.Error() || opened != dir {
		t.Fatal("device terminal did not open its directory", out, opened)
	}
}

func TestTerminalProjectDraftDirectoryAndAuthorization(t *testing.T) {
	dir := t.TempDir()
	opened := ""
	manager := terminal.New(context.Background(), func(_ context.Context, path string, _ terminal.Size, _ string) (terminal.Engine, error) {
		opened = path
		return nil, errors.New("fixture reached shell creation")
	})
	defer manager.Close()
	allowed, enabled := true, true
	d := Dispatcher{Terminals: manager, Providers: map[string]provider.Provider{"pi": terminalProvider{dir: "no native session"}}, RemoteTerminalAllowed: func() bool { return allowed }, ProviderEnabled: func(string) bool { return enabled }}
	ctx := WithRemoteIdentity(context.Background(), "paired")
	p := terminal.Params{ID: strings.Repeat("12", 32), DraftID: strings.Repeat("ab", 32), CWD: dir, Size: terminal.Size{Cols: 80, Rows: 24}}
	open := func(session string, p terminal.Params) Response {
		params, _ := json.Marshal(p)
		opened = ""
		return d.HandleRemote(ctx, Request{Method: "terminal.open", Provider: "pi", Session: session, Params: params})
	}
	if out := open("", p); opened != dir {
		t.Fatal("did not use the selected project directory", out)
	}
	for _, session := range []string{"native", "draft:" + p.DraftID} {
		if out := open(session, p); opened != "" || out.Error == "" {
			t.Fatal("mixed native and draft scope accepted", out)
		}
	}
	for _, path := range []string{"", "relative", filepath.Join(dir, "missing")} {
		bad := p
		bad.CWD = path
		if out := open("", bad); out.Error == "" || opened != "" {
			t.Fatal("invalid draft cwd reached shell creation", out)
		}
	}
	allowed = false
	if out := open("", p); out.Code != "TERMINAL_DENIED" || opened != "" {
		t.Fatal("draft bypassed remote terminal permission", out)
	}
	allowed, enabled = true, false
	if out := open("", p); out.Error == "" || opened != "" {
		t.Fatal("draft bypassed disabled Agent", out)
	}
}

func TestTerminalDispatchAuthorizationAndTrustedDirectory(t *testing.T) {
	var gotDir string
	m := terminal.New(context.Background(), func(_ context.Context, dir string, _ terminal.Size, _ string) (terminal.Engine, error) {
		gotDir = dir
		return nil, errors.New("fixture stops before spawning")
	})
	defer m.Close()
	dir := t.TempDir()
	d := Dispatcher{Terminals: m, Providers: map[string]provider.Provider{"test": terminalProvider{dir: dir}}, Execute: func(Request, func() Response) Response {
		t.Fatal("terminal contents entered durable receipts")
		return Response{}
	}}
	params, _ := json.Marshal(terminal.Params{ID: strings.Repeat("aa", 32), Size: terminal.Size{Cols: 80, Rows: 24}})
	r := Request{ID: "request", Method: "terminal.open", Provider: "test", Session: "fixture", Params: params}
	ctx := context.Background()
	if out := d.HandleRemote(ctx, r); out.Code != "TERMINAL_DENIED" || gotDir != "" {
		t.Fatal("remote identity/permission was not enforced", out)
	}
	d.RemoteTerminalAllowed = func() bool { return true }
	if out := d.HandleRemote(ctx, r); out.Code != "TERMINAL_DENIED" {
		t.Fatal("missing authenticated identity accepted", out)
	}
	if out := d.HandleRemote(WithRemoteIdentity(ctx, "paired-controller"), r); out.Error != "fixture stops before spawning" || gotDir != dir {
		t.Fatal("host cwd not resolved", out, gotDir)
	}
	gotDir = ""
	d.RemoteTerminalAllowed = func() bool { return false }
	if out := d.HandleRequest(ctx, r); out.Error != "fixture stops before spawning" || gotDir != dir {
		t.Fatal("local depends on remote permission", out)
	}
	paired := WithRemoteIdentity(ctx, "paired-controller")
	list := Request{Method: "terminal.profiles", Provider: "test", Session: "fixture"}
	if out := d.HandleRemote(paired, list); out.Code != "TERMINAL_DENIED" {
		t.Fatal("peer listed shells without terminal permission", out)
	}
	d.RemoteTerminalAllowed = func() bool { return true }
	if out := d.HandleRemote(paired, list); out.Error != "" || out.NotModified || out.Revision != "" {
		t.Fatal("live discovery failed", out)
	}
	unknown := r
	unknown.Method = "terminal.openProfile"
	unknown.Params, _ = json.Marshal(terminal.Params{ID: strings.Repeat("ab", 32), Profile: filepath.Join(dir, "unlisted.exe"), Size: terminal.Size{Cols: 80, Rows: 24}})
	gotDir = ""
	if out := d.HandleRemote(paired, unknown); out.Error == "" || gotDir != "" {
		t.Fatal("unknown executable reached factory", out)
	}
	d.Providers["test"] = terminalProvider{dir: "relative/path"}
	gotDir = ""
	if out := d.HandleRequest(ctx, r); out.Error == "" || gotDir != "" {
		t.Fatal("invalid cwd reached factory", out)
	}
	for _, method := range []string{"terminal.profiles", "terminal.openProfile", "terminal.open", "terminal.attach", "terminal.read", "terminal.input", "terminal.resize", "terminal.close", "terminal.closeStatus"} {
		if ReadOnly(method) {
			t.Fatal("terminal traffic must not be cached", method)
		}
		if CancellableRead(method) != (method == "terminal.read" || method == "terminal.profiles" || method == "terminal.closeStatus") {
			t.Fatal("wrong cancellation policy", method)
		}
	}
	if out := d.HandleRemote(ctx, Request{Method: "host.terminal.enabled"}); out.Error == "" {
		t.Fatal("peer enabled its own permission")
	}
}
