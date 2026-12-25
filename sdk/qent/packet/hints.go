package packet

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/monkeyWie/qent/storage"
)

// Hints retains authenticated direct endpoints, scoped to one peer. Binding
// identifies the current pairing without storing credentials in the cache.
// Dialers must still check pins and authenticate every connection.
type Hints struct {
	Store   storage.Store
	Scope   string
	Binding string
}

type networkHints struct {
	Network   string
	Addresses []Endpoint
}
type hintRecord struct {
	Binding  string
	Networks []networkHints
}

func endpoints(in []Endpoint) []Endpoint {
	out := make([]Endpoint, 0, 8)
	for _, e := range in {
		if e.Pin == "" || (e.Address == "" && e.UDPAddress == "" && e.TCPAddress == "") || slices.Contains(out, e) {
			continue
		}
		out = append(out, e)
		if len(out) == 8 {
			break
		}
	}
	return out
}
func (h Hints) load(ctx context.Context) (hintRecord, uint64, error) {
	data, rev, err := h.Store.Load(ctx, h.Scope)
	var r hintRecord
	if err != nil {
		return r, rev, err
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &r); err != nil {
			return hintRecord{}, rev, err
		}
	}
	if r.Binding != h.Binding {
		r = hintRecord{Binding: h.Binding}
	}
	return r, rev, nil
}

// Has reports whether any network has cached endpoints under this pairing.
func (h Hints) Has(ctx context.Context) bool {
	r, _, err := h.load(ctx)
	return err == nil && len(r.Networks) > 0
}

// Candidates prioritizes addresses learned on this network. Initial pinned
// addresses remain usable when persistence is unavailable.
func (h Hints) Candidates(ctx context.Context, network string, initial []Endpoint) []Endpoint {
	r, _, _ := h.load(ctx)
	for _, n := range r.Networks {
		if n.Network == network {
			return endpoints(append(n.Addresses, initial...))
		}
	}
	return endpoints(initial)
}

// Remember writes only changed hints and never overwrites a newer revision.
func (h Hints) Remember(ctx context.Context, network string, in []Endpoint) error {
	next := endpoints(in)
	if network == "" || len(next) == 0 {
		return nil
	}
	r, rev, err := h.load(ctx)
	if err != nil {
		return err
	}
	if len(r.Networks) > 0 && r.Networks[0].Network == network && slices.Equal(r.Networks[0].Addresses, next) {
		return nil
	}
	entries := []networkHints{{Network: network, Addresses: next}}
	for _, prior := range r.Networks {
		if prior.Network != network && len(entries) < 3 {
			entries = append(entries, prior)
		}
	}
	r.Networks = entries
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	ok, err := h.Store.Commit(ctx, h.Scope, rev, data)
	if err == nil && !ok {
		return storage.ErrConflict
	}
	return err
}
