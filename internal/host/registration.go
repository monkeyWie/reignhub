package host

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/pkg/appdb"
)

type registrationRenewal struct {
	identity device.Identity
	done     chan struct{}
	err      error
}

// Run owns the listeners and directory goroutines. Directory callbacks only
// signal it, since it waits for them to finish before changing the identity.
func (m *Manager) requestRenewal(i device.Identity) *registrationRenewal {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.renewal != nil {
		return m.renewal
	}
	if i.Token == "" || m.state.Identity.Token != i.Token || m.state.Identity.Service != i.Service {
		return nil
	}
	m.renewal = &registrationRenewal{identity: i, done: make(chan struct{})}
	wakeDirectory(m.renewWake)
	return m.renewal
}

func (m *Manager) renewIdentity(ctx context.Context, rejected device.Identity) (device.Identity, error) {
	if pending := m.requestRenewal(rejected); pending != nil {
		select {
		case <-ctx.Done():
			return device.Identity{}, ctx.Err()
		case <-pending.done:
			if pending.err != nil {
				return device.Identity{}, pending.err
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.state.Identity
	if i.Service != rejected.Service || i.Token == "" || i.Token == rejected.Token {
		return device.Identity{}, errors.New("设备登记已变更，请重试")
	}
	return i, nil
}

func replaceRegistration(ctx context.Context, db *appdb.Handle, next saved, rejected device.Identity) error {
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw []byte
	if err = tx.QueryRowContext(ctx, "SELECT value FROM identities WHERE service=? AND role='host'", rejected.Service).Scan(&raw); err != nil {
		return err
	}
	var current saved
	if err = json.Unmarshal(raw, &current); err != nil {
		return err
	}
	if current.Identity.Token != rejected.Token {
		return errors.New("设备登记已变更，请重试")
	}
	if _, err = tx.ExecContext(ctx, "UPDATE identities SET value=? WHERE service=? AND role='host'", data, rejected.Service); err != nil {
		return err
	}
	// Keep the pairing record bound to the retired host. It authorizes
	// neither this registration nor any future one at the same URL.
	if _, err = tx.ExecContext(ctx, `UPDATE host_grants
		SET value=CAST(json_set(CAST(value AS TEXT),'$.retiredHost',?) AS BLOB)
		WHERE service=? AND json_extract(CAST(value AS TEXT),'$.retiredHost') IS NULL`, rejected.ID, rejected.Service); err != nil {
		return err
	}
	return tx.Commit()
}
