package terminal

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// These operations share the authenticated terminal scope. They never create
// an interactive tab or pass file names through shell interpolation.
type Command struct {
	ID   string   `json:"id"`
	Argv []string `json:"argv"`
	CWD  string   `json:"cwd,omitempty"`
}

type CommandResult struct {
	ExitCode  int    `json:"exitCode"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated,omitempty"`
}

type commandUnconfirmed string

func (e commandUnconfirmed) Error() string      { return string(e) }
func (commandUnconfirmed) OutcomeUnknown() bool { return true }

type commandOutput struct {
	buf       bytes.Buffer
	truncated bool
}

func (o *commandOutput) Write(b []byte) (int, error) {
	n := min(len(b), 64<<10-o.buf.Len())
	o.buf.Write(b[:n])
	o.truncated = o.truncated || n < len(b)
	return len(b), nil
}

func directPath(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path, "~"), "/"))
	}
	if !filepath.IsAbs(path) || len(path) > 8192 || strings.IndexByte(path, 0) >= 0 {
		return "", errors.New("请使用绝对路径或 ~/ 开头的路径")
	}
	return filepath.Clean(path), nil
}

func (m *Manager) Execute(ctx context.Context, scope Scope, p Command) (CommandResult, error) {
	var out CommandResult
	if !validID(p.ID) || scope.Owner == "" || len(p.Argv) == 0 || len(p.Argv) > 256 || p.Argv[0] == "" {
		return out, errors.New("无效命令")
	}
	if p.CWD == "" {
		p.CWD = "~"
	}
	cwd, err := directPath(p.CWD)
	if err != nil {
		return out, err
	}
	life, stop := context.WithTimeout(ctx, 2*time.Minute)
	defer stop()
	m.mu.Lock()
	if m.closed || m.retired[p.ID].Owner != "" || m.entries[p.ID] != nil || len(m.retired)+len(m.entries) >= maxRetired {
		m.mu.Unlock()
		return out, ErrMissing
	}
	if len(m.commands) >= 4 {
		m.mu.Unlock()
		return out, errors.New("正在执行的命令过多")
	}
	if m.commands == nil {
		m.commands = make(map[string]context.CancelFunc)
	}
	// Reserve before start. A late duplicate cannot execute the command again.
	m.retired[p.ID] = scope
	m.commands[p.ID] = stop
	m.mu.Unlock()
	defer func() { m.mu.Lock(); delete(m.commands, p.ID); m.mu.Unlock() }()
	done := context.AfterFunc(m.ctx, stop)
	defer done()
	cmd := exec.CommandContext(life, p.Argv[0], p.Argv[1:]...)
	cmd.Dir = cwd
	prepareCommand(cmd)
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr commandOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	if life.Err() != nil {
		return out, commandUnconfirmed("命令已取消或超时，请检查目标设备上的执行结果")
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		if cmd.Process != nil {
			return out, commandUnconfirmed("无法确认命令结果，请检查目标设备")
		}
		return out, errors.New("无法启动命令，请检查程序路径、工作目录和权限")
	}
	return CommandResult{ExitCode: cmd.ProcessState.ExitCode(), Stdout: stdout.buf.String(), Stderr: stderr.buf.String(), Truncated: stdout.truncated || stderr.truncated}, nil
}

// StopDirect cancels outstanding work when the host withdraws terminal access.
func (m *Manager) StopDirect() {
	m.mu.Lock()
	for _, stop := range m.commands {
		stop()
	}
	files := m.files
	m.files = nil
	m.mu.Unlock()
	for _, file := range files {
		file.cancel()
	}
}
