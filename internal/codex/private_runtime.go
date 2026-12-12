package codex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/monkeyWie/reignhub/internal/rpc"
	"github.com/monkeyWie/reignhub/internal/system"
)

func privateSocketPath(dir string) (string, error) {
	return filepath.Abs(filepath.Join(dir, "codex-runtime", "host.sock"))
}

func privateServerArgs(path string) []string {
	return []string{"-c", "features.code_mode_host=true", "app-server", "--listen", "unix://" + path}
}

// Codex owns the socket rendezvous, validates local peers and refuses to bind
// over a live server. The stable location scopes it to a single Hub data directory.
func privateRuntime(ctx context.Context, cli, dir string, observe rpc.Observer) (*rpc.Client, string, error) {
	path, err := privateSocketPath(dir)
	if err != nil {
		return nil, "", err
	}
	if _, err = os.Lstat(path); err == nil {
		attempt, stop := context.WithTimeout(ctx, 2*time.Second)
		client, err := dialPrivateRuntime(attempt, cli, path, observe)
		stop()
		if err == nil {
			return client, "local-socket", nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, "", err
	} else {
		// Older Codex versions only offer stdio. Keep their existing execution
		// path, but never fall back on a transient error from a known socket.
		help := exec.CommandContext(ctx, cli, "app-server", "--help")
		system.HideConsole(help)
		usage, err := help.Output()
		if err != nil {
			return nil, "", err
		}
		if !bytes.Contains(usage, []byte("unix://")) || !bytes.Contains(usage, []byte("proxy")) {
			cmd := exec.Command(cli, "-c", "features.code_mode_host=true", "app-server", "--listen", "stdio://")
			system.HideConsole(cmd)
			c, err := rpc.StartProcess(ctx, cmd, observe)
			return c, "stdio", err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	cmd := exec.Command(cli, privateServerArgs(path)...)
	if err := startDetachedRuntime(cmd); err != nil {
		return nil, "", err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		var startupErr error
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		case err := <-exited:
			startupErr = fmt.Errorf("Codex 后端在连接前退出 (%v)", err)
		case <-tick.C:
		}
		if _, err := os.Lstat(path); err == nil {
			c, err := dialPrivateRuntime(ctx, cli, path, observe)
			if err == nil {
				return c, "local-socket", nil
			}
			if startupErr != nil {
				return nil, "", errors.Join(startupErr, err)
			}
		}
		if startupErr != nil {
			return nil, "", startupErr
		}
	}
}

// The official proxy speaks raw WebSocket bytes over stdio and performs
// platform-specific socket resolution. Closing this pipe only closes the proxy.
func dialPrivateRuntime(ctx context.Context, cli, path string, observe rpc.Observer) (*rpc.Client, error) {
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cmd := exec.Command(cli, "app-server", "proxy", "--sock", path)
		system.HideConsole(cmd)
		in, out := net.Pipe()
		cmd.Stdin = out
		stdout, err := cmd.StdoutPipe()
		if err == nil {
			err = cmd.Start()
		}
		if err != nil {
			in.Close()
			out.Close()
			return nil, err
		}
		go func() {
			_, _ = io.Copy(out, stdout)
			out.Close()
			stdout.Close()
			_ = cmd.Wait()
		}()
		return &privateProxyConn{Conn: in, process: cmd.Process}, nil
	}}
	return rpc.DialLocal(ctx, transport, observe)
}

type privateProxyConn struct {
	net.Conn
	process *os.Process
	once    sync.Once
}

func (c *privateProxyConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { _ = c.process.Kill() })
	return err
}

func loadedRuntimeThreads(ctx context.Context, c *rpc.Client) (map[string]bool, error) {
	loaded := make(map[string]bool)
	cursor := ""
	seen := map[string]bool{}
	for len(seen) < 256 {
		var page struct {
			Data       []string
			NextCursor string
		}
		params := map[string]any{"limit": 100}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if err := c.Call(ctx, "thread/loaded/list", params, &page); err != nil {
			return nil, err
		}
		for _, id := range page.Data {
			loaded[id] = true
		}
		cursor = page.NextCursor
		if cursor == "" {
			return loaded, nil
		}
		if seen[cursor] {
			break
		}
		seen[cursor] = true
	}
	return nil, errors.New("无法完整读取 Codex 后端已加载的会话")
}
