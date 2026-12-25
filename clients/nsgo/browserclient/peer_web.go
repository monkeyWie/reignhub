//go:build js && wasm

package browserclient

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall/js"
	"time"

	"github.com/coder/websocket"
	"github.com/monkeyWie/qent/packet"
	qroute "github.com/monkeyWie/qent/route"
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
)

func pingSocket(ctx context.Context, ws *websocket.Conn) (bool, error) {
	return false, ws.Write(ctx, websocket.MessageText, []byte("reign:ping"))
}

// Browsers only permit close code 1000 or application codes 3000–4999.
// websocket.CloseNow uses 1001, which the browser rejects before closing.
func closeSocket(ws *websocket.Conn) error { return ws.Close(websocket.StatusNormalClosure, "") }

type jsPeer struct {
	client                        *Client
	pc, dc                        js.Value
	callbacks                     []js.Func
	drained                       chan struct{}
	direct, closed                atomic.Bool
	mu                            sync.Mutex
	remote                        bool
	candidates                    []js.Value
	localMappings, remoteMappings qroute.CandidateMappings
}

func Await(p js.Value) (js.Value, error) {
	type result struct {
		v js.Value
		e error
	}
	ch := make(chan result, 1)
	ok := js.FuncOf(func(_ js.Value, args []js.Value) any {
		v := js.Undefined()
		if len(args) > 0 {
			v = args[0]
		}
		ch <- result{v: v}
		return nil
	})
	bad := js.FuncOf(func(_ js.Value, args []js.Value) any {
		message := locales.Current().BcBrowserOpFailed()
		if len(args) > 0 {
			message = args[0].String()
		}
		ch <- result{e: errors.New(message)}
		return nil
	})
	p.Call("then", ok, bad)
	r := <-ch
	ok.Release()
	bad.Release()
	return r.v, r.e
}
func jsObject(v Object) js.Value {
	b, _ := jsonMarshal(v)
	return js.Global().Get("JSON").Call("parse", string(b))
}
func newPeer(c *Client, urls []string) (result peer, err error) {
	// A browser may expose the constructor but reject it in this context.
	// Keep the working WS relay instead of crashing the WASM client.
	defer func() {
		if recover() != nil {
			result = nil
			err = errors.New(locales.Current().BcWebRTCFallbackRelay())
		}
	}()
	ctor := js.Global().Get("RTCPeerConnection")
	if ctor.Type() != js.TypeFunction {
		return nil, errors.New(locales.Current().BcWebRTCUnavailable())
	}
	servers := []any{}
	for _, u := range urls {
		servers = append(servers, map[string]any{"urls": []any{u}})
	}
	p := &jsPeer{client: c, drained: make(chan struct{}, 1), pc: ctor.New(map[string]any{"iceServers": servers})}
	p.dc = p.pc.Call("createDataChannel", packet.DataChannel, map[string]any{"ordered": true})
	p.dc.Set("binaryType", "arraybuffer")
	p.dc.Set("bufferedAmountLowThreshold", 256<<10)
	p.bind(p.dc, "onbufferedamountlow", func(js.Value) { p.wakeSender() })
	p.bind(p.pc, "onicecandidate", func(e js.Value) {
		candidate := e.Get("candidate")
		if candidate.Truthy() {
			sourceAddress := ""
			if source := candidate.Get("url"); source.Type() == js.TypeString && candidate.Get("type").String() == "srflx" {
				sourceAddress = qroute.NodeAddress(source.String())
				rememberJSCandidate(&p.localMappings, candidate, sourceAddress)
				c.note("stun:"+source.String(), "udp", locales.Current().BcStunMapped(), source.String(), "success")
			}
			p.observeCandidate("local", candidate, sourceAddress)
			c.note("candidate:"+candidate.Get("candidate").String(), "udp", locales.Current().BcWebRTCCandidate(), candidate.Get("candidate").String(), "info")
			var v Object
			_ = jsonUnmarshal([]byte(js.Global().Get("JSON").Call("stringify", candidate.Call("toJSON")).String()), &v)
			signal := Object{"type": "candidate", "candidate": v}
			if sourceAddress != "" {
				signal["mappingServer"] = sourceAddress
			}
			go func() { _ = c.signal(signal) }()
		}
	})
	p.bind(p.pc, "onconnectionstatechange", func(js.Value) {
		l := locales.Current()
		state := p.pc.Get("connectionState").String()
		if state == "connecting" {
			c.note("ice-check", "udp", l.BcWebRTCVerifying(), "", "running")
		}
		if state == "connected" && p.dc.Get("readyState").String() == "open" {
			p.direct.Store(true)
			c.note("path:webrtc", "direct", l.BcWebRTCRecovered(), l.BcWebRTCRecoveredDetail(), "success")
		}
		if state == "failed" || state == "disconnected" || state == "closed" {
			p.direct.Store(false)
			p.wakeSender()
			c.note("ice-check", "udp", l.BcWebRTCDegraded(), "connectionState="+state+" · iceConnectionState="+p.pc.Get("iceConnectionState").String(), "warning")
		}
	})
	p.bind(p.dc, "onopen", func(js.Value) {
		l := locales.Current()
		p.direct.Store(true)
		c.note("path:webrtc", "direct", l.BcWebRTCEstablished(), l.BcWebRTCEstablishedDetail(), "success")
	})
	p.bind(p.dc, "onclose", func(js.Value) {
		p.direct.Store(false)
		p.wakeSender()
		c.note("datachannel-lost", "udp", locales.Current().BcWebRTCChannelClosed(), "connectionState="+p.pc.Get("connectionState").String()+" · dataChannel="+p.dc.Get("readyState").String(), "warning")
	})
	p.bind(p.dc, "onerror", func(js.Value) {
		p.direct.Store(false)
		p.wakeSender()
		c.note("datachannel-lost", "udp", locales.Current().BcWebRTCChannelClosed(), "connectionState="+p.pc.Get("connectionState").String()+" · dataChannel="+p.dc.Get("readyState").String(), "warning")
	})
	p.bind(p.dc, "onmessage", func(e js.Value) {
		raw := js.Global().Get("Uint8Array").New(e.Get("data"))
		if raw.Get("byteLength").Int() > 65536 {
			return
		}
		b := make([]byte, raw.Get("byteLength").Int())
		js.CopyBytesToGo(b, raw)
		go func() { _ = c.receiveChunk(b) }()
	})
	return p, nil
}
func (p *jsPeer) bind(v js.Value, key string, fn func(js.Value)) {
	f := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if !p.closed.Load() {
			e := js.Undefined()
			if len(args) > 0 {
				e = args[0]
			}
			fn(e)
		}
		return nil
	})
	p.callbacks = append(p.callbacks, f)
	v.Set(key, f)
}
func (p *jsPeer) Offer() error {
	offer, e := Await(p.pc.Call("createOffer"))
	if e != nil {
		return e
	}
	if _, e = Await(p.pc.Call("setLocalDescription", offer)); e != nil {
		return e
	}
	local := p.pc.Get("localDescription")
	return p.client.signal(Object{"type": "offer", "sdp": local.Get("sdp").String()})
}
func (p *jsPeer) Signal(v Object) (err error) {
	// Browser constructors can throw synchronously for a malformed candidate.
	defer func() {
		if recover() != nil {
			err = errors.New(locales.Current().BcInvalidCandidate())
		}
	}()
	if p.closed.Load() {
		return errors.New(locales.Current().BcWebRTCClosed())
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch v["type"] {
	case "answer":
		if _, e := Await(p.pc.Call("setRemoteDescription", jsObject(v))); e != nil {
			return e
		}
		p.remote = true
		for _, candidate := range p.candidates {
			_, _ = Await(p.pc.Call("addIceCandidate", candidate))
		}
		p.candidates = nil
	case "candidate":
		raw, ok := v["candidate"].(map[string]any)
		if !ok {
			return errors.New(locales.Current().BcInvalidCandidate())
		}
		candidate := jsObject(raw)
		source, _ := v["mappingServer"].(string)
		if ctor := js.Global().Get("RTCIceCandidate"); ctor.Type() == js.TypeFunction {
			candidate = ctor.New(candidate)
			p.observeCandidate("peer", candidate, source)
		}
		if p.remote {
			_, e := Await(p.pc.Call("addIceCandidate", candidate))
			return e
		}
		if len(p.candidates) < 256 {
			p.candidates = append(p.candidates, candidate)
		}
	}
	return nil
}
func (p *jsPeer) Recovering() bool {
	return !p.closed.Load() && p.dc.Get("readyState").String() == "open" && p.pc.Get("connectionState").String() == "disconnected"
}
func (p *jsPeer) Direct() bool { return p.direct.Load() && !p.closed.Load() }
func (p *jsPeer) Send(b []byte) (err error) {
	defer func() {
		if r := recover(); r != nil {
			p.direct.Store(false)
			p.wakeSender()
			err = errors.New(locales.Current().BcWebRTCSendFailed())
		}
	}()
	if !p.Direct() {
		return errors.New(locales.Current().BcWebRTCDisconnected())
	}
	if p.dc.Get("bufferedAmount").Int() > 512<<10 {
		deadline := time.NewTimer(8 * time.Second)
		defer deadline.Stop()
		for p.dc.Get("bufferedAmount").Int() > 512<<10 {
			if !p.Direct() {
				return errors.New(locales.Current().BcWebRTCDisconnected())
			}
			select {
			case <-deadline.C:
				return errors.New(locales.Current().BcWebRTCSendTimeout())
			case <-p.client.ctx.Done():
				return p.client.ctx.Err()
			case <-p.drained:
			}
		}
		if !p.Direct() {
			return errors.New(locales.Current().BcWebRTCDisconnected())
		}
	}
	raw := js.Global().Get("Uint8Array").New(len(b))
	js.CopyBytesToJS(raw, b)
	p.dc.Call("send", raw)
	return nil
}
func (p *jsPeer) wakeSender() {
	select {
	case p.drained <- struct{}{}:
	default:
	}
}
func (p *jsPeer) Close() {
	if p.closed.Swap(true) {
		return
	}
	p.direct.Store(false)
	p.wakeSender()
	for _, k := range []string{"onicecandidate", "onconnectionstatechange"} {
		p.pc.Set(k, js.Null())
	}
	for _, k := range []string{"onopen", "onclose", "onerror", "onmessage", "onbufferedamountlow"} {
		p.dc.Set(k, js.Null())
	}
	p.dc.Call("close")
	p.pc.Call("close")
	for _, f := range p.callbacks {
		f.Release()
	}
}

func (p *jsPeer) observeCandidate(side string, c js.Value, source string) {
	address := jsEndpoint(c)
	if address == "" || c.Get("protocol").Type() != js.TypeString || c.Get("type").Type() != js.TypeString {
		return
	}
	if side == "peer" {
		rememberJSCandidate(&p.remoteMappings, c, source)
	}
	p.client.addresses.Observe(qroute.CandidateAddress{Side: side, Protocol: strings.ToUpper(c.Get("protocol").String()), Kind: c.Get("type").String(), Address: address, Server: source}, p.client.progress)
}

func jsEndpoint(c js.Value) string {
	ip, port := c.Get("address"), c.Get("port")
	if ip.Type() != js.TypeString || port.Type() != js.TypeNumber {
		return ""
	}
	return net.JoinHostPort(ip.String(), strconv.Itoa(port.Int()))
}
func rememberJSCandidate(m *qroute.CandidateMappings, candidate js.Value, server string) {
	if candidate.Get("type").String() == "srflx" && candidate.Get("port").Type() == js.TypeNumber {
		m.Remember(candidate.Get("address").String(), candidate.Get("port").Int(), server)
	}
}
func jsCandidateSource(m *qroute.CandidateMappings, c js.Value) string {
	if c.Get("type").String() != "srflx" {
		return ""
	}
	if url := c.Get("url"); url.Type() == js.TypeString && url.String() != "" {
		return qroute.NodeAddress(url.String())
	}
	if port := c.Get("port"); port.Type() == js.TypeNumber {
		return m.Lookup(c.Get("address").String(), port.Int())
	}
	return ""
}
func (p *jsPeer) Mapping() qroute.Mapping {
	if !p.Direct() {
		return qroute.Mapping{}
	}
	transport := p.pc.Get("sctp")
	if !transport.Truthy() {
		return qroute.Mapping{}
	}
	dtls := transport.Get("transport")
	if !dtls.Truthy() {
		return qroute.Mapping{}
	}
	ice := dtls.Get("iceTransport")
	if !ice.Truthy() || ice.Get("getSelectedCandidatePair").Type() != js.TypeFunction {
		return qroute.Mapping{}
	}
	pair := ice.Call("getSelectedCandidatePair")
	if !pair.Truthy() {
		return qroute.Mapping{}
	}
	local, remote := pair.Get("local"), pair.Get("remote")
	if !local.Truthy() || !remote.Truthy() {
		return qroute.Mapping{}
	}
	return qroute.Mapping{LocalAddress: jsEndpoint(local), PeerAddress: jsEndpoint(remote), HostPair: local.Get("type").String() == "host" && remote.Get("type").String() == "host", Local: jsCandidateSource(&p.localMappings, local), Remote: jsCandidateSource(&p.remoteMappings, remote)}
}
