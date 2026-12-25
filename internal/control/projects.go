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
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/workspace"
)

func (d *Dispatcher) writeProject(ctx context.Context, p provider.Provider, r Request) (provider.Project, error) {
	ctx, cancel := context.WithTimeout(ctx, projectWriteTimeout)
	defer cancel()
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
				if item.Name == current.Name && slices.EqualFunc(item.Roots, current.Roots, workspace.SameProjectRoot) {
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

const (
	ProjectMissing     = "PROJECT_MISSING"
	ProjectAmbiguous   = "PROJECT_AMBIGUOUS"
	ProjectUnavailable = "PROJECT_UNAVAILABLE"
	ProjectUnconfirmed = "PROJECT_UNCONFIRMED"
)

// A verified working directory and up to 256 configured project roots.
const MaxMatchKeys = 257

type ProjectMatch struct {
	Keys []string `json:"keys"`
}

const (
	MatchUnique    = "matched"
	MatchMissing   = "missing"
	MatchAmbiguous = "ambiguous"
)

type checkoutMatch struct {
	dir   string
	state string
}

// Discovery and creation both resolve a live catalogue. The read returns only
// independent outcomes. A write checks the ordered subset selected by the Agent.
func (d *Dispatcher) matchWorkspace(ctx context.Context, p provider.Provider, r Request) (any, error) {
	var request ProjectMatch
	if json.Unmarshal(r.Params, &request) != nil || len(request.Keys) == 0 || len(request.Keys) > MaxMatchKeys {
		return nil, errors.New("无效的项目匹配请求")
	}
	read, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	matches, err := d.matchDirectories(read, request.Keys)
	if err != nil {
		return nil, err
	}
	if err := read.Err(); err != nil {
		return nil, err
	}
	if r.Method == "project.match" {
		states := make([]string, len(matches))
		for i, m := range matches {
			states[i] = m.state
		}
		return states, nil
	}
	dirs := make([]string, len(matches))
	for i, m := range matches {
		switch m.state {
		case MatchUnique:
			dirs[i] = m.dir
		case MatchAmbiguous:
			return nil, &ResponseError{Code: ProjectAmbiguous, Message: "目标设备上有多个匹配的工作目录"}
		default:
			return nil, &ResponseError{Code: ProjectMissing, Message: "目标设备没有匹配的仓库和工作目录"}
		}
	}
	var session provider.Session
	if len(dirs) == 1 {
		session, err = p.Create(ctx, provider.CreateOptions{CWD: dirs[0]})
	} else if creator, ok := p.(provider.WorkspaceCreator); ok {
		session, err = creator.CreateWorkspace(ctx, dirs)
	} else {
		return nil, errors.New("此 Agent 不支持多个工作目录")
	}
	if err != nil {
		return nil, err
	}
	var check workspace.Resolver
	for i, dir := range dirs {
		if (i == 0 && !workspace.SameProjectRoot(workspace.CanonicalPath(session.CWD), dir)) || check.CheckoutKey(dir) != request.Keys[i] {
			return nil, &ResponseError{Code: ProjectUnconfirmed, Message: "新会话的工作目录未确认，请检查目标设备"}
		}
	}
	return session, nil
}

func (d *Dispatcher) matchDirectories(ctx context.Context, keys []string) ([]checkoutMatch, error) {
	byRepo := map[string][]int{}
	seen := map[string]bool{}
	matches := make([]checkoutMatch, len(keys))
	for i, key := range keys {
		repo, _, ok := strings.Cut(strings.TrimPrefix(key, "git:"), ":")
		if !ok || !strings.HasPrefix(key, "git:") || len(repo) != 64 || len(key) > 4096 || seen[key] {
			return nil, errors.New("无效或重复的仓库标识")
		}
		seen[key] = true
		byRepo[repo] = append(byRepo[repo], i)
		matches[i].state = MatchMissing
	}
	var resolver workspace.Resolver
	for id, p := range d.Providers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if d.ProviderEnabled != nil && !d.ProviderEnabled(id) {
			continue
		}
		lister, ok := p.(provider.ProjectLister)
		if !ok {
			continue
		}
		status := p.Status(ctx)
		if !status.Ready() || !status.Capabilities.ProjectList {
			continue
		}
		list := lister.Projects
		if live, ok := p.(provider.LiveProjectLister); ok {
			list = live.LiveProjects
		}
		projects, err := list(ctx)
		if err != nil {
			return nil, &ResponseError{Code: ProjectUnavailable, Message: "无法确认目标设备上的项目列表"}
		}
		for _, project := range projects {
			roots := project.Roots
			if len(roots) == 0 {
				roots = []string{project.Root}
			}
			for _, root := range roots {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				repo, _, _ := strings.Cut(strings.TrimPrefix(resolver.CheckoutKey(root), "git:"), ":")
				for _, i := range byRepo[repo] {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
					m := &matches[i]
					if m.state == MatchAmbiguous {
						continue
					}
					dir := resolver.MatchCheckout(root, keys[i])
					if dir == "" {
						continue
					}
					if m.dir != "" && !workspace.SameProjectRoot(m.dir, dir) {
						m.state = MatchAmbiguous
						continue
					}
					m.dir, m.state = dir, MatchUnique
				}
			}
		}
	}
	return matches, nil
}
