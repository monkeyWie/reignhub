// Package qentstore persists Qent's opaque records in ReignHub's shared database.
// The caller owns the pool and the lifetime of each device scope.
package qentstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/monkeyWie/reignhub/pkg/appdb"
)

type Store struct{ db *sql.DB }

// New borrows the application database and its schema.
func New(app *appdb.Handle) *Store { return &Store{db: app.DB} }

func (s *Store) Load(ctx context.Context, scope string) ([]byte, uint64, error) {
	var data []byte
	var revision uint64
	err := s.db.QueryRowContext(ctx, "SELECT value,revision FROM qent_state WHERE scope=?", scope).Scan(&data, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("load Qent state: %w", err)
	}
	return data, revision, nil
}

// Commit compares the revision in the same statement that writes the record.
// A stale update must never recreate a missing record.
func (s *Store) Commit(ctx context.Context, scope string, revision uint64, data []byte) (bool, error) {
	var result sql.Result
	var err error
	if revision == 0 {
		result, err = s.db.ExecContext(ctx, "INSERT INTO qent_state(scope,revision,value) VALUES(?,1,?) ON CONFLICT(scope) DO NOTHING", scope, data)
	} else {
		result, err = s.db.ExecContext(ctx, "UPDATE qent_state SET revision=revision+1,value=? WHERE scope=? AND revision=?", data, scope, revision)
	}
	if err != nil {
		return false, fmt.Errorf("commit Qent state: %w", err)
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
