// Package provider is the stable boundary for transport implementations.
package provider

import (
	"context"
	"net"
	"time"
)

type Kind string

const (
	Direct  Kind = "direct"
	Relayed Kind = "relay"
	// Hybrid can change its physical route and is eligible only in automatic mode.
	Hybrid Kind = "hybrid"
)

type Protection string

const (
	MutualTLS Protection = "mtls"
	WebCrypto Protection = "webcrypto"
	Reused    Protection = "transport"
)

type Features struct {
	// Protocol is descriptive. Multiple providers may share the same protocol.
	Protocol string
	// Binding requests reuse. The core also requires per-connection evidence.
	Binding bool
	ID      string
	Kind    Kind
	TCPOnly bool
}
type Attempt struct {
	// Signal is a private, ordered channel to the matching provider on the
	// authorized peer. It expires as soon as Connect returns.
	Signal    net.Conn
	Initiator bool
	Peer      string
	// Token binds concurrent attempts to separate sessions.
	Token string
	// DERP is an operator-supplied host:port delivered by the rendezvous service.
	DERP string
}
type Availability interface{ Available(derp string) bool }
type Transport interface {
	Features() Features
	// Connect must observe cancellation, release temporary sockets, and return
	// a full-duplex connection whose lifetime is independent of ctx.
	Connect(context.Context, Attempt) (net.Conn, error)
}
type Route struct {
	Peer, Provider string
	Protection     Protection
	Kind           Kind
	Latency        time.Duration
	Sent, Received uint64
	Age            time.Duration
	Active         bool
}
type Selector func([]Route) int
type Endpoint struct {
	Name    string
	Dial    func(context.Context, string, string) (net.Conn, error)
	Address string
	TCPOnly bool
}
type Discoverer interface {
	Addresses(ctx context.Context, peer string) ([]string, error)
}
