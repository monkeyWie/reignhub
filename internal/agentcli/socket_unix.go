//go:build (darwin && !ios) || (linux && !android)

package agentcli

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func endpoint(create bool) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".reignhub")
	if create {
		if err = os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return "", err
		}
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() || fi.Mode().Perm()&0077 != 0 || int(fi.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return "", os.ErrPermission
	}
	return filepath.Join(dir, "agent.sock"), nil
}
func listen() (net.Listener, error) {
	path, err := endpoint(true)
	if err != nil {
		return nil, err
	}
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, os.ErrExist
		}
		c, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			c.Close()
			return nil, os.ErrExist
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, err
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	}
	return net.Listen("unix", path)
}
func dial(ctx context.Context) (net.Conn, error) {
	path, err := endpoint(false)
	if err != nil {
		return nil, err
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", path)
}
