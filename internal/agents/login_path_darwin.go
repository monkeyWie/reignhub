//go:build darwin && !ios

package agents

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

type shellPathSnapshot struct {
	ready chan struct{}
	dirs  []string
}

var loginPath atomic.Pointer[shellPathSnapshot]

// PrepareLoginPath recovers the interactive login PATH once per process.
// Status reads can continue while startup files run in the background.
func PrepareLoginPath(ctx context.Context) {
	snapshot := &shellPathSnapshot{ready: make(chan struct{})}
	if !loginPath.CompareAndSwap(nil, snapshot) {
		return
	}
	go func() {
		defer close(snapshot.ready)
		shell := os.Getenv("SHELL")
		if !filepath.IsAbs(shell) {
			shell = "/bin/zsh"
		}
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		snapshot.dirs = readLoginPath(ctx, shell)
	}()
}

func loginShellDirs() []string {
	if snapshot := loginPath.Load(); snapshot != nil {
		select {
		case <-snapshot.ready:
			return snapshot.dirs
		default:
		}
	}
	return nil
}

func waitForLoginPath(ctx context.Context) error {
	if snapshot := loginPath.Load(); snapshot != nil {
		select {
		case <-snapshot.ready:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func readLoginPath(ctx context.Context, shell string) []string {
	// A separate descriptor keeps shell banners and other startup output out
	// of the environment. Read one bounded line even if a plugin keeps it open.
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil
	}
	defer reader.Close()
	command := "/usr/bin/printenv PATH > /dev/fd/3"
	cmd := exec.CommandContext(ctx, shell, "-ilc", command)
	cmd.Dir, _ = os.UserHomeDir()
	cmd.ExtraFiles = []*os.File{writer}
	isolateProcess(cmd)
	if err := cmd.Start(); err != nil {
		writer.Close()
		return nil
	}
	writer.Close()
	stop := context.AfterFunc(ctx, func() { reader.Close() })
	defer stop()
	line, readErr := bufio.NewReaderSize(reader, 64<<10).ReadSlice('\n')
	reader.Close()
	if err := cmd.Wait(); err != nil || readErr != nil {
		return nil
	}
	var dirs []string
	for _, dir := range filepath.SplitList(strings.TrimSuffix(string(line), "\n")) {
		if filepath.IsAbs(dir) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}
