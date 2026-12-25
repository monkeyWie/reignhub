package syncstate

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/monkeyWie/reignhub/internal/provider"
)

// The execution host owns child identity, independently of the initiating
// controller, its task lifetime and the native Agent's title or project.
func (i *Index) SetDelegated(ctx context.Context, agent, session string, child bool) error {
	if child {
		_, err := i.DB.ExecContext(ctx, "INSERT OR IGNORE INTO delegated_sessions(provider,session) VALUES(?,?)", agent, session)
		return err
	}
	// Only successful session removal clears a directory role.
	tx, err := i.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM delegated_sessions WHERE provider=? AND session=?", agent, session); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM device_operations WHERE json_extract(CAST(summary AS TEXT),'$.parentAgent')=? AND json_extract(CAST(summary AS TEXT),'$.parentSession')=?`, agent, session); err != nil {
		return err
	}
	return tx.Commit()
}

func (i *Index) SetRunningParents(snapshot func(string) map[string]bool) {
	i.mu.Lock()
	i.runningParents = snapshot
	i.mu.Unlock()
}

// Sessions is shared by the preview and change log. Never mutate a Provider's
// cached page or substitute child activity for an actual active turn.
func (i *Index) Sessions(ctx context.Context, p provider.Provider, agent, cursor string) (provider.SessionPage, error) {
	page, err := p.Sessions(ctx, cursor)
	if err != nil || len(page.Sessions) == 0 {
		return page, err
	}
	ids := make([]string, len(page.Sessions))
	for j, s := range page.Sessions {
		ids[j] = s.ID
	}
	keys, err := json.Marshal(ids)
	if err != nil {
		return provider.SessionPage{}, err
	}
	rows, err := i.DB.QueryContext(ctx, `SELECT session FROM delegated_sessions
  WHERE provider=? AND session IN (SELECT value FROM json_each(?))`, agent, string(keys))
	if err != nil {
		return provider.SessionPage{}, err
	}
	defer rows.Close()
	children := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return provider.SessionPage{}, err
		}
		children[id] = true
	}
	if err := rows.Err(); err != nil {
		return provider.SessionPage{}, err
	}
	i.mu.Lock()
	snapshot := i.runningParents
	i.mu.Unlock()
	var running map[string]bool
	if snapshot != nil {
		running = snapshot(agent)
	}
	page.Sessions = slices.Clone(page.Sessions)
	for j, s := range page.Sessions {
		page.Sessions[j].Delegated = children[s.ID]
		page.Sessions[j].DelegationRunning = running[s.ID]
	}
	return page, nil
}
