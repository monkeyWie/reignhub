package agents

import (
	"context"
	"errors"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/appdb"
)

type removalOutcomeUnknown struct{ error }

func (*removalOutcomeUnknown) OutcomeUnknown() bool { return true }

type nativeSessionDeleter interface {
	deleteSession(context.Context, string) error
}

func (p *Provider) RemoveSession(ctx context.Context, id string, opts provider.RemovalOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	s := p.sessions[id]
	if s == nil || p.removed[id] || s.nativeMissing {
		p.mu.Unlock()
		return errors.New("会话不存在")
	}
	if len(s.pending) > 0 {
		p.mu.Unlock()
		return errors.New("请先处理待发送消息")
	}
	if s.sending || s.opening || s.configuring || s.removing || provider.SessionBusy(s.Session) {
		p.mu.Unlock()
		return errors.New("会话正在执行或恢复，请结束后再移除")
	}
	deleter, ok := p.probe.(nativeSessionDeleter)
	native := s.NativeID
	if opts.DeleteOriginal && (!ok || !p.caps.SessionDelete || native == "" || !p.probe.Alive()) {
		p.mu.Unlock()
		return errors.New("此 Agent 不支持删除原会话")
	}
	// Keep the session listed but prevent a send or restore until the write settles.
	s.removing = true
	p.mu.Unlock()

	var err error
	if opts.DeleteOriginal {
		err = deleter.deleteSession(ctx, native)
	}
	if err == nil {
		err = appdb.DetachSession(ctx, p.path(), p.id, id)
		if err != nil && opts.DeleteOriginal {
			// The Agent already acknowledged deletion. Never offer to replay it.
			err = &removalOutcomeUnknown{err}
		}
	}
	p.mu.Lock()
	s.removing = false
	var rt runtimeAgent
	if err == nil {
		if p.removed == nil {
			p.removed = map[string]bool{}
		}
		p.removed[id] = true
		rt = s.runtime
		s.runtime = nil
	}
	p.mu.Unlock()
	if rt != nil {
		_ = rt.Close()
	}
	return err
}
