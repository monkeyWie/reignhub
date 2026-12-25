// Package traversal manages caller-enabled NAT mappings.
package traversal

import (
	"context"
	"net/netip"
	"time"
)

type Lease interface {
	Endpoint() netip.AddrPort
	Renew(context.Context) error
	Close() error
}
type Mapper interface {
	Map(ctx context.Context, network string, port uint16, ttl time.Duration) (Lease, error)
}

// Maintain renews an active mapping until the returned function releases it.
func Maintain(l Lease, interval time.Duration) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(interval):
				attempt, end := context.WithTimeout(ctx, 3*time.Second)
				_ = l.Renew(attempt)
				end()
			}
		}
	}()
	return func() { cancel(); <-done; l.Close() }
}
