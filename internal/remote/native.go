package remote

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/monkeyWie/qent/packet"
	"github.com/monkeyWie/qent/packet/tunnel"
	qprovider "github.com/monkeyWie/qent/provider"
	"github.com/monkeyWie/qent/transport/tailcat"
)

// A single Tailcat attempt belongs to one authenticated native node meeting.
// WireGuard can switch between the isolated DERP and UDP without reopening RPCs.
type nativeState struct {
	direct  atomic.Pointer[packet.Link]
	pipe    atomic.Pointer[tunnel.Pipe]
	enabled atomic.Bool
	once    sync.Once
	pin     chan string
	hello   chan []byte
	outer   atomic.Pointer[string]
}

func (w *wire) nodeTunnel() bool {
	return w.independent != nil && w.independent.via == "node" && w.independent.link.Network != "WSS" && !w.opts.RelayOnly && !w.opts.DisableNative && !w.opts.DisableQUIC
}

func (w *wire) tunnelRecord(b []byte) error {
	p := w.native.pipe.Load()
	if p == nil || len(b) < 2 {
		return errors.New("unexpected DERP record")
	}
	if b[1] == tunnel.Hello && len(b) == 34 {
		select {
		case w.native.pin <- hex.EncodeToString(b[2:]):
			return nil
		default:
		}
	}
	if b[1] == tunnel.Data {
		return p.Feed(b[2:])
	}
	return errors.New("invalid DERP record")
}

func (w *wire) startTailcat() {
	if !w.native.enabled.Load() || !w.nodeTunnel() {
		return
	}
	w.native.once.Do(func() {
		go func() {
			if err := w.runTailcat(); err != nil && w.ctx.Err() == nil {
				w.progress("path:tailcat", "transport", "Tailcat", err.Error(), "warning")
				w.close()
			}
		}()
	})
}

func (w *wire) runTailcat() error {
	setup, cancel := context.WithTimeout(w.ctx, 15*time.Second)
	defer cancel()
	p, err := tunnel.New(w.ctx, w.independent.link, false)
	if err != nil {
		return err
	}
	w.native.pipe.Store(p)
	defer p.Close()
	stop := context.AfterFunc(w.ctx, func() { p.Close() })
	defer stop()
	if err = w.independent.link.Send(setup, 0, []byte{tunnel.Record, tunnel.Hello}); err != nil {
		return err
	}
	var pin string
	select {
	case pin = <-w.native.pin:
	case <-setup.Done():
		return setup.Err()
	}
	listener, err := p.Loopback(w.ctx)
	if err != nil {
		return err
	}
	defer listener.Close()
	provider := tailcat.Provider{Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, STUNPort: -1, CertificateSHA256: pin}
	for _, url := range w.stunURLs() {
		provider.STUN = append(provider.STUN, strings.TrimPrefix(url, "stun:"))
	}

	// Each role emits exactly one private provider hello over the encrypted
	// signaling channel. Never accept DERP endpoint configuration from the peer.
	signal, bridge := net.Pipe()
	defer signal.Close()
	defer bridge.Close()
	deadline, _ := setup.Deadline()
	_ = signal.SetDeadline(deadline)
	go func() {
		defer bridge.Close()
		send := func() error {
			var data json.RawMessage
			if e := json.NewDecoder(bridge).Decode(&data); e != nil {
				return e
			}
			raw, e := json.Marshal(map[string]any{"type": "tailcat", "offer": data})
			if e != nil {
				return e
			}
			return w.relaySendContext(setup, "signal", raw)
		}
		if !w.host && send() != nil {
			return
		}
		select {
		case data := <-w.native.hello:
			if _, e := bridge.Write(data); e != nil {
				return
			}
		case <-setup.Done():
			return
		}
		if w.host {
			_ = send()
		}
	}()
	return provider.ServePackets(setup, qprovider.Attempt{Initiator: !w.host, Signal: signal}, func(l *packet.Link, probe tailcat.Probe) {
		cancel()
		stop := context.AfterFunc(w.ctx, l.Close)
		defer stop()
		w.native.direct.Store(l)
		defer w.native.direct.CompareAndSwap(l, nil)
		if probe != nil {
			go w.observeTunnel(l, probe)
		}
		l.Receive(func(_ byte, b []byte) error { w.onChunk(b); return w.ctx.Err() })
		w.close()
	})
}

func (w *wire) observeTunnel(link *packet.Link, probe tailcat.Probe) {
	for {
		ctx, cancel := context.WithTimeout(w.ctx, 3*time.Second)
		addr, err := probe(ctx)
		cancel()
		if err != nil {
			addr = ""
		}
		prev := w.native.outer.Swap(&addr)
		if prev == nil || *prev != addr {
			raw, _ := json.Marshal(map[string]any{"type": "tailcat-path", "direct": addr != ""})
			_ = w.relaySend("signal", raw)
		}
		select {
		case <-w.ctx.Done():
			return
		case <-link.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}
