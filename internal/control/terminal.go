package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
	scope := terminal.Scope{Owner: owner}
	if r.Provider != "" || r.Session != "" {
		return nil, errors.New("无效终端范围")
	}
	var p terminal.Params
	if len(r.Params) > 0 && json.Unmarshal(r.Params, &p) != nil {
		return nil, errors.New("无效终端参数")
	}
	switch r.Method {
	case "terminal.profiles":
		read, cancel := context.WithTimeout(ctx, terminalProfilesTimeout)
		defer cancel()
		return terminal.Profiles(read)
	case "terminal.open", "terminal.openProfile":
		if (r.Method == "terminal.openProfile") != (p.Profile != "") {
			return nil, errors.New("无效终端配置")
		}
		return d.Terminals.Open(ctx, scope, p, func(ctx context.Context) (string, error) {
			dir := p.CWD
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
		wait, cancel := context.WithTimeout(ctx, terminalCloseTimeout)
		defer cancel()
		err := d.Terminals.Terminate(wait, scope, p)
		if errors.Is(err, context.DeadlineExceeded) {
			err = terminal.ErrCloseUnconfirmed
		}
		return nil, err
	case "terminal.closeStatus":
		wait, cancel := context.WithTimeout(ctx, terminalCloseStatusTimeout)
		defer cancel()
		err := d.Terminals.CloseStatus(wait, scope, p)
		if errors.Is(err, context.DeadlineExceeded) {
			err = terminal.ErrCloseUnconfirmed
		}
		return nil, err
	default:
		return nil, errors.New("不支持的终端操作")
	}
}

const (
	terminalProfilesTimeout    = 10 * time.Second
	terminalCloseTimeout       = 6 * time.Second
	terminalCloseStatusTimeout = 3 * time.Second
)

// Device Link has its own host consent. An interactive shell grant cannot
// authorize these calls, even when both capabilities use the same manager.
func (d *Dispatcher) checkDeviceLink(ctx context.Context) error {
	if d.Terminals == nil || d.DeviceLinkAllowed == nil {
		return &ResponseError{Code: "DEVICE_LINK_UNSUPPORTED", Message: "请更新被控电脑上的 ReignHub 以使用设备互联"}
	}
	owner, _ := ctx.Value(remoteIdentityKey{}).(string)
	if owner == "" || !d.DeviceLinkAllowed() {
		return &ResponseError{Code: "DEVICE_LINK_DENIED", Message: "请在被控电脑的「设置 → 连接」中开启设备互联"}
	}
	return nil
}

func (d *Dispatcher) deviceLink(ctx context.Context, r Request) (any, error) {
	if err := d.checkDeviceLink(ctx); err != nil {
		return nil, err
	}
	if r.Provider != "" || r.Session != "" {
		return nil, errors.New("无效设备互联范围")
	}
	owner, _ := ctx.Value(remoteIdentityKey{}).(string)
	scope := terminal.Scope{Owner: "remote:" + owner}
	switch r.Method {
	case "deviceLink.exec":
		var command terminal.Command
		if len(r.Params) > 128<<10 || json.Unmarshal(r.Params, &command) != nil {
			return nil, errors.New("无效命令参数")
		}
		return d.Terminals.Execute(ctx, scope, command)
	case "deviceLink.fileOpen", "deviceLink.fileBlock", "deviceLink.fileFinish", "deviceLink.fileAbort":
		var file terminal.FileRequest
		if json.Unmarshal(r.Params, &file) != nil {
			return nil, errors.New("无效文件参数")
		}
		return d.Terminals.File(ctx, scope, r.Method, file)
	}
	return nil, errors.New("不支持的设备互联操作")
}
