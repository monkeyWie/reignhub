//go:build !js

package appdb

import (
	"context"
	"encoding/json"
)

// DetachSession hides a native session from this host's directory across restarts.
func DetachSession(ctx context.Context, path, agent, id string) error {
	db, err := Open(path)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.ExecContext(ctx, "INSERT INTO removed_sessions(provider,session) VALUES(?,?) ON CONFLICT DO NOTHING", agent, id)
	return err
}

// DetachedSessions checks only the IDs in the requested directory page.
func DetachedSessions(ctx context.Context, path, agent string, ids []string) (map[string]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	db, err := Open(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	data, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, "SELECT session FROM removed_sessions WHERE provider=? AND session IN (SELECT value FROM json_each(?))", agent, string(data))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	removed := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		removed[id] = true
	}
	return removed, rows.Err()
}
