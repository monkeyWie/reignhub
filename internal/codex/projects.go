package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/workspace"
)

type codexProject struct {
	ID, Name string
	Metadata map[string]string
	Roots    []struct{ Path string }
}
type projectIndex struct {
	byID        map[string]provider.Project
	assignments map[string]provider.Project
}

// Session pages share a project index. Only publish complete listings.
func (p *Provider) refreshProjects(ctx context.Context) {
	p.projectMu.Lock()
	defer p.projectMu.Unlock()
	if time.Now().Before(p.projectsRefreshAt) || ctx.Err() != nil {
		return
	}
	// A failed refresh should not delay recovery for a full cache lifetime.
	p.projectsRefreshAt = time.Now().Add(5 * time.Second)
	index, err := p.readProjectIndex(ctx)
	if err != nil {
		if p.projects == nil {
			p.projects = newProjectIndex(nil)
			p.projects.loadDesktopAssignments(codexProjectHome())
		}
		return
	}
	p.projects = index
	p.projectsRefreshAt = time.Now().Add(time.Minute)
}

func (p *Provider) readProjectIndex(ctx context.Context) (*projectIndex, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var projects []codexProject
	params := map[string]any{"limit": 100}
	seen := map[string]bool{}
	for {
		var page struct {
			Data       []codexProject
			NextCursor string
		}
		if err := p.call(ctx, "project/list", params, &page); err != nil {
			return nil, err
		}
		if seen[page.NextCursor] {
			return nil, provider.ErrUnavailable
		}
		projects = append(projects, page.Data...)
		if page.NextCursor == "" {
			break
		}
		// Codex treats even an empty cursor as an explicit sort anchor.
		seen[page.NextCursor] = true
		params["cursor"] = page.NextCursor
	}
	index := newProjectIndex(projects)
	index.loadDesktopAssignments(codexProjectHome())
	return index, nil
}

// Readers retain the published index after releasing projectMu. Publish a
// copy so a confirmed project is available even between catalogue refreshes.
func (p *Provider) rememberProject(project provider.Project, invalidate bool) {
	p.projectMu.Lock()
	defer p.projectMu.Unlock()
	index := newProjectIndex(nil)
	if p.projects != nil {
		index.byID = maps.Clone(p.projects.byID)
		index.assignments = p.projects.assignments
	}
	index.byID[project.ID] = project
	p.projects = index
	if invalidate {
		p.projectsRefreshAt = time.Time{}
	}
}
func newProjectIndex(projects []codexProject) *projectIndex {
	index := &projectIndex{byID: map[string]provider.Project{}}
	for _, project := range projects {
		info := project.info()
		index.byID[project.ID] = info
	}
	return index
}
func (p *Provider) sessionProject(t thread) *provider.Project {
	p.projectMu.Lock()
	index := p.projects
	p.projectMu.Unlock()
	if index != nil {
		if project, ok := index.byID[t.ProjectID]; t.ProjectID != "" && ok {
			return &project
		}
		if t.ProjectID == "" {
			if project, ok := index.assignments[t.ID]; ok {
				return &project
			}
		}
	}
	if t.ProjectID != "" {
		return &provider.Project{ID: t.ProjectID}
	}
	return nil
}

// Desktop can still own assignments while its app-server migration is pending.
// Read those assignments without changing either Codex's state or membership.
// Once thread.projectId is populated, it always wins over this local metadata.
func (index *projectIndex) loadDesktopAssignments(home string) {
	file, err := os.Open(filepath.Join(home, ".codex-global-state.json"))
	if err != nil {
		return
	}
	defer file.Close()
	var state struct {
		Projects map[string]struct {
			ID, Name  string
			RootPaths []string
		} `json:"local-projects"`
		Assignments map[string]struct{ ProjectKind, ProjectID string } `json:"thread-project-assignments"`
		Migrated    map[string]map[string]string                       `json:"app-server-project-id-by-legacy-project-id-by-host"`
	}
	if json.NewDecoder(io.LimitReader(file, 16<<20)).Decode(&state) != nil {
		return
	}
	mapping := state.Migrated["local:"+home]
	index.assignments = map[string]provider.Project{}
	for key, local := range state.Projects {
		id := key
		if mapped := mapping[key]; mapped != "" {
			id = mapped
		}
		if _, exists := index.byID[id]; exists {
			continue
		}
		project := provider.Project{ID: id, Name: local.Name, Roots: local.RootPaths}
		if len(project.Roots) > 0 {
			project.Root = project.Roots[0]
		}
		index.byID[id] = project
	}
	for thread, assignment := range state.Assignments {
		if assignment.ProjectKind != "local" {
			continue
		}
		id := assignment.ProjectID
		if mapped := mapping[id]; mapped != "" {
			id = mapped
		}
		if project, ok := index.byID[id]; ok {
			index.assignments[thread] = project
		}
	}
}
func codexProjectHome() string {
	if home := os.Getenv("CODEX_HOME"); home != "" {
		return home
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

func (p *Provider) Projects(ctx context.Context) ([]provider.Project, error) {
	p.refreshProjects(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.projectMu.Lock()
	index := p.projects
	p.projectMu.Unlock()
	if index == nil {
		return nil, provider.ErrUnavailable
	}
	return index.list(), nil
}

// LiveProjects bypasses the sidebar cache for decisions that require a unique
// checkout. Do not replace the shared snapshot or block its readers.
func (p *Provider) LiveProjects(ctx context.Context) ([]provider.Project, error) {
	index, err := p.readProjectIndex(ctx)
	if err != nil {
		return nil, err
	}
	return index.list(), nil
}

func (index *projectIndex) list() []provider.Project {
	projects := make([]provider.Project, 0, len(index.byID))
	for _, project := range index.byID {
		projects = append(projects, project)
	}
	sort.Slice(projects, func(i, j int) bool { return projects[i].ID < projects[j].ID })
	return projects
}

func (project codexProject) info() provider.Project {
	info := provider.Project{ID: project.ID, Name: project.Name}
	for _, root := range project.Roots {
		if root.Path != "" {
			info.Roots = append(info.Roots, root.Path)
		}
	}
	if len(info.Roots) > 0 {
		info.Root = info.Roots[0]
	}

	if id, owner := project.Metadata["reignhub.originId"], project.Metadata["reignhub.originProvider"]; id != "" && owner != "" {
		info.Origin = &provider.ProjectRef{ID: id, Provider: owner}
	}
	return info
}

func (p *Provider) ReadProject(ctx context.Context, id string) (provider.Project, error) {
	var out struct{ Project codexProject }
	if err := p.call(ctx, "project/read", map[string]string{"projectId": id}, &out); err != nil {
		return provider.Project{}, err
	}
	if id == "" || out.Project.ID != id {
		return provider.Project{}, fmt.Errorf("Codex 未确认所选项目")
	}
	project := out.Project.info()
	p.rememberProject(project, false)
	return project, nil
}

func (p *Provider) SaveProject(ctx context.Context, project provider.Project, key string) (provider.Project, error) {
	roots := make([]map[string]string, len(project.Roots))
	for i, path := range project.Roots {
		roots[i] = map[string]string{"path": path}
	}
	params := map[string]any{"name": project.Name, "roots": roots}
	method := "project/create"
	if project.ID == "" {
		params["idempotencyKey"] = key
		if ref := project.Origin; ref != nil {
			params["metadata"] = map[string]string{"reignhub.originProvider": ref.Provider, "reignhub.originId": ref.ID}
		}
	} else {
		method = "project/update"
		params["projectId"] = project.ID
	}
	p.mu.Lock()
	client := p.client
	p.mu.Unlock()
	if client == nil || !client.Alive() {
		return provider.Project{}, provider.ErrUnavailable
	}
	var out struct{ Project codexProject }
	if err := p.threadWrite(ctx, client, method, params, &out); err != nil {
		return provider.Project{}, err
	}
	saved := out.Project.info()
	if saved.ID == "" || project.ID != "" && saved.ID != project.ID || saved.Name != project.Name || !slices.EqualFunc(saved.Roots, project.Roots, workspace.SameProjectRoot) {
		return provider.Project{}, serverWriteError(method, fmt.Errorf("Codex 未确认项目目录"))
	}
	p.rememberProject(saved, true)
	return saved, nil
}
