package control

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/workspace"
)

func (d *Dispatcher) writeProject(ctx context.Context, p provider.Provider, r Request) (provider.Project, error) {
	manager, ok := p.(provider.ProjectManager)
	if !ok || !p.Status(ctx).Capabilities.ProjectManage {
		return provider.Project{}, errors.New("此 Agent 不支持管理项目")
	}
	var project provider.Project
	key := r.ID
	if r.Method == "project.sync" {
		var source provider.ProjectRef
		if json.Unmarshal(r.Params, &source) != nil || source.ID == "" {
			return project, errors.New("无效的来源项目")
		}
		owner, ok := d.Providers[source.Provider].(provider.ProjectManager)
		if !ok || d.ProviderEnabled != nil && !d.ProviderEnabled(source.Provider) {
			return project, errors.New("来源 Agent 无法读取项目")
		}
		current, err := owner.ReadProject(ctx, source.ID)
		if err != nil {
			return project, err
		}
		if source.Provider == r.Provider {
			return current, nil
		}
		if current.Origin != nil {
			return project, errors.New("请选择原始项目")
		}
		project = current
		project.ID = ""
		project.Origin = &source
		existing, err := manager.Projects(ctx)
		if err != nil {
			return project, err
		}
		for _, item := range existing {
			if item.Origin != nil && *item.Origin == source {
				if item.Name == current.Name && slices.Equal(item.Roots, current.Roots) {
					return item, nil
				}
				project.ID = item.ID
				break
			}
		}
		key = fmt.Sprintf("reignhub-sync-%x", sha256.Sum256([]byte(source.Provider+"\x00"+source.ID+"\x00"+r.Provider)))
	} else {
		if err := json.Unmarshal(r.Params, &project); err != nil {
			return project, err
		}
		if project.Origin != nil {
			return project, errors.New("请编辑来源项目")
		}
		if project.ID != "" {
			current, err := manager.ReadProject(ctx, project.ID)
			if err != nil {
				return project, err
			}
			if current.Origin != nil {
				return project, errors.New("请编辑来源项目")
			}
		}
	}
	if len(project.Roots) == 0 || len(project.Roots) > 256 {
		return project, errors.New("请选择 1 至 256 个目录")
	}
	seen := map[string]bool{}
	for i, path := range project.Roots {
		if err := ctx.Err(); err != nil {
			return project, err
		}
		if !filepath.IsAbs(path) {
			return project, errors.New("请选择设备上的绝对路径")
		}
		info, err := os.Stat(path)
		if err != nil {
			return project, err
		}
		if !info.IsDir() {
			return project, errors.New("所选路径不是目录")
		}
		canonical := workspace.CanonicalPath(path)
		if seen[canonical] {
			return project, errors.New("重复的项目目录")
		}
		seen[canonical] = true
		project.Roots[i] = filepath.Clean(path)
	}
	project.Root = project.Roots[0]
	project.Name = strings.TrimSpace(project.Name)
	if project.Name == "" {
		project.Name = filepath.Base(project.Root)
	}
	if utf8.RuneCountInString(project.Name) > 200 || strings.ContainsFunc(project.Name, unicode.IsControl) {
		return project, errors.New("无效的项目名称")
	}
	return manager.SaveProject(ctx, project, key)
}
