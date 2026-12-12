package agents

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/appdb"
)

// Managed runtimes own session workspaces. Their adapter keeps the named definition
// independently of sessions so a project can exist before the first prompt.
func (p *Provider) Projects(ctx context.Context) ([]provider.Project, error) {
	db, err := appdb.Open(p.path())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "SELECT definition FROM agent_projects WHERE provider=? ORDER BY id", p.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var projects []provider.Project
	for rows.Next() {
		var raw []byte
		var pr provider.Project
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &pr); err != nil {
			return nil, err
		}
		projects = append(projects, pr)
	}
	return projects, rows.Err()
}
func (p *Provider) ReadProject(ctx context.Context, id string) (provider.Project, error) {
	var pr provider.Project
	db, err := appdb.Open(p.path())
	if err != nil {
		return pr, err
	}
	defer db.Close()
	var raw []byte
	err = db.QueryRowContext(ctx, "SELECT definition FROM agent_projects WHERE provider=? AND id=?", p.id, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return pr, errors.New("项目已不存在")
	}
	if err != nil {
		return pr, err
	}
	err = json.Unmarshal(raw, &pr)
	return pr, err
}
func (p *Provider) SaveProject(ctx context.Context, pr provider.Project, key string) (provider.Project, error) {
	db, err := appdb.Open(p.path())
	if err != nil {
		return pr, err
	}
	defer db.Close()
	create := pr.ID == ""
	if create {
		pr.ID = fmt.Sprintf("%x", sha256.Sum256([]byte(p.id+"\x00"+key)))
	}
	raw, err := json.Marshal(pr)
	if err != nil {
		return pr, err
	}
	if create {
		_, err = db.ExecContext(ctx, "INSERT INTO agent_projects(provider,id,definition) VALUES(?,?,?) ON CONFLICT DO NOTHING", p.id, pr.ID, raw)
		if err != nil {
			return pr, err
		}
		return p.ReadProject(ctx, pr.ID)
	}
	res, err := db.ExecContext(ctx, "UPDATE agent_projects SET definition=? WHERE provider=? AND id=?", raw, p.id, pr.ID)
	if err != nil {
		return pr, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return pr, errors.New("项目已不存在")
	}
	// A running Agent keeps its execution workspace until the session is reopened.
	p.mu.Lock()
	for _, s := range p.sessions {
		if s.Session.Project != nil && s.Session.Project.ID == pr.ID {
			s.Session.Project = &pr
		}
	}
	p.mu.Unlock()
	return pr, nil
}

func (p *Provider) additionalDirectories(id string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sessions[id]
	if s == nil || s.Session.Project == nil {
		return nil
	}
	var extra []string
	for _, dir := range s.Session.Project.Roots {
		if dir != s.Session.CWD {
			extra = append(extra, dir)
		}
	}
	return extra
}
func projectDirectoryContext(dirs []string) string {
	if len(dirs) == 0 {
		return ""
	}
	paths, _ := json.Marshal(dirs)
	return "Additional directories selected for this project: " + string(paths)
}
