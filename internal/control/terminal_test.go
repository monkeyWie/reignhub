package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/terminal"
)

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

func TestTerminalDispatchAuthorizationAndTrustedDirectory(t *testing.T) {
	var gotDir string
	m := terminal.New(context.Background(), func(_ context.Context, dir string, _ terminal.Size, _ string) (terminal.Engine, error) {
		gotDir = dir
		return nil, errors.New("fixture stops before spawning")
	})
	defer m.Close()
	dir := t.TempDir()
	d := Dispatcher{Terminals: m, Execute: func(Request, func() Response) Response {
		t.Fatal("terminal contents entered durable receipts")
		return Response{}
	}}
	params, _ := json.Marshal(terminal.Params{ID: strings.Repeat("aa", 32), CWD: dir, Size: terminal.Size{Cols: 80, Rows: 24}})
	r := Request{ID: "request", Method: "terminal.open", Params: params}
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
	list := Request{Method: "terminal.profiles"}
	if out := d.HandleRemote(paired, list); out.Code != "TERMINAL_DENIED" {
		t.Fatal("peer listed shells without terminal permission", out)
	}
	d.RemoteTerminalAllowed = func() bool { return true }
	if out := d.HandleRemote(paired, list); out.Error != "" || out.NotModified || out.Revision != "" {
		t.Fatal("live discovery failed", out)
	}
	unknown := r
	unknown.Method = "terminal.openProfile"
	unknown.Params, _ = json.Marshal(terminal.Params{ID: strings.Repeat("ab", 32), CWD: dir, Profile: filepath.Join(dir, "unlisted.exe"), Size: terminal.Size{Cols: 80, Rows: 24}})
	gotDir = ""
	if out := d.HandleRemote(paired, unknown); out.Error == "" || gotDir != "" {
		t.Fatal("unknown executable reached factory", out)
	}
	r.Provider = "test"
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

func TestDeviceLinkRequiresAuthenticatedOwner(t *testing.T) {
	m := terminal.New(t.Context(), nil)
	defer m.Close()
	d := &Dispatcher{Terminals: m, DeviceLinkAllowed: func() bool { return true }}
	r := Request{Method: "deviceLink.fileOpen"}
	if got := d.HandleRemote(t.Context(), r); got.Code != "DEVICE_LINK_DENIED" {
		t.Fatal("anonymous controller", got)
	}
	peer := WithRemoteIdentity(t.Context(), "user")
	d.DeviceLinkAllowed = func() bool { return false }
	d.RemoteTerminalAllowed = func() bool { return true }
	if got := d.HandleRemote(peer, r); got.Code != "DEVICE_LINK_DENIED" {
		t.Fatal("shell permission granted file access", got)
	}
	d.DeviceLinkAllowed = nil
	if got := d.HandleRemote(peer, r); got.Code != "DEVICE_LINK_UNSUPPORTED" || d.HostFeatures().DeviceLink {
		t.Fatal("missing capability", got)
	}
}

type hangingCloseEngine struct{ done chan struct{} }

func (e *hangingCloseEngine) Resize(terminal.Size)  {}
func (e *hangingCloseEngine) Frame(bool) []byte     { return nil }
func (e *hangingCloseEngine) Send([]byte)           {}
func (e *hangingCloseEngine) Done() <-chan struct{} { return e.done }
func (e *hangingCloseEngine) ExitCode() int         { return 0 }
func (e *hangingCloseEngine) Close() error          { return nil }

func TestTerminalCloseStatusConvertsDeadlineToUnconfirmed(t *testing.T) {
	engine := &hangingCloseEngine{done: make(chan struct{})}
	t.Cleanup(func() { close(engine.done) })
	m := terminal.New(t.Context(), func(context.Context, string, terminal.Size, string) (terminal.Engine, error) { return engine, nil })
	t.Cleanup(func() { _ = m.Close() })
	d := &Dispatcher{Terminals: m}
	dir := t.TempDir()
	id := strings.Repeat("ef", 32)
	openParams, _ := json.Marshal(terminal.Params{ID: id, CWD: dir, Size: terminal.Size{Cols: 80, Rows: 24}})
	if out := d.HandleRequest(t.Context(), Request{Method: "terminal.open", Params: openParams}); out.Error != "" {
		t.Fatal(out.Error)
	}
	closeParams, _ := json.Marshal(terminal.Params{ID: id})
	short, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if out := d.HandleRequest(short, Request{Method: "terminal.close", Params: closeParams}); out.Code != "TERMINAL_CLOSE_UNCONFIRMED" {
		t.Fatalf("terminal.close code = %q, error = %q", out.Code, out.Error)
	}
	statusCtx, stopStatus := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stopStatus()
	if out := d.HandleRequest(statusCtx, Request{Method: "terminal.closeStatus", Params: closeParams}); out.Code != "TERMINAL_CLOSE_UNCONFIRMED" {
		t.Fatalf("terminal.closeStatus code = %q, error = %q", out.Code, out.Error)
	}
}
