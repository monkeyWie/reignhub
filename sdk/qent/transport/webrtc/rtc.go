// Package webrtc uses the platform WebRTC stack in browsers and Pion on native.
package webrtc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/monkeyWie/qent/internal/binding"
	"github.com/monkeyWie/qent/provider"
	"github.com/pion/transport/v3"
	rtc "github.com/pion/webrtc/v4"
)

type Provider struct {
	STUN []string
	Net  transport.Net
}

func (Provider) Features() provider.Features {
	return provider.Features{Binding: true, Protocol: "webrtc", ID: "webrtc", Kind: provider.Direct}
}

// NewPeer supports an externally signaled data channel with network instrumentation.
func (p Provider) NewPeer() (*rtc.PeerConnection, error) {
	cfg := rtc.Configuration{}
	for _, addr := range p.STUN {
		if strings.HasPrefix(addr, "stun:") {
			cfg.ICEServers = append(cfg.ICEServers, rtc.ICEServer{URLs: []string{addr}})
		}
	}
	var engine rtc.SettingEngine
	// With trickle ICE a binding check can beat the signaled address. Let
	// a verified peer-reflexive pair compete immediately in that case.
	engine.SetPrflxAcceptanceMinWait(0)
	if p.Net != nil {
		engine.SetNet(p.Net)
	}
	return rtc.NewAPI(rtc.WithSettingEngine(engine)).NewPeerConnection(cfg)
}

func (p Provider) Connect(ctx context.Context, a provider.Attempt) (net.Conn, error) {
	pc, e := p.NewPeer()
	if e != nil {
		return nil, e
	}
	client, bridge := net.Pipe()
	done := make(chan struct{})
	stop := sync.OnceFunc(func() { close(done); bridge.Close(); go pc.Close() })
	ready := make(chan struct{}, 1)
	failed := make(chan struct{}, 1)
	success := false
	defer func() {
		if !success {
			stop()
			client.Close()
		}
	}()
	var once sync.Once
	bind := func(d *rtc.DataChannel) {
		once.Do(func() {
			low := make(chan struct{}, 1)
			d.SetBufferedAmountLowThreshold(256 << 10)
			d.OnBufferedAmountLow(func() {
				select {
				case low <- struct{}{}:
				default:
				}
			})
			d.OnClose(stop)
			d.OnOpen(func() {
				select {
				case ready <- struct{}{}:
				default:
				}
			})
			d.OnMessage(func(msg rtc.DataChannelMessage) {
				bridge.SetWriteDeadline(time.Now().Add(30 * time.Second))
				if _, err := bridge.Write(msg.Data); err != nil {
					stop()
				}
			})
			go func() {
				defer stop()
				var b [12 << 10]byte
				for {
					n, e := bridge.Read(b[:])
					if e != nil {
						return
					}
					for d.BufferedAmount() > 512<<10 {
						select {
						case <-done:
							return
						case <-low:
						}
						if d.ReadyState() != rtc.DataChannelStateOpen {
							return
						}
					}
					if d.Send(b[:n]) != nil {
						return
					}
				}
			}()
		})
	}
	pc.OnConnectionStateChange(func(s rtc.PeerConnectionState) {
		if s == rtc.PeerConnectionStateFailed || s == rtc.PeerConnectionStateClosed {
			stop()
			select {
			case failed <- struct{}{}:
			default:
			}
		}
	})
	send := func(s rtc.SessionDescription, e error) error {
		if e != nil {
			return e
		}
		ready := rtc.GatheringCompletePromise(pc)
		if e = pc.SetLocalDescription(s); e != nil {
			return e
		}
		select {
		case <-ready:
			return json.NewEncoder(a.Signal).Encode(pc.LocalDescription())
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	receive := func() error {
		var s rtc.SessionDescription
		if e := json.NewDecoder(io.LimitReader(a.Signal, 128<<10)).Decode(&s); e != nil {
			return e
		}
		return pc.SetRemoteDescription(s)
	}
	if a.Initiator {
		d, e := pc.CreateDataChannel("qent", nil)
		if e != nil {
			return nil, e
		}
		bind(d)
		if e = send(pc.CreateOffer(nil)); e != nil {
			return nil, e
		}
		if e = receive(); e != nil {
			return nil, e
		}
	} else {
		pc.OnDataChannel(bind)
		if e = receive(); e != nil {
			return nil, e
		}
		if e = send(pc.CreateAnswer(nil)); e != nil {
			return nil, e
		}
	}
	select {
	case <-ready:
		success = true
		return binding.Bind(client, a.Peer, a.Token), nil
	case <-failed:
		return nil, errors.New("qent: webRTC failed")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
