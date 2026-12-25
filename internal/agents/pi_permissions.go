package agents

import (
	"errors"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/store"
)

func piPermissionControl(selected provider.PermissionMode) provider.ComposerControl {
	c := provider.ComposerControl{ID: "permission", Kind: "permission", Label: "权限", Selected: string(selected), SelectedPermission: selected,
		Choices: []provider.ComposerChoice{
			{ID: "read-only", PermissionMode: provider.PermissionReadOnly, Label: "只读", Description: "仅读取和搜索，阻止写入和命令执行"},
			{ID: "ask", PermissionMode: provider.PermissionAsk, Label: "请求批准", Description: "读取和搜索直接执行，其他工具请求批准"},
			{ID: "full", PermissionMode: provider.PermissionFull, Label: "完全访问", Description: "允许 Pi 工具直接执行", FullAccess: true},
		}}
	provider.NormalizePermissionControl(&c)
	return c
}

func (r *piRuntime) permissionKey() string {
	return "pi-tool-permission/" + r.host.id + "/" + r.localID
}

func (r *piRuntime) loadPermission() error {
	r.permissionMode = provider.PermissionAsk
	if r.localID == "" {
		return nil
	}
	db, err := store.Open(r.host.path())
	if err != nil {
		return err
	}
	defer db.Close()
	err = db.Get(r.permissionKey(), &r.permissionMode)
	if isMissing(err) {
		return nil
	}
	if err != nil {
		return err
	}
	switch r.permissionMode {
	case provider.PermissionAsk, provider.PermissionReadOnly, provider.PermissionFull:
		return nil
	default:
		return errors.New("无法读取此 Pi 会话的工具权限")
	}
}

func (r *piRuntime) setPermission(mode provider.PermissionMode) error {
	db, err := store.Open(r.host.path())
	if err != nil {
		return err
	}
	defer db.Close()
	if err = db.Put(r.permissionKey(), mode); err != nil {
		return err
	}
	r.mu.Lock()
	r.permissionMode = mode
	r.mu.Unlock()
	return nil
}
