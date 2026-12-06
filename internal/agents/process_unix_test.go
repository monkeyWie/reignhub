//go:build unix

package agents

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/monkeyWie/reignhub/internal/config"
)

func TestAgentInstalledAfterGUILaunch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")
	def := config.Agent{Name: "Fixture", Command: "reign-fixture-pi", Protocol: "pi"}
	p := New(context.Background(), "pi", def, t.TempDir(), nil)
	t.Cleanup(func() { _ = p.Close() })
	if p.Status(t.Context()).Installed {
		t.Fatal("reported installed before the launcher existed")
	}

	write := func(dir, name, program string) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(program), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	launcher := write(filepath.Join(home, "bin"), def.Command, "#!/usr/bin/env reign-fixture-runtime\n")
	write(filepath.Join(home, ".local", "bin"), "reign-fixture-runtime", "#!/bin/sh\necho ready\n")

	if status := p.Status(t.Context()); !status.Installed || status.InstallPath != launcher {
		t.Fatalf("installed=%v, path=%q", status.Installed, status.InstallPath)
	}
	cmd, err := agentCommand(t.Context(), def, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "ready\n" {
		t.Fatalf("could not run the launcher's interpreter: %q, %v", out, err)
	}

	def.Env = map[string]string{"PATH": "/usr/bin:/bin"}
	if _, err := resolveAgentExecutable(def); err == nil {
		t.Fatal("explicit PATH unexpectedly used additional install directories")
	}
	def.Command = launcher
	cmd, err = agentCommand(t.Context(), def, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Run(); err == nil {
		t.Fatal("the launcher resolved a runtime outside its explicitly configured PATH")
	}
}
