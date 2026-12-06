//go:build darwin && !ios

package agents

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/config"
)

func TestMacAgentUsesLoginShellPath(t *testing.T) {
	dir := t.TempDir()
	custom := filepath.Join(dir, "custom tools")
	inherited := filepath.Join(dir, "inherited")
	for _, bin := range []string{custom, inherited} {
		if err := os.Mkdir(bin, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("ZDOTDIR", dir)
	t.Setenv("PATH", inherited+":/usr/bin:/bin")
	t.Setenv("FIXTURE_BIN", custom)
	for name, script := range map[string]string{
		filepath.Join(dir, ".zshrc"):              "echo 'startup banner'\nexport PATH=\"$FIXTURE_BIN:$PATH\"\n",
		filepath.Join(custom, "fixture-agent"):    "#!/usr/bin/env fixture-runtime\n",
		filepath.Join(custom, "fixture-runtime"):  "#!/bin/sh\necho custom\n",
		filepath.Join(inherited, "fixture-agent"): "#!/bin/sh\necho inherited\n",
	} {
		if err := os.WriteFile(name, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	prior := loginPath.Swap(nil)
	t.Cleanup(func() { loginPath.Store(prior) })
	PrepareLoginPath(t.Context())
	if err := waitForLoginPath(t.Context()); err != nil {
		t.Fatal(err)
	}
	if dirs := loginShellDirs(); len(dirs) == 0 || dirs[0] != custom || slices.Contains(dirs, "startup banner") {
		t.Fatal("custom login PATH was not recovered")
	}
	def := config.Agent{Command: "fixture-agent"}
	command, err := agentCommand(t.Context(), def, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := command.CombinedOutput(); err != nil || string(out) != "custom\n" {
		t.Fatalf("shell PATH discovery/launch = %q, %v", out, err)
	}
	def.Env = map[string]string{"PATH": inherited}
	command, err = agentCommand(t.Context(), def, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := command.CombinedOutput(); err != nil || string(out) != "inherited\n" {
		t.Fatalf("explicit PATH = %q, %v", out, err)
	}
}

func TestMacSlowLoginPathIsCancellable(t *testing.T) {
	shell := filepath.Join(t.TempDir(), "slow-shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nexec /bin/sleep 20\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer cancel()
	started := time.Now()
	if dirs := readLoginPath(ctx, shell); len(dirs) != 0 || time.Since(started) > 2*time.Second {
		t.Fatal("slow shell did not yield to fallback in time")
	}
}
