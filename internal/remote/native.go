package remote

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/monkeyWie/qent/packet"
	qroute "github.com/monkeyWie/qent/route"
	qquic "github.com/monkeyWie/qent/transport/quic"
	"github.com/pion/ice/v4"
)

type nativeState struct {
	direct         atomic.Pointer[packet.Link]
	quicEnabled    atomic.Bool
	mu             sync.Mutex
	mappingNet     *iceMappingNet
	remoteMappings qroute.CandidateMappings
	agent          *ice.Agent
	mapping        *qquic.Mapping
	init           bool
	credentials    chan quicSignal
}

func (w *wire) closeNative() {
	w.native.mu.Lock()
	m := w.native.mapping
	w.native.mapping = nil
	w.native.mu.Unlock()
	if m != nil {
		m.Close()
	}
}

type quicSignal struct {
	Type          string `json:"type"`
	User          string `json:"user,omitempty"`
	Password      string `json:"password,omitempty"`
	Candidate     string `json:"quicCandidate,omitempty"`
	MappingServer string `json:"mappingServer,omitempty"`
}

func (w *wire) startQUIC(s quicSignal) {
	if !w.native.quicEnabled.Load() || w.opts.RelayOnly || w.ctx.Err() != nil {
		return
	}
	n := &w.native
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.init {
		n.init = true
		stunURLs := w.stunURLs()
		for _, url := range stunURLs {
			w.progress("stun:"+url, "udp", "QUIC 直连的 STUN 节点", url, "info")
		}
		n.mappingNet = newICEMappingNet()
		provider := qquic.Provider{
			STUN:   stunURLs,
			Mapper: w.portMapper(),
		}
		if n.mappingNet != nil {
			provider.Net = n.mappingNet
		}
		a, err := provider.NewAgent()
		if err != nil {
			w.progress("quic-ice", "udp", "无法初始化 QUIC 直连", err.Error(), "warning")
			return
		}
		n.agent = a
		n.credentials = make(chan quicSignal, 1)
		go w.runQUIC(provider, a, n.credentials)
	}
	if n.agent == nil {
		return
	}
	if s.Candidate != "" && len(s.Candidate) <= 2048 {
		if c, err := ice.UnmarshalCandidate(s.Candidate); err == nil {
			w.observeICE("peer", "UDP", c.Type().String(), c.Address(), c.Port(), s.MappingServer)
			if c.Type() == ice.CandidateTypeServerReflexive {
				n.remoteMappings.Remember(c.Address(), c.Port(), s.MappingServer)
			}
			_ = n.agent.AddRemoteCandidate(c)
		}
	}
	if s.User != "" && s.Password != "" {
		select {
		case n.credentials <- s:
		default:
		}
	}
}

func (w *wire) runQUIC(provider qquic.Provider, a *ice.Agent, credentials <-chan quicSignal) {
	closeICE := sync.OnceFunc(func() { _ = a.Close() })
	defer closeICE()
	stop := context.AfterFunc(w.ctx, closeICE)
	defer stop()
	setup, cancel := context.WithTimeout(w.ctx, 15*time.Second)
	defer cancel()
	mapping := provider.StartMapping(setup)
	w.native.mu.Lock()
	w.native.mapping = mapping
	w.native.mu.Unlock()
	defer w.closeNative()

	send := func(s quicSignal) error {
		raw, _ := json.Marshal(s)
		return w.relaySendContext(setup, "signal", raw)
	}
	user, pwd, err := a.GetLocalUserCredentials()
	if err != nil || send(quicSignal{Type: "native-quic", User: user, Password: pwd}) != nil {
		return
	}
	if err = a.OnCandidate(func(c ice.Candidate) {
		if c == nil || setup.Err() != nil {
			return
		}
		source := quicMapping(w.native.mappingNet, c)
		w.observeICE("local", "UDP", c.Type().String(), c.Address(), c.Port(), source)
		w.reportMapping(source)
		_ = send(quicSignal{Type: "native-quic", Candidate: c.Marshal(), MappingServer: source})
		mapping.Observe(setup, provider.Mapper, c, func(mapped ice.Candidate) {
			w.observeICE("local", "UDP", mapped.Type().String(), mapped.Address(), mapped.Port(), "gateway")
			w.progress("quic-portmap", "udp", "路由器已自动映射 UDP 端口", mapped.Address(), "success")
			_ = send(quicSignal{Type: "native-quic", Candidate: mapped.Marshal(), MappingServer: "gateway"})
		})
	}); err != nil {
		return
	}
	if a.GatherCandidates() != nil {
		return
	}
	var s quicSignal
	select {
	case s = <-credentials:
	case <-setup.Done():
		return
	}
	var conn *ice.Conn
	if w.host {
		conn, err = a.Accept(setup, s.User, s.Password)
	} else {
		conn, err = a.Dial(setup, s.User, s.Password)
	}
	if err != nil {
		return
	}
	var selectedPair *ice.CandidatePair
	if pair, pairErr := a.GetSelectedCandidatePair(); pairErr == nil {
		selectedPair = pair
	}
	w.tcpMu.Lock()
	seed := w.tcpKey
	w.tcpMu.Unlock()
	serverKey := packet.Key(seed[:], "direct-quic/host")
	clientKey := packet.Key(seed[:], "direct-quic/controller")
	l, cleanup, err := qquic.OpenLink(setup, conn, w.host, serverKey, clientKey)
	if err != nil {
		return
	}
	defer func() {
		closeICE()
		cleanup()
	}()
	cancel()
	mapping.FinishPair(selectedPair)
	w.useNative(l, &w.native.direct, "P2P · QUIC")
}

func (w *wire) useNative(l *packet.Link, slot *atomic.Pointer[packet.Link], name string) {
	stop := context.AfterFunc(w.ctx, l.Close)
	defer stop()
	slot.Store(l)
	defer slot.CompareAndSwap(l, nil)
	w.progress("path:"+name, "transport", name, "已建立端到端加密数据通道", "success")
	l.Receive(func(_ byte, b []byte) error { w.onChunk(b); return w.ctx.Err() })
}
