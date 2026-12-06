package connectivity

import (
	"cmp"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// CandidateAddress is a local diagnostic observation from an existing exchange.
type CandidateAddress struct {
	Side, Protocol, Address, Kind, Server string
	// dial identifies a concurrent route attempt inside this process only.
	dial string
}

func CandidateEndpoint(address string) string {
	if addr, err := netip.ParseAddrPort(address); err == nil && addr.Port() != 0 && !addr.Addr().IsUnspecified() && !addr.Addr().IsMulticast() {
		return netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port()).String()
	}
	// Browsers can deliberately advertise a masked host candidate.
	host, port, err := net.SplitHostPort(address)
	n, e := strconv.ParseUint(port, 10, 16)
	host = strings.ToLower(host)
	if err == nil && e == nil && n != 0 && len(host) <= 253 && strings.HasSuffix(host, ".local") &&
		strings.Trim(host, "abcdefghijklmnopqrstuvwxyz0123456789.-") == "" {
		return net.JoinHostPort(host, strconv.Itoa(int(n)))
	}
	return ""
}

type CandidateAddresses struct {
	mu      sync.Mutex
	entries map[CandidateAddress]bool
}

func (a *CandidateAddresses) Observe(c CandidateAddress, next func(Progress)) {
	c.Address = CandidateEndpoint(c.Address)
	if c.Address == "" || (c.Side != "local" && c.Side != "peer") || (c.Protocol != "UDP" && c.Protocol != "TCP") {
		return
	}
	switch c.Kind {
	case "host", "prflx", "socket":
		c.Server = ""
	case "srflx":
		c.Server = NodeAddress(c.Server)
		if len(c.Server) > 260 {
			c.Server = ""
		}
	default:
		return
	}
	a.mu.Lock()
	if a.entries[c] || len(a.entries) >= 256 {
		a.mu.Unlock()
		return
	}
	if a.entries == nil {
		a.entries = make(map[CandidateAddress]bool)
	}
	a.entries[c] = true
	a.mu.Unlock()
	if next != nil {
		next(Progress{Stage: "address", Address: c})
	}
}

func (a *CandidateAddresses) Snapshot() []map[string]any {
	all, _ := a.SnapshotsByDial()
	return all
}

// SnapshotsByDial also preserves which exchanges observed each device address.
func (a *CandidateAddresses) SnapshotsByDial() ([]map[string]any, map[string][]map[string]any) {
	a.mu.Lock()
	rows := make([]CandidateAddress, 0, len(a.entries))
	for c := range a.entries {
		rows = append(rows, c)
	}
	a.mu.Unlock()
	slices.SortFunc(rows, func(a, b CandidateAddress) int {
		return cmp.Or(strings.Compare(a.Side, b.Side), strings.Compare(a.Protocol, b.Protocol), strings.Compare(a.Address, b.Address), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Server, b.Server))
	})
	result := make([]map[string]any, 0, len(rows))
	byDial := make(map[string][]map[string]any)
	var previous CandidateAddress
	for _, c := range rows {
		dial := c.dial
		c.dial = ""
		row := map[string]any{"side": c.Side, "protocol": c.Protocol, "address": c.Address, "kind": c.Kind, "server": c.Server}
		if dial != "" {
			byDial[dial] = append(byDial[dial], row)
		}
		if c != previous {
			result = append(result, row)
			previous = c
		}
	}
	return result, byDial
}

func (a *CandidateAddresses) Reset() {
	a.mu.Lock()
	defer a.mu.Unlock()
	clear(a.entries)
}
