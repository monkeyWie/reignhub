// Package tcp races inbound and outbound same-port TCP paths.
package tcp

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net"
	"sync/atomic"
	"time"

	"github.com/monkeyWie/qent/provider"
	"github.com/monkeyWie/qent/punch"
	"github.com/monkeyWie/qent/traversal"
)

type Provider struct {
	STUN   []string
	Mapper traversal.Mapper
}

func (Provider) Features() provider.Features {
	return provider.Features{Protocol: "tcp", ID: "tcp", Kind: provider.Direct, TCPOnly: true}
}
func (p Provider) Connect(ctx context.Context, a provider.Attempt) (net.Conn, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	win := make(chan net.Conn)
	var chosen atomic.Bool
	// A challenge gates candidate selection so an unrelated connection cannot
	// steal the first accept. The core still verifies both TLS device keys.
	verify := func(c net.Conn) {
		c.SetDeadline(time.Now().Add(3 * time.Second))
		var nonce, proof [32]byte
		mac := hmac.New(sha256.New, []byte(a.Token))
		ok := false
		defer func() {
			if !ok {
				c.Close()
			}
		}()
		if a.Initiator {
			rand.Read(nonce[:])
			if _, e := c.Write(nonce[:]); e != nil {
				return
			}
			if _, e := io.ReadFull(c, proof[:]); e != nil {
				return
			}
			mac.Write(nonce[:])
			if !hmac.Equal(mac.Sum(nil), proof[:]) || !chosen.CompareAndSwap(false, true) {
				return
			}
			if _, e := c.Write([]byte{1}); e != nil {
				return
			}
		} else {
			if _, e := io.ReadFull(c, nonce[:]); e != nil {
				return
			}
			mac.Write(nonce[:])
			if _, e := c.Write(mac.Sum(nil)); e != nil {
				return
			}
			var ack [1]byte
			if _, e := io.ReadFull(c, ack[:]); e != nil || ack[0] != 1 {
				return
			}
		}
		c.SetDeadline(time.Time{})
		select {
		case win <- c:
			ok = true
		case <-ctx.Done():
		}
	}
	out := make(chan punch.TCPCandidate, 32)
	agent, e := punch.NewTCPAgent(ctx, func(c punch.TCPCandidate) {
		select {
		case out <- c:
		case <-ctx.Done():
		}
	}, verify)
	if e != nil {
		return nil, e
	}
	p.Start(agent)
	defer agent.Close()
	go func() {
		enc := json.NewEncoder(a.Signal)
		for {
			select {
			case <-ctx.Done():
				return
			case c := <-out:
				if enc.Encode(c) != nil {
					return
				}
			}
		}
	}()
	go func() {
		dec := json.NewDecoder(io.LimitReader(a.Signal, 32768))
		for i := 0; i < 32; i++ {
			var c punch.TCPCandidate
			if dec.Decode(&c) != nil {
				return
			}
			agent.AddRemote(c)
		}
	}()
	select {
	case c := <-win:
		return c, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(punch.StageTimeout):
		return nil, context.DeadlineExceeded
	}
}

// Start gathers candidates using an application's authenticated signaling callbacks.
func (p Provider) Start(agent *punch.TCPAgent) {
	ctx := agent.Context()
	agent.Start(p.STUN)

	if p.Mapper != nil && agent.Port() != 0 {
		go func() {
			l, e := p.Mapper.Map(ctx, "tcp", uint16(agent.Port()), time.Minute)
			if e != nil {
				return
			}
			defer l.Close()
			if ctx.Err() != nil {
				return
			}
			agent.Publish(punch.TCPCandidate{Address: l.Endpoint().String(), Kind: "srflx"})
			<-ctx.Done()
		}()
	}
}
