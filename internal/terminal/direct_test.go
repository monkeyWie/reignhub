package terminal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDirectFileOwnershipAndCommit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "destination")
	owner := Scope{Owner: "remote:one"}
	m := New(t.Context(), nil)
	defer m.Close()
	for _, scenario := range []string{"checksum", "concurrent", "revoked", "cancel"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			open, err := m.File(ctx, owner, "deviceLink.fileOpen", FileRequest{Path: path, Write: true, Size: 1})
			if err != nil {
				t.Fatal(err)
			}
			write := FileRequest{ID: open.ID, Data: []byte{'a'}}
			if _, err := m.File(ctx, Scope{Owner: "remote:other"}, "deviceLink.fileBlock", write); !errors.Is(err, ErrMissing) {
				t.Fatal("cross-controller access")
			}
			if _, err := m.File(ctx, owner, "deviceLink.fileBlock", write); err != nil {
				t.Fatal(err)
			}
			if _, err := m.File(ctx, owner, "deviceLink.fileBlock", write); err == nil {
				t.Fatal("duplicate block accepted")
			}
			finish := FileRequest{ID: open.ID, SHA256: "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb"}
			switch scenario {
			case "checksum":
				finish.SHA256 = strings.Repeat("0", 64)
			case "concurrent":
				if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
					t.Fatal(err)
				}
			case "revoked":
				m.StopDirect()
			case "cancel":
				if _, err := m.File(ctx, owner, "deviceLink.fileAbort", finish); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := m.File(ctx, owner, "deviceLink.fileFinish", finish); err == nil {
				t.Fatal("unexpected commit")
			}
			if scenario == "concurrent" {
				got, err := os.ReadFile(path)
				if err != nil || string(got) != "existing" {
					t.Fatal("destination changed")
				}
				if err = os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			if list, err := os.ReadDir(dir); err != nil || len(list) != 0 {
				t.Fatal("left partial files", err)
			}
		})
	}
}

func TestDirectCommandSingleExecution(t *testing.T) {
	m := New(t.Context(), nil)
	defer m.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cmd := Command{ID: strings.Repeat("01", 32), Argv: []string{"fixture"}, CWD: t.TempDir()}
	owner := Scope{Owner: "one"}
	if _, err := m.Execute(ctx, owner, cmd); err == nil {
		t.Fatal("canceled command")
	}
	if _, err := m.Execute(t.Context(), owner, cmd); !errors.Is(err, ErrMissing) {
		t.Fatal("replayed command")
	}
	var o commandOutput
	b := make([]byte, 100000)
	if n, err := o.Write(b); err != nil || n != len(b) || !o.truncated || o.buf.Len() != 64<<10 {
		t.Fatal("output not bounded")
	}
}
