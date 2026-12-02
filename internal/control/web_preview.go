package control

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/internal/webpreview"
)

func (d *Dispatcher) webPreview(ctx context.Context, r Request) (any, error) {
	if d.Preview == nil {
		return nil, errors.New("请更新被控端 ReignHub 以使用端口预览")
	}
	owner, remote := ctx.Value(remoteIdentityKey{}).(string)
	if remote && (owner == "" || strings.HasPrefix(r.Method, "host.")) {
		return nil, errors.New("设备未获授权")
	}
	if r.Method == "preview.list" {
		return d.Preview.Shared(), nil
	}
	var p webpreview.Request
	if err := json.Unmarshal(r.Params, &p); err != nil {
		return nil, err
	}
	switch r.Method {
	case "preview.check":
		u, err := webpreview.Parse(p.URL)
		if err != nil {
			return nil, err
		}
		if remote && (d.RemotePreviewAllowed == nil || !d.RemotePreviewAllowed()) && !slices.Contains(d.Preview.Shared(), webpreview.Origin(u)) {
			return nil, errors.New("请在被控端的端口面板共享此网页服务")
		}
		return true, nil
	case "host.preview.share", "host.preview.unshare":
		return nil, d.Preview.Share(p.URL, r.Method == "host.preview.share")
	default:
		return d.Preview.Call(ctx, owner, r.Method, p, !remote || (d.RemotePreviewAllowed != nil && d.RemotePreviewAllowed()))
	}
}
