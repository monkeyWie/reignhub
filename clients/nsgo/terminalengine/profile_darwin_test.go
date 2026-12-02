//go:build darwin && !ios

package terminalengine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	model "github.com/monkeyWie/reignhub/internal/terminal"
)

func TestTerminalMacLoginEnvironmentReachesChildCommands(t *testing.T) {
	profile := t.TempDir()
	t.Setenv("HOME", profile)
	t.Setenv("ZDOTDIR", profile)
	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("REIGN_TEST_EMPTY", "")
	t.Setenv("REIGN_TEST_VALUE", "spaces = 中文\nsecond line")
	for name, contents := range map[string]string{
		".zprofile": "export PATH=\"$ZDOTDIR/tools with spaces:$PATH\"\n",
		".zshrc":    "export REIGN_TEST_INTERACTIVE=ready\n",
	} {
		if err := os.WriteFile(filepath.Join(profile, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	binDir := filepath.Join(profile, "tools with spaces")
	if err := os.Mkdir(binDir, 0700); err != nil {
		t.Fatal(err)
	}
	// Start another process to check that profile settings and inherited
	// values (including an explicitly empty value) reach grandchildren.
	const script = `#!/bin/sh
exec /bin/sh -c 'printf "%s\000" "$REIGN_TEST_INTERACTIVE" "${REIGN_TEST_EMPTY-unset}" "$REIGN_TEST_VALUE" "$PWD" > child-result'
`
	if err := os.WriteFile(filepath.Join(binDir, "reign-fixture-command"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for name, shell := range map[string]string{"default": "", "selected": "/bin/zsh"} {
		t.Run(name, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			e, err := New(ctx, dir, model.Size{Cols: 80, Rows: 24}, shell)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			e.Send([]byte("reign-fixture-command; exit $?\r"))
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-e.Done():
			}
			if e.ExitCode() != 0 {
				t.Fatalf("profile command exited with status %d", e.ExitCode())
			}
			got, err := os.ReadFile(filepath.Join(dir, "child-result"))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != "ready\x00\x00spaces = 中文\nsecond line\x00"+dir+"\x00" {
				t.Fatalf("child environment or project directory changed: %q", got)
			}
		})
	}
}
