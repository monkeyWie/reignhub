package agents

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/delegation"
)

func isMissing(err error) bool { return errors.Is(err, sql.ErrNoRows) }
func userAgentBinDirs() []string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil
	}
	return []string{filepath.Join(home, ".local", "bin"), filepath.Join(home, ".npm-global", "bin"), filepath.Join(home, ".bun", "bin"), filepath.Join(home, "bin")}
}

func resolveExecutable(command string) (string, error) {
	if command == "" {
		return "", errors.New("请配置 Agent 可执行程序")
	}
	if !strings.ContainsAny(command, "/\\") {
		if path := executableIn(loginShellDirs(), command); path != "" {
			return path, nil
		}
	}
	if path, err := exec.LookPath(command); err == nil {
		return path, nil
	}
	if !strings.ContainsAny(command, "/\\") {
		if path := executableIn(agentInstallDirs(), command); path != "" {
			return path, nil
		}
	}
	return "", fmt.Errorf("未找到可执行程序 %s", command)
}

func executableIn(dirs []string, command string) string {
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		if path, err := exec.LookPath(filepath.Join(dir, command)); err == nil {
			return path
		}
	}
	return ""
}

func resolveAgentExecutable(def config.Agent) (string, error) {
	if search, ok := def.Env["PATH"]; ok && !strings.ContainsAny(def.Command, "/\\") {
		if path := executableIn(filepath.SplitList(search), def.Command); path != "" {
			return path, nil
		}
		return "", fmt.Errorf("在配置的 PATH 中未找到 %s", def.Command)
	}
	return resolveExecutable(def.Command)
}

type process struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    io.ReadCloser
	done   chan struct{}
	cancel context.CancelFunc
	once   sync.Once
}

func (p *Provider) sessionDefinition(id string) config.Agent {
	def := p.def
	def.Env = make(map[string]string, len(p.def.Env)+2)
	maps.Copy(def.Env, p.def.Env)
	def.Env[delegation.Environment] = delegation.Origin(p.id, id)
	return def
}

func spawn(parent context.Context, def config.Agent, extra []string, cwd string) (*process, error) {
	life, cancel := context.WithCancel(parent)
	cmd, err := agentCommand(life, def, extra, cwd)
	if err != nil {
		cancel()
		return nil, err
	}
	// stderr never shares the JSON-RPC channel and is not retained without a
	// bound or exposed through the provider status (it can contain credentials).
	cmd.Stderr = io.Discard
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	out, writer, err := os.Pipe()
	if err != nil {
		in.Close()
		cancel()
		return nil, err
	}
	cmd.Stdout = writer
	if err = cmd.Start(); err != nil {
		writer.Close()
		in.Close()
		out.Close()
		cancel()
		return nil, err
	}
	p := &process{cmd: cmd, in: in, out: out, cancel: cancel, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); writer.Close(); close(p.done) }()
	return p, nil
}
func (p *process) Close() error {
	p.once.Do(func() {
		p.in.Close()
		select {
		case <-p.done:
		case <-time.After(500 * time.Millisecond):
			p.cancel()
			<-p.done
		}
		p.cancel()
		p.out.Close()
	})
	return nil
}
func (p *Provider) newRuntime(ctx context.Context, id string) (runtimeAgent, error) {
	switch p.def.Protocol {
	case "acp":
		return newACP(ctx, p, id)
	case "zcode":
		rt, err := newZCode(ctx, p, id)
		if err != nil {
			return nil, err
		}
		return rt, nil
	case "pi":
		return newPi(ctx, p, id, false)
	default:
		return nil, fmt.Errorf("不支持的 Agent 协议 %q", p.def.Protocol)
	}
}

func agentCommand(life context.Context, def config.Agent, extra []string, cwd string) (*exec.Cmd, error) {
	if _, explicit := def.Env["PATH"]; !explicit {
		if err := waitForLoginPath(life); err != nil {
			return nil, err
		}
	}
	path, err := resolveAgentExecutable(def)
	if err != nil {
		return nil, err
	}
	if err := validateExecutable(path); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(life, path, append(append([]string{}, def.Args...), extra...)...)
	isolateProcess(cmd)
	cmd.Dir = cwd
	cmd.Env = agentEnvironment()
	for key, value := range def.Env {
		if strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, 0) {
			return nil, errors.New("Agent 环境配置无效")
		}
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	return cmd, nil
}
