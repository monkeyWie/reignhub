package control

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/terminal"
)

type remoteIdentityKey struct{}

// WithRemoteIdentity is set by the authenticated transport, never by RPC JSON.
func WithRemoteIdentity(ctx context.Context, identity string) context.Context {
	return context.WithValue(ctx, remoteIdentityKey{}, identity)
}

func (d *Dispatcher) terminal(ctx context.Context, r Request) (any, error) {
	if d.Terminals == nil {
		return nil, &ResponseError{Code: "TERMINAL_UNSUPPORTED", Message: "此设备版本不支持终端，请更新被控端 ReignHub"}
	}
	owner, remote := ctx.Value(remoteIdentityKey{}).(string)
	if remote && (owner == "" || d.RemoteTerminalAllowed == nil || !d.RemoteTerminalAllowed()) {
		return nil, &ResponseError{Code: "TERMINAL_DENIED", Message: "请在被控设备的「设置 → 连接」中开启远程终端"}
	}
	if remote {
		owner = "remote:" + owner
	} else {
		owner = "local"
	}
	var p terminal.Params
	if len(r.Params) > 0 && json.Unmarshal(r.Params, &p) != nil {
		return nil, errors.New("无效终端参数")
	}
	scope := terminal.Scope{Owner: owner}
	if r.Provider != "" {
		var err error
		scope, err = d.legacyTerminalScope(owner, r, p)
		if err != nil {
			return nil, err
		}
	} else if r.Session != "" || p.DraftID != "" {
		return nil, errors.New("无效终端范围")
	}
	switch r.Method {
	case "terminal.profiles":
		return terminal.Profiles(ctx)
	case "terminal.open", "terminal.openProfile":
		if (r.Method == "terminal.openProfile") != (p.Profile != "") {
			return nil, errors.New("无效终端配置")
		}
		return d.Terminals.Open(ctx, scope, p, func(ctx context.Context) (string, error) {
			dir := p.CWD
			if r.Provider != "" {
				var err error
				dir, err = d.legacyTerminalDirectory(ctx, r, p)
				if err != nil {
					return "", err
				}
			}
			if !filepath.IsAbs(dir) {
				return "", errors.New("请选择设备上的绝对目录")
			}
			info, err := os.Stat(dir)
			if err != nil || !info.IsDir() {
				return "", errors.New("工作目录不存在或无法访问")
			}
			return dir, nil
		})
	case "terminal.attach":
		return d.Terminals.Attach(ctx, scope, p)
	case "terminal.read":
		return d.Terminals.Read(ctx, scope, p)
	case "terminal.input":
		return nil, d.Terminals.Input(ctx, scope, p)
	case "terminal.resize":
		return nil, d.Terminals.Resize(ctx, scope, p)
	case "terminal.detach":
		return nil, d.Terminals.Detach(ctx, scope, p)
	case "terminal.close":
		wait, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		err := d.Terminals.Terminate(wait, scope, p)
		if errors.Is(err, context.DeadlineExceeded) {
			err = terminal.ErrCloseUnconfirmed
		}
		return nil, err
	case "terminal.closeStatus":
		return nil, d.Terminals.CloseStatus(ctx, scope, p)
	default:
		return nil, errors.New("不支持的终端操作")
	}
}

// Earlier controllers use a Provider grant and a native session or draft ID.
// Keep those shells isolated from device-scoped terminals throughout their lifetime.
func (d *Dispatcher) legacyTerminalScope(owner string, r Request, p terminal.Params) (terminal.Scope, error) {
	if d.Providers[r.Provider] == nil {
		return terminal.Scope{}, errors.New("请选择有效会话")
	}
	if d.ProviderEnabled != nil && !d.ProviderEnabled(r.Provider) {
		return terminal.Scope{}, errors.New("此 Agent 已在本机关闭")
	}
	scope := terminal.Scope{Owner: owner, Provider: r.Provider, Session: "session:" + r.Session}
	if p.DraftID != "" {
		if r.Session != "" || len(p.DraftID) != 64 {
			return terminal.Scope{}, errors.New("无效项目草稿")
		}
		if _, err := hex.DecodeString(p.DraftID); err != nil {
			return terminal.Scope{}, errors.New("无效项目草稿")
		}
		scope.Session = "draft:" + p.DraftID
	} else if r.Session == "" || p.CWD != "" {
		return terminal.Scope{}, errors.New("请选择有效会话")
	}
	return scope, nil
}

func (d *Dispatcher) legacyTerminalDirectory(ctx context.Context, r Request, p terminal.Params) (string, error) {
	agent := d.Providers[r.Provider]
	if p.DraftID != "" {
		if !agent.Status(ctx).Capabilities.Create {
			return "", errors.New("此 Agent 不支持新建会话")
		}
		return p.CWD, nil
	}
	t, err := agent.Transcript(ctx, r.Session, "")
	if err != nil {
		return "", err
	}
	if t.Session.ID != r.Session {
		return "", errors.New("会话不存在")
	}
	if dir := strings.TrimSpace(t.Session.CWD); dir != "" {
		return dir, nil
	}
	return strings.TrimSpace(t.Session.ProjectDir), nil
}
