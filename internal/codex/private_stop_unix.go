//go:build (darwin && !ios) || (linux && !android)

package codex

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

const canStopPrivateListener = true

func stopPrivateListener(ctx context.Context, _ string, path string, detach func()) error {
	// Codex can publish a symlink to a shorter Unix socket name.
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", real)
	if err != nil {
		return err
	}
	defer conn.Close()
	raw, err := conn.(*net.UnixConn).SyscallConn()
	if err != nil {
		return err
	}
	var pid int
	var peerErr error
	if err := raw.Control(func(fd uintptr) { pid, peerErr = privateSocketPeer(int(fd)) }); err != nil {
		return err
	}
	if peerErr != nil {
		return peerErr
	}
	if pid <= 1 {
		return errPrivateOwner
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	defer process.Release()
	args, err := privateProcessArgs(pid)
	if err != nil {
		return err
	}
	if len(args) < 2 || !slices.Equal(args[1:], privateServerArgs(path)) {
		return errPrivateOwner
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := process.Signal(syscall.SIGTERM); err != nil {
		return err
	}
	// Graceful shutdown can wait for connected clients, including our proxy.
	detach()
	_ = conn.Close()
	grace := time.NewTimer(3 * time.Second)
	defer grace.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		err := process.Signal(syscall.Signal(0))
		if errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH) {
			return nil
		}
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		case <-grace.C:
			// Some versions drain indefinitely. Only escalate the confirmed
			// restart while the process still has the private launch arguments.
			current, err := privateProcessArgs(pid)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
					return nil
				}
				return err
			}
			if !slices.Equal(current, args) {
				return errPrivateOwner
			}
			if err := process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				return err
			}
		}
	}
}
