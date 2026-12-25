package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
	"github.com/monkeyWie/reignhub/internal/system"
)

func (p *Provider) WaitReady(ctx context.Context) {
	p.mu.Lock()
	if p.client != nil && p.client.Alive() {
		p.mu.Unlock()
		return
	}
	if p.ready == nil {
		p.ready = make(chan struct{})
	}
	ready := p.ready
	p.mu.Unlock()
	select {
	case <-ready:
	case <-ctx.Done():
	}
}

func (p *Provider) notifyReadyWaitersLocked() {
	if p.ready != nil {
		close(p.ready)
		p.ready = nil
	}
}

func (p *Provider) startAppServer(ctx context.Context) error {
	p.connectMu.Lock()
	defer p.connectMu.Unlock()
	return p.connectAppServer(ctx)
}

// The caller holds connectMu across backend replacement and reconnection.
func (p *Provider) connectAppServer(ctx context.Context) error {
	p.mu.Lock()
	b, c := p.ipc, p.client
	p.mu.Unlock()
	if b == nil {
		b = newAppIPC(p)
		p.mu.Lock()
		p.ipc = b
		p.mu.Unlock()
		attempt, stop := context.WithTimeout(ctx, 3*time.Second)
		_ = b.connect(attempt)
		stop()
		go b.run()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c != nil && c.Alive() {
		return nil
	}
	app := system.FindApp(p.cfg.CodexApp)
	cli := system.FindCLI(p.cfg.CodexCLI, app)
	if cli == "" {
		return fmt.Errorf("未找到 Codex 可执行文件；请安装 Codex 或设置 codexCli")
	}
	if err := os.MkdirAll(p.cfg.DataDir, 0700); err != nil {
		return err
	}
	setup, stop := context.WithTimeout(ctx, 12*time.Second)
	defer stop()
	observe, publish := p.runtimeObserver()
	c, endpoint, err := privateRuntime(setup, cli, p.cfg.DataDir, observe)
	if err != nil {
		return fmt.Errorf("连接 Codex 私有后端失败: %w", err)
	}
	var loaded map[string]bool
	if endpoint == "local-socket" {
		loaded, err = loadedRuntimeThreads(setup, c)
		if err != nil {
			_ = c.Close()
			return err
		}
	}
	b.mu.Lock()
	b.owned = map[string]*ownedThread{}
	b.mu.Unlock()
	p.mu.Lock()
	p.usageCache.Invalidate()
	p.client, p.endpoint, p.loaded = c, endpoint, loaded
	p.notifyReadyWaitersLocked()
	p.created = map[string]*rpc.Client{}
	p.composerSettings = nil
	p.lastError = ""
	p.mu.Unlock()
	publish(c)
	go func() {
		<-c.Done()
		p.clearRuntime(c)
	}()
	return nil
}

func appIPCConnectionError(err error) error {
	switch {
	case errors.Is(err, os.ErrPermission):
		var diagnostic interface{ ConnectionGuidance() string }
		if errors.As(err, &diagnostic) {
			return fmt.Errorf("%s：%w", diagnostic.ConnectionGuidance(), err)
		}
		return fmt.Errorf("Codex 连接访问被拒绝，请确认 ReignHub 与 Codex App 由同一用户以相同权限级别运行：%w", err)
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("Codex 连接服务尚未启动，请先打开 Codex：%w", err)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("连接 Codex 超时，请稍后重试：%w", err)
	default:
		return fmt.Errorf("连接 Codex 失败：%w", err)
	}
}

func (p *Provider) runtimeObserver() (rpc.Observer, func(*rpc.Client)) {
	var bound atomic.Pointer[rpc.Client]
	return func(m rpc.Message, reply func(context.Context, any) error) {
		p.observeMu.Lock()
		defer p.observeMu.Unlock()
		p.mu.Lock()
		client := bound.Load()
		current := client != nil && client == p.client
		p.mu.Unlock()
		if current {
			p.observe(m, reply)
		}
	}, bound.Store
}

func (p *Provider) clearRuntime(client *rpc.Client) {
	p.observeMu.Lock()
	defer p.observeMu.Unlock()
	p.mu.Lock()
	current := p.client == client
	p.mu.Unlock()
	if current {
		p.clearRoute("service")
	}
}

type serverWriteOutcome struct{ error }

func (*serverWriteOutcome) OutcomeUnknown() bool { return true }

func serverWriteError(method string, err error) error {
	var rejection *rpc.Error
	if err == nil {
		return nil
	}
	if errors.As(err, &rejection) {
		var details turnError
		if (method == "turn/start" || method == "turn/steer") && json.Unmarshal(rejection.Data, &details) == nil {
			if details.Message == "" {
				details.Message = rejection.Message
			}
			code := details.failureCode()
			if safe := provider.FailureMessage(code); safe != "" {
				return &provider.Failure{Code: code, Cause: errors.New(safe)}
			}
		}
		return err
	}
	return &serverWriteOutcome{fmt.Errorf("%s 的结果待确认，请检查 Codex 中的执行状态: %w", method, err)}
}

func (p *Provider) threadWrite(ctx context.Context, c *rpc.Client, method string, params, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return serverWriteError(method, c.Call(ctx, method, params, result))
}
