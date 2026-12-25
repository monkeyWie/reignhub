// Package file stores private snapshots under an application-owned directory.
package file

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
)

type Store struct{ dir string }

func New(dir string) *Store { return &Store{dir} }
func (s *Store) path(k string) string {
	return filepath.Join(s.dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(k))))
}

type snapshot struct {
	Revision uint64
	Value    []byte
}

func (s *Store) Load(ctx context.Context, k string) ([]byte, uint64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	b, e := os.ReadFile(s.path(k))
	if errors.Is(e, os.ErrNotExist) {
		return nil, 0, nil
	}
	if e != nil {
		return nil, 0, e
	}
	var r snapshot
	if e = json.Unmarshal(b, &r); e != nil {
		return nil, 0, e
	}
	if r.Revision == 0 {
		return nil, 0, errors.New("qent: invalid snapshot")
	}
	return r.Value, r.Revision, nil
}
func (s *Store) Commit(ctx context.Context, k string, v uint64, b []byte) (bool, error) {
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return false, err
	}
	lock := flock.New(s.path(k) + ".lock")
	ok, err := lock.TryLockContext(ctx, 10*time.Millisecond)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	defer lock.Unlock()
	_, rev, err := s.Load(ctx, k)
	if err != nil {
		return false, err
	}
	if rev != v {
		return false, nil
	}
	f, err := os.CreateTemp(s.dir, ".pending-")
	if err != nil {
		return false, err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(snapshot{v + 1, b})
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err != nil {
		return false, err
	}
	if ce != nil {
		return false, ce
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	if err = os.Rename(f.Name(), s.path(k)); err != nil {
		return false, err
	}
	if err = syncDir(s.dir); err != nil {
		return false, err
	}
	return true, nil
}
