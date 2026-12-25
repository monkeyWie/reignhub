package persistence

import "context"

type DirectoryKey struct{ Env, Provider string }
type DirectoryHead struct {
	Epoch  string
	Cursor int64
}
type DirectoryBatch struct {
	Head           DirectoryHead
	Reset, Preview bool
	Upserts        []Object
	Deletes        []string
	Changes        []DirectoryChange
}
type DirectoryDAO interface {
	RememberCreatedSession(context.Context, DirectoryKey, Object) error
	DirectoryPosition(context.Context, DirectoryKey) (DirectoryHead, error)
	WriteDirectory(context.Context, DirectoryKey, DirectoryHead, DirectoryBatch) error
	ListSessions(context.Context, DirectoryKey) ([]Object, error)
}

// Cache only a confirmed creation in the same Provider scope. A local cache
// failure cannot turn an accepted remote write into a retryable command.
func CacheCreatedSession(ctx context.Context, dao DirectoryDAO, k DirectoryKey, method string, result any) {
	if method != "create" && method != "session.createMatched" && method != "session.fork" {
		return
	}
	row, _ := result.(Object)
	id, _ := row["id"].(string)
	if id != "" && row["providerId"] == k.Provider {
		_ = dao.RememberCreatedSession(ctx, k, row)
	}
}

type DirectoryChange struct {
	ID    string
	Value Object
}

// Coalesce the ordered host log before issuing writes. A later recreation
// supersedes an earlier deletion of the same session.
func (b DirectoryBatch) Coalesced() DirectoryBatch {
	if len(b.Changes) == 0 {
		return b
	}
	rows := map[string]Object{}
	for _, v := range b.Upserts {
		id, _ := v["id"].(string)
		rows[id] = v
	}
	for _, id := range b.Deletes {
		rows[id] = nil
	}
	for _, c := range b.Changes {
		rows[c.ID] = c.Value
	}
	b.Upserts = nil
	b.Deletes = nil
	b.Changes = nil
	for id, v := range rows {
		if v == nil {
			b.Deletes = append(b.Deletes, id)
		} else {
			b.Upserts = append(b.Upserts, v)
		}
	}
	return b
}
