package codex

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/monkeyWie/reignhub/internal/system"
)

var errPrivateOwner = errors.New("无法确认 ReignHub 专用的 Codex 后台进程")

// RestartRuntime is an explicit host action. Normal Close only detaches.
func (p *Provider) RestartRuntime(ctx context.Context) error {
	if !p.connectMu.TryLock() {
		return errors.New("Codex 正在连接或重启，请稍后再试")
	}
	defer p.connectMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	p.mu.Lock()
	c, endpoint := p.client, p.endpoint
	p.mu.Unlock()
	if c == nil || !c.Alive() {
		return errors.New("Codex 后台连接已变化，请等待重新连接后重试")
	}
	cli := system.FindCLI(p.cfg.CodexCLI, system.FindApp(p.cfg.CodexApp))
	if cli == "" {
		return errors.New("未找到用于重启的 Codex 可执行文件")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	switch endpoint {
	case "local-socket":
		path, err := privateSocketPath(p.cfg.DataDir)
		if err != nil {
			return err
		}
		if err := stopPrivateListener(ctx, cli, path, func() { _ = c.Close() }); err != nil {
			return fmt.Errorf("无法停止 Codex 后台：%w", err)
		}
	case "stdio":
		_ = c.Close()
	default:
		return errPrivateOwner
	}
	timer := time.NewTimer(12 * time.Second)
	defer timer.Stop()
	select {
	case <-c.Done():
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return errors.New("Codex 后台仍在退出，请稍后查看状态")
	}
	p.clearRoute("service")
	return p.connectAppServer(ctx)
}
