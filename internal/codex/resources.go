package codex

import (
	"context"
	"maps"
	"path/filepath"
	"slices"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

func (p *Provider) ComposerResources(ctx context.Context, cwd string) ([]provider.ComposerResource, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	session := provider.ResourceSession(ctx)
	p.mu.Lock()
	c := p.client
	// An App-owned conversation may not be loaded on our private reader.
	// Never acquire a writer or restore a session just to populate the picker.
	if !p.loaded[session] && p.created[session] != c {
		session = ""
	}
	p.mu.Unlock()
	if c == nil || !c.Alive() {
		return nil, provider.ErrUnavailable
	}
	return provider.ReadResourceLists(ctx, func(read context.Context) ([]provider.ComposerResource, error) {
		return listSkills(read, c, cwd)
	}, func(read context.Context) ([]provider.ComposerResource, error) {
		return listMCP(read, c, session)
	})
}

func listSkills(ctx context.Context, c *rpc.Client, cwd string) ([]provider.ComposerResource, error) {
	var reply struct {
		Data []struct {
			Cwd    string
			Skills []struct {
				Name, Path string
				Enabled    bool
			}
		}
	}
	cwds := []string{}
	if cwd != "" {
		cwds = append(cwds, cwd)
	}
	// The app-server cache can retain deleted skills. Submission validation
	// uses this same read, so it must see the current workspace inventory.
	if err := c.Call(ctx, "skills/list", map[string]any{"cwds": cwds, "forceReload": true}, &reply); err != nil {
		return nil, err
	}
	var result provider.ResourceList
	for _, entry := range reply.Data {
		if cwd != "" && filepath.Clean(entry.Cwd) != filepath.Clean(cwd) {
			continue
		}
		for _, skill := range entry.Skills {
			if !skill.Enabled || skill.Path == "" {
				continue
			}
			if err := result.Add(provider.ComposerResource{Kind: "skill", Name: skill.Name, Path: skill.Path}); err != nil {
				return nil, err
			}
		}
	}
	return result.Items, nil
}

func listMCP(ctx context.Context, c *rpc.Client, session string) ([]provider.ComposerResource, error) {
	params := map[string]any{"limit": 64, "detail": "toolsAndAuthOnly"}
	if session != "" {
		params["threadId"] = session
	}
	var result provider.ResourceList
	seen := map[string]bool{}
	for range 16 {
		var page struct {
			NextCursor string
			Data       []struct {
				Name, AuthStatus, RuntimeStatus, ToolsError string
				Tools                                       map[string]struct{}
			}
		}
		if err := c.Call(ctx, "mcpServerStatus/list", params, &page); err != nil {
			return nil, err
		}
		for _, server := range page.Data {
			if server.AuthStatus == "notLoggedIn" || server.ToolsError != "" ||
				server.RuntimeStatus != "" && server.RuntimeStatus != "connected" {
				continue
			}
			if len(server.Tools) > 2048 {
				return nil, provider.ErrUnavailable
			}
			if err := result.Add(provider.ComposerResource{Kind: "mcp", Name: server.Name}); err != nil {
				return nil, err
			}
			for _, tool := range slices.Sorted(maps.Keys(server.Tools)) {
				if err := result.Add(provider.ComposerResource{Kind: "tool", Name: tool, Server: server.Name}); err != nil {
					return nil, err
				}
			}
		}
		if page.NextCursor == "" {
			return result.Items, nil
		}
		if seen[page.NextCursor] || len(page.NextCursor) > 4096 {
			break
		}
		seen[page.NextCursor] = true
		params["cursor"] = page.NextCursor
	}
	return nil, provider.ErrUnavailable
}
