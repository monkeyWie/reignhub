// Package storage persists small, opaque device records. A scope belongs to
// exactly one live node. Durable stores must implement atomic compare-and-swap.
package storage

import (
	"context"
	"crypto"
	"errors"
	"slices"
	"sync"
)

var ErrConflict = errors.New("qent: stale state revision")

// Store implementations must never borrow caller memory.
type Store interface {
	// Load returns (nil, 0, nil) only for an absent record.
	Load(ctx context.Context, scope string) ([]byte, uint64, error)
	// Commit atomically compares the supplied revision and advances it by one.
	// Revision zero means create. Return (false, nil) on conflict, including
	// updates of absent records. All other failures return a non-nil error.
	Commit(ctx context.Context, scope string, revision uint64, value []byte) (bool, error)
}

// KeyStore returns a stable Ed25519 signer. Its private key need not be exportable.
type KeyStore interface {
	Signer(ctx context.Context, scope string) (crypto.Signer, error)
}
type record struct {
	data []byte
	rev  uint64
}
type Memory struct {
	mu   sync.Mutex
	rows map[string]record
}

func (m *Memory) Load(ctx context.Context, k string) ([]byte, uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.rows[k]
	return slices.Clone(r.data), r.rev, ctx.Err()
}
func (m *Memory) Commit(ctx context.Context, k string, v uint64, b []byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if m.rows[k].rev != v {
		return false, nil
	}
	if m.rows == nil {
		m.rows = make(map[string]record)
	}
	m.rows[k] = record{slices.Clone(b), v + 1}
	return true, nil
}
