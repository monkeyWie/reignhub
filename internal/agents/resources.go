package agents

import (
	"context"
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
)

func (p *Provider) ComposerResources(ctx context.Context, cwd string) ([]provider.ComposerResource, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	rt := p.probe
	if s := p.sessions[provider.ResourceSession(ctx)]; s != nil && !s.removing &&
		(cwd == "" || filepath.Clean(s.Session.CWD) == filepath.Clean(cwd)) {
		if active, ok := s.runtime.(*piRuntime); ok && active.Alive() {
			rt = active
		}
	}
	p.mu.Unlock()
	if rt == nil || !rt.Alive() {
		return nil, provider.ErrUnavailable
	}
	switch r := rt.(type) {
	case *zcodeRuntime:
		return r.resources(ctx, cwd)
	case *piRuntime:
		return r.resources(ctx)
	default:
		// ACP's available_commands_update does not distinguish skills from
		// interactive commands. Only advertise resources with a native source.
		return []provider.ComposerResource{}, nil
	}
}

func (rt *piRuntime) resources(ctx context.Context) ([]provider.ComposerResource, error) {
	read, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	data, err := rt.request(read, map[string]any{"type": "get_commands"})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var response struct {
		Commands []struct {
			Name, Source string
			SourceInfo   struct{ Scope string }
		}
	}
	if err != nil || json.Unmarshal(data, &response) != nil {
		return nil, provider.ErrUnavailable
	}
	list := provider.ResourceList{Items: []provider.ComposerResource{}}
	for _, command := range response.Commands {
		// A draft uses the existing probe. Its project is unrelated to the
		// draft, so only user-wide skills are known to be available there.
		if command.Source != "skill" || rt.localID == "" && command.SourceInfo.Scope != "user" {
			continue
		}
		if name, ok := strings.CutPrefix(command.Name, "skill:"); ok {
			if err := list.Add(provider.ComposerResource{Kind: "skill", Name: name}); err != nil {
				return nil, err
			}
		}
	}
	return list.Items, nil
}

func (r *zcodeRuntime) resources(ctx context.Context, cwd string) ([]provider.ComposerResource, error) {
	if !filepath.IsAbs(cwd) {
		return []provider.ComposerResource{}, nil
	}
	workspace := map[string]string{"workspacePath": cwd, "workspaceKey": cwd}
	return provider.ReadResourceLists(ctx, func(read context.Context) ([]provider.ComposerResource, error) {
		var reply struct {
			Skills []struct {
				Name, Path string
				Enabled    bool
			}
		}
		if err := r.client.Call(read, "skills/referenceCatalog", map[string]any{"workspace": workspace}, &reply); err != nil {
			return nil, err
		}
		var list provider.ResourceList
		for _, skill := range reply.Skills {
			if !skill.Enabled || skill.Path == "" {
				continue
			}
			if err := list.Add(provider.ComposerResource{Kind: "skill", Name: skill.Name, Path: skill.Path}); err != nil {
				return nil, err
			}
		}
		return list.Items, nil
	}, func(read context.Context) ([]provider.ComposerResource, error) {
		// The default mode starts configured servers. A picker only needs
		// the read-only status, which contains no per-tool catalogue.
		params := map[string]any{"workspace": workspace, "mode": "status"}
		var reply struct {
			Statuses map[string]struct{ Status string }
		}
		if err := r.client.Call(read, "mcp/list", params, &reply); err != nil {
			return nil, err
		}
		var list provider.ResourceList
		for _, name := range slices.Sorted(maps.Keys(reply.Statuses)) {
			if reply.Statuses[name].Status == "connected" {
				if err := list.Add(provider.ComposerResource{Kind: "mcp", Name: name}); err != nil {
					return nil, err
				}
			}
		}
		return list.Items, nil
	})
}
