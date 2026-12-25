package browserclient

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/monkeyWie/qent/packet"
	qframe "github.com/monkeyWie/qent/packet/frame"
	"github.com/monkeyWie/qent/packet/secure"
	qroute "github.com/monkeyWie/qent/route"
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/relay"
	"github.com/monkeyWie/reignhub/internal/transport"
)

type Object = map[string]any
type Pairing struct {
	Relay, Host, Key, Token string
	RouteName               string
	ICE                     []string
	ICEServers              func(context.Context) []string `json:"-"`
	RelayOnly               bool
	directOnly              bool
	logical                 string
	credentials             *relay.RouteCredentials
	SaveRoutes              func(context.Context, relay.Routes) error `json:"-"`
}
type frame struct {
	RoutePlan  *relay.Routes `json:"routePlan,omitempty"`
	IdleSignal bool          `json:"idleSignal,omitempty"`
	Protocol   int           `json:"protocol"`
	Probe      bool          `json:"probe,omitempty"`
	AllowRelay bool          `json:"allowRelay"`
	Peer       string        `json:"peer"`
	Kind       string        `json:"kind"`
	Body       []byte        `json:"body"`
}

const (
	maxAssemblies = 128
	maxChunkBytes = 20 << 20
)

type chunk = qframe.Chunk
type assembly struct {
	encoding    string
	rawSize     int
	request     string
	parts       [][]byte
	count, size int
	updated     time.Time
}
type peer interface {
	Offer() error
	Signal(Object) error
	Send([]byte) error
	Direct() bool
	Close()
}
type cached struct {
	revision string
	result   any
	bytes    int
}
type Client struct {
	routes       *qroute.PathPool[*Client]
	node         *packet.Link
	hostFeatures control.HostFeatures
	addresses    qroute.CandidateAddresses
	meter        transport.Meter
	mu           sync.Mutex
	sender       transport.Sender
	ctx          context.Context
	cancel       context.CancelFunc
	ws           *websocket.Conn
	dataWS       atomic.Pointer[websocket.Conn]
	p            Pairing
	id, nonce    string
	base, crypto *secure.Cipher
	ready        chan struct{}
	readyOnce    sync.Once
	closeOnce    sync.Once
	heartbeat    atomic.Int64
	relayBeat    atomic.Int64
	signalLost   atomic.Bool
	progress     func(qroute.Progress)
	pc           peer
	pending      map[string]*pendingCall
	chunks       map[string]*assembly
	chunkBytes   int
	cache        map[string]cached
	cacheBytes   int
}

type pendingCall struct {
	method    string
	idle      *transport.ReadIdle
	ctx       context.Context
	responses *transport.Inbox[Object]
}

func id() string {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b[:])
}
func Connect(ctx context.Context, p Pairing) (*Client, error) {
	return connectivity.RetrySetup(ctx, func(setup context.Context) (*Client, error) {
		return connectOnce(setup, p)
	})
}

func connectOnce(ctx context.Context, p Pairing) (*Client, error) {
	l := locales.Current()
	u, e := url.Parse(p.Relay)
	rawKey, ke := hex.DecodeString(p.Key)
	if e != nil || u.User != nil || u.Host == "" || u.Scheme != "wss" && !(u.Scheme == "ws" && CleartextAllowed(u.Hostname())) || ke != nil || len(rawKey) != 32 || len(p.Host) < 16 || p.Token == "" {
		return nil, errors.New(l.BcInvalidPairing())
	}
	u.Path = "/p2p/v1/signal"
	u.RawQuery = url.Values{"id": {p.Host}, "role": {"client"}}.Encode()
	qroute.Report(ctx, "signal", l.BcOpeningSignal(), qroute.StageTimeout)
	qroute.Note(ctx, "signal-endpoint", "signal", l.BcSignalEndpoint(), u.Scheme+"://"+u.Host+u.Path, "info")
	signalCtx, stop := context.WithTimeout(ctx, qroute.StageTimeout)
	ws, welcome, e := openSocket(signalCtx, u.String(), p.Token)
	stop()
	if e != nil {
		return nil, wrapError(l.BcSignalFailed(e.Error()), e)
	}
	qroute.Note(ctx, "signal", "signal", l.BcSignalConnected(), u.Host, "success")
	// Connection lifetime outlives pairing and all ordinary business requests.
	c, e := newClient(ctx, p, ws, welcome.Peer)
	p.credentials.Push(welcome.RoutePlan)
	if e != nil {
		return nil, e
	}
	if welcome.AllowRelay && !p.directOnly {
		u.Path = "/p2p/v1/relay"
		q := u.Query()
		q.Set("peer", c.id)
		u.RawQuery = q.Encode()
		qroute.Note(ctx, "relay-endpoint", "relay", l.BcRelayEndpoint(), u.Scheme+"://"+u.Host+u.Path, "info")
		if p.RelayOnly {
			relayCtx, stop := context.WithTimeout(ctx, qroute.StageTimeout)
			data, err := c.openRelay(relayCtx, u.String())
			stop()
			if err != nil {
				c.Close()
				return nil, wrapError(l.BcRelaySetupFailed(err.Error()), err)
			}
			c.dataWS.Store(data)
		}
		// Optional relay setup follows the connection, not the pairing RPC.
		go func() {
			if !p.RelayOnly {
				select {
				case <-c.ctx.Done():
					return
				case <-time.After(500 * time.Millisecond):
				}
				if strings.HasPrefix(c.Path(), "P2P") {
					return
				}
			}
			c.runRelay(u.String())
		}()
	}
	go c.readLoop()
	go c.keepAlive(welcome.IdleSignal)
	if p.RelayOnly && c.dataWS.Load() == nil {
		c.Close()
		return nil, errors.New(l.BcNoRelayPermission())
	}
	return c.verify(ctx)
}
func newClient(ctx context.Context, p Pairing, ws *websocket.Conn, peerID string) (*Client, error) {
	life, cancel := context.WithCancel(context.Background())
	c := &Client{ctx: life, cancel: cancel, ws: ws, p: p, id: peerID, nonce: id() + id(), ready: make(chan struct{}), pending: map[string]*pendingCall{}, chunks: map[string]*assembly{}, cache: map[string]cached{}, progress: qroute.Observer(ctx)}
	c.heartbeat.Store(time.Now().UnixNano())
	var e error
	c.base, e = secure.Handshake(p.Key, c.id)
	if e != nil {
		c.Close()
		return nil, e
	}
	return c, nil
}
func (c *Client) verify(ctx context.Context) (*Client, error) {
	l := locales.Current()
	p := c.p
	qroute.Report(ctx, "handshake", l.BcStartingHandshake(), qroute.StageTimeout)
	handshake, stop := context.WithTimeout(ctx, qroute.StageTimeout)
	hello, _ := json.Marshal(Object{"rpc": qframe.Version, "clientNonce": c.nonce, "connection": p.logical})
	e := c.relaySend("hello", hello)
	if e == nil {
		select {
		case <-c.ready:
		case <-handshake.Done():
			e = handshake.Err()
		case <-c.ctx.Done():
			e = errors.New(l.BcConnectionLost())
		}
	}
	stop()
	if e != nil {
		c.Close()
		return nil, wrapError(l.BcHandshakeFailed(e.Error()), e)
	}
	qroute.Note(ctx, "handshake", "handshake", l.BcHandshakeComplete(), l.BcHandshakeVerifiedDetail(), "success")
	qroute.Report(ctx, "direct", l.BcTryingDirect(), qroute.StageTimeout)
	if !p.RelayOnly {
		ice := p.ICE
		if p.ICEServers != nil {
			ice = p.ICEServers(ctx)
		}
		for _, u := range ice {
			c.note("stun:"+u, "udp", l.BcStunNode(), u, "info")
		}
		pc, err := newPeer(c, ice)
		if err == nil {
			c.mu.Lock()
			if c.ctx.Err() != nil {
				c.mu.Unlock()
				pc.Close()
				return nil, errors.New(l.WebConnectionCancelled())
			}
			c.pc = pc
			c.mu.Unlock()
			// Keep the path budget independent of browser candidate gathering.
			go func() {
				if err := pc.Offer(); err != nil {
					c.note("ice", "udp", l.BcWebRTCProbeFailed(), err.Error(), "warning")
				}
			}()
		} else {
			c.note("ice", "udp", l.BcWebRTCUnavailable(), err.Error(), "warning")
		}
	}
	pathCtx, stop := context.WithTimeout(ctx, qroute.StageTimeout)
	tick := time.NewTicker(20 * time.Millisecond)
	for {
		c.mu.Lock()
		pc := c.pc
		c.mu.Unlock()
		if pc != nil && pc.Direct() || !p.directOnly && c.relayAvailable() {
			break
		}
		select {
		case <-pathCtx.Done():
			e = wrapError(l.BcDirectFailedNoRelay(pathCtx.Err().Error()), pathCtx.Err())
		case <-c.ctx.Done():
			e = errors.New(l.BcConnectionLost())
		case <-tick.C:
		}
		if e != nil {
			break
		}
	}
	tick.Stop()
	stop()
	if e != nil {
		c.Close()
		return nil, e
	}
	qroute.Report(ctx, "verify", l.BcVerifyingResponse(), qroute.StageTimeout)
	go c.watchPaths()
	verify, stop := context.WithTimeout(ctx, qroute.StageTimeout)
	network, e := c.Call(verify, Object{"method": "network"})
	stop()
	if e != nil {
		c.Close()
		return nil, wrapError(l.BcVerifyFailed(e.Error()), e)
	}
	if status, ok := network.(Object); ok {
		c.hostFeatures.Platform, _ = status["platform"].(string)
		c.hostFeatures.Terminal, _ = status["terminal"].(bool)
		c.hostFeatures.TerminalProfiles, _ = status["terminalProfiles"].(bool)
		c.hostFeatures.Delegation, _ = status["delegation"].(bool)
	}
	c.note("connected", "connected", l.BcConnectedSuccess(), c.Path(), "success")
	c.meter.Connected()
	return c, nil
}

func (c *Client) openRelay(ctx context.Context, endpoint string) (*websocket.Conn, error) {
	data, f, err := openSocket(ctx, endpoint, c.p.Token)
	if err == nil && f.Peer != c.id {
		_ = closeSocket(data)
		err = errors.New(locales.Current().BcRelayIdentityMismatch())
	}
	return data, err
}

func (c *Client) runRelay(endpoint string) {
	for attempt := 0; c.ctx.Err() == nil && !c.signalLost.Load(); attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(connectivity.RetryJitter(min(2*time.Minute, time.Second<<min(attempt-1, 7))))
			select {
			case <-c.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		l := locales.Current()
		socket := c.dataWS.Load()
		if socket == nil {
			c.note("relay-ready", "relay", l.BcPreparingBackupRelay(), l.BcPreparingBackupRelayDetail(), "running")
			setup, stop := context.WithTimeout(c.ctx, qroute.StageTimeout)
			data, err := c.openRelay(setup, endpoint)
			stop()
			if err != nil {
				c.note("relay-ready", "relay", l.BcBackupRelayUnavailable(), err.Error(), "warning")
				continue
			}
			socket = data
			c.dataWS.Store(socket)
		}
		if c.ctx.Err() != nil {
			c.dataWS.CompareAndSwap(socket, nil)
			_ = closeSocket(socket)
			return
		}
		c.relayBeat.Store(time.Now().UnixNano())
		c.note("relay-ready", "relay", l.BcBackupRelayReady(), l.BcBackupRelayReadyDetail(), "success")
		life, cancel := context.WithCancel(c.ctx)
		go c.keepRelayAlive(life, socket)
		for {
			if _, _, err := socket.Read(life); err != nil {
				c.note("relay-lost", "relay", locales.Current().BcBackupRelayLost(), err.Error(), "warning")
				break
			}
			c.relayBeat.Store(time.Now().UnixNano())
		}
		cancel()
		c.dataWS.CompareAndSwap(socket, nil)
		_ = closeSocket(socket)
		return
	}
}

func (c *Client) keepRelayAlive(life context.Context, socket *websocket.Conn) {
	tick := time.NewTicker(25 * time.Second)
	defer tick.Stop()
	lastTick := time.Now()
	for {
		select {
		case <-life.Done():
			return
		case <-tick.C:
			if time.Since(lastTick) > 45*time.Second {
				c.relayBeat.Store(time.Now().UnixNano())
			}
			lastTick = time.Now()
			if time.Since(time.Unix(0, c.relayBeat.Load())) > 85*time.Second {
				l := locales.Current()
				c.note("relay-heartbeat", "relay", l.BcRelayHeartbeatMissed(), l.BcRelayHeartbeatMissedDetail(), "warning")
				closeSocket(socket)
				return
			}
			ctx, stop := context.WithTimeout(life, 10*time.Second)
			confirmed, err := pingSocket(ctx, socket)
			stop()
			if err != nil {
				c.note("relay-heartbeat", "relay", locales.Current().BcRelayHeartbeatFailed(), err.Error(), "warning")
				closeSocket(socket)
				return
			}
			if confirmed {
				c.relayBeat.Store(time.Now().UnixNano())
			}
		}
	}
}
func openSocket(ctx context.Context, endpoint, token string) (*websocket.Conn, frame, error) {
	for attempt := 1; ; attempt++ {
		setup, stop := context.WithTimeout(ctx, connectivity.SocketAttemptTimeout)
		ws, f, err := openSocketOnce(setup, endpoint, token)
		stop()
		if err == nil || attempt >= connectivity.SetupAttempts || ctx.Err() != nil || !connectivity.RetryableSetup(err) {
			return ws, f, err
		}
		l := locales.Current()
		qroute.Note(ctx, fmt.Sprintf("socket-retry:%d", attempt), "signal", l.BcSocketRetrying(), l.BcSocketRetryAttempt(attempt+1, connectivity.SetupAttempts), "warning")
		if err := connectivity.RetryPause(ctx, attempt); err != nil {
			return nil, frame{}, err
		}
	}
}
func openSocketOnce(ctx context.Context, endpoint, token string) (*websocket.Conn, frame, error) {
	var f frame
	ws, _, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{Subprotocols: []string{"reign.p2p.v1", "auth." + base64.RawURLEncoding.EncodeToString([]byte(token))}})
	if err != nil {
		return nil, f, err
	}
	ws.SetReadLimit(2 << 20)
	_, raw, err := ws.Read(ctx)
	if err == nil && (json.Unmarshal(raw, &f) != nil || f.Kind != "welcome" || f.Protocol != 1 || len(f.Peer) != 32) {
		err = errors.New(locales.Current().BcInvalidServiceHandshake())
	}
	if err != nil {
		closeSocket(ws)
		return nil, f, err
	}
	return ws, f, nil
}
func (c *Client) note(id, stage, message, detail, state string) {
	if c.progress != nil && c.ctx.Err() == nil {
		c.progress(qroute.Progress{ID: id, Stage: stage, Message: message, Detail: detail, State: state})
	}
}
func (c *Client) relayAvailable() bool {
	return !c.p.directOnly && c.ctx.Err() == nil && !c.signalLost.Load() && (c.node != nil || c.dataWS.Load() != nil)
}

func (c *Client) recoveringICE() bool {
	c.mu.Lock()
	pc := c.pc
	c.mu.Unlock()
	p, ok := pc.(interface{ Recovering() bool })
	return ok && p.Recovering()
}

// Resume probes the original authenticated data path without re-pairing or
// replaying any command. A brief ICE interruption can heal on this same peer.
func (c *Client) Resume(ctx context.Context) error {
	if c.routes != nil {
		p, release := c.routes.Acquire()
		defer release()
		if p == nil {
			return qroute.ErrNoRoute
		}
		return p.Resume(ctx)
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for c.Path() == "Disconnected" {
		if !c.recoveringICE() {
			return errors.New(locales.Current().BcConnectionLost())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.ctx.Done():
			return errors.New(locales.Current().BcConnectionLost())
		case <-tick.C:
		}
	}
	_, err := c.Call(ctx, Object{"method": "network"})
	return err
}

func (c *Client) watchPaths() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var lost time.Time
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-tick.C:
			if c.Path() != "Disconnected" {
				lost = time.Time{}
				continue
			}
			if lost.IsZero() {
				lost = time.Now()
			}
			// ICE disconnected is transient: allow the existing DTLS/SCTP
			// channel to recover before destroying it and its encryption state.
			if !c.recoveringICE() || time.Since(lost) >= 20*time.Second {
				c.note("paths-lost", "transport", locales.Current().BcPathsLost(), fmt.Sprintf("recoveringICE=%t elapsed=%s", c.recoveringICE(), time.Since(lost).Round(time.Millisecond)), "warning")
				c.Close()
				return
			}
		}
	}
}

func (c *Client) keepAlive(idleSignal bool) {
	tick := time.NewTicker(25 * time.Second)
	defer tick.Stop()
	pulses := 0
	lastRenew := time.Now()
	lastTick := time.Now()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-tick.C:
			if time.Since(lastTick) > 45*time.Second {
				c.heartbeat.Store(time.Now().UnixNano())
			}
			lastTick = time.Now()
			if time.Since(time.Unix(0, c.heartbeat.Load())) > 85*time.Second {
				l := locales.Current()
				c.note("signal-heartbeat", "signal", l.BcSignalHeartbeatMissed(), l.BcSignalHeartbeatMissedDetail(), "warning")
				c.signalLost.Store(true)
				_ = closeSocket(c.ws)
				return
			}
			ctx, stop := context.WithTimeout(c.ctx, 10*time.Second)
			confirmed, err := pingSocket(ctx, c.ws)
			if confirmed {
				c.heartbeat.Store(time.Now().UnixNano())
			}
			pulses++
			if err == nil && pulses%3 == 0 && (!idleSignal || time.Since(lastRenew) >= 6*time.Hour) {
				lastRenew = time.Now()
				err = c.ws.Write(ctx, websocket.MessageText, []byte(`{"kind":"renew"}`))
			}
			stop()
			if err != nil {
				c.note("signal-heartbeat", "signal", locales.Current().BcSignalHeartbeatFailed(), err.Error(), "warning")
				c.signalLost.Store(true)
				_ = closeSocket(c.ws)
				return
			}
		}
	}
}
func (c *Client) aad(kind string, out bool) string {
	return secure.AAD(c.id, kind, !out)
}
func (c *Client) relaySend(kind string, b []byte) error { return c.relayFrame(kind, b, false) }
func (c *Client) relayFrame(kind string, b []byte, probe bool) error {
	c.mu.Lock()
	crypto := c.crypto
	if kind == "hello" {
		crypto = c.base
	}
	c.mu.Unlock()
	if crypto == nil {
		return errors.New(locales.Current().BcHandshakeIncomplete())
	}
	packet, e := crypto.Seal(c.aad(kind, true), b)
	if e != nil {
		return e
	}
	raw, _ := json.Marshal(frame{Peer: c.id, Kind: kind, Body: packet, Probe: probe})
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	if c.node != nil {
		if kind == "chunk" {
			record := byte(1)
			if probe {
				record = 3
			}
			return c.node.Send(ctx, 0, append([]byte{record}, packet...))
		}
		return c.node.Send(ctx, 0, append([]byte{2}, raw...))
	}
	socket := c.ws
	if kind == "chunk" {
		socket = c.dataWS.Load()
		if socket == nil || c.signalLost.Load() {
			return errors.New(locales.Current().BcDirectFailedNoRelayPerm())
		}
	}
	return socket.Write(ctx, websocket.MessageText, raw)
}
func (c *Client) readLoop() {
	defer closeSocket(c.ws)
	for {
		_, raw, e := c.ws.Read(c.ctx)
		if e != nil {
			l := locales.Current()
			c.signalLost.Store(true)
			c.note("signal-lost", "signal", l.BcSignalLost(), e.Error(), "warning")
			if strings.HasPrefix(c.Path(), "P2P") {
				c.note("signal-independent", "signal", l.BcSignalIndependent(), l.BcSignalIndependentDetail(), "info")
			}
			return
		}
		c.heartbeat.Store(time.Now().UnixNano())
		if string(raw) == "reign:pong" {
			continue
		}
		var f frame
		if json.Unmarshal(raw, &f) != nil || f.Peer != c.id {
			continue
		}
		c.handleFrame(f)
	}
}
func (c *Client) handleFrame(f frame) {
	if f.Kind == "lease" && c.node == nil {
		c.p.credentials.Push(f.RoutePlan)
		return
	}
	c.mu.Lock()
	crypto := c.crypto
	c.mu.Unlock()
	if f.Kind == "hello" && crypto == nil {
		plain, e := c.base.Open(c.aad("hello", false), f.Body)
		if e != nil {
			return
		}
		var hello struct {
			Logical                string `json:"connection"`
			RPC                    int
			ClientNonce, HostNonce string
		}
		if json.Unmarshal(plain, &hello) != nil || hello.Logical != c.p.logical || hello.ClientNonce != c.nonce || len(hello.HostNonce) != 64 {
			return
		}
		if hello.RPC != qframe.Version {
			l := locales.Current()
			c.note("protocol-mismatch", "handshake", l.BcProtocolMismatch(), l.BcProtocolMismatchDetail(), "warning")
			c.Close()
			return
		}
		if _, e = hex.DecodeString(hello.HostNonce); e != nil {
			return
		}
		next, e := secure.Session(c.p.Key, c.id, c.nonce, hello.HostNonce, false)
		if e != nil {
			return
		}
		c.mu.Lock()
		c.crypto = next
		c.mu.Unlock()
		c.readyOnce.Do(func() { close(c.ready) })
		return
	}
	if crypto == nil {
		return
	}
	switch f.Kind {
	case "chunk":
		_ = c.receiveChunk(f.Body)
	case "signal":
		b, e := crypto.Open(c.aad("signal", false), f.Body)
		if e != nil {
			return
		}
		var v Object
		if json.Unmarshal(b, &v) != nil {
			return
		}
		c.mu.Lock()
		pc := c.pc
		c.mu.Unlock()
		if pc != nil {
			_ = pc.Signal(v)
		}
	}
}
func (c *Client) receiveChunk(packet []byte) error {
	c.mu.Lock()
	crypto := c.crypto
	c.mu.Unlock()
	if crypto == nil {
		return errors.New(locales.Current().BcHandshakeIncomplete())
	}
	plain, e := crypto.Open(c.aad("chunk", false), packet)
	if e != nil {
		return e
	}
	var part chunk
	if part.UnmarshalBinary(plain) != nil {
		return errors.New(locales.Current().BcInvalidChunk())
	}
	c.meter.Received(len(plain))
	c.mu.Lock()
	pending := c.pending[part.Request]
	if pending == nil {
		for id, a := range c.chunks {
			if a.request == part.Request {
				c.chunkBytes -= a.size
				delete(c.chunks, id)
			}
		}
		c.mu.Unlock()
		return nil
	}
	pending.idle.Touch()
	if pending.method != "network" {
		c.meter.Progress()
	}
	// Single-chunk control, cancel and live replies bypass the multi-chunk
	// reassembly table so heavy transfer backlogs can never drop them.
	if part.Total == 1 && part.Index == 0 {
		c.mu.Unlock()
		decoded, err := qframe.Decode(part.Data, part.Encoding, part.RawSize)
		if err != nil {
			return err
		}
		c.response(decoded)
		return nil
	}
	for k, a := range c.chunks {
		if time.Since(a.updated) > 2*time.Minute {
			c.chunkBytes -= a.size
			delete(c.chunks, k)
		}
	}
	a := c.chunks[part.ID]
	if a == nil {
		if len(c.chunks) >= maxAssemblies || c.chunkBytes+len(part.Data) > maxChunkBytes {
			c.mu.Unlock()
			return errors.New(locales.Current().BcTooManyChunks())
		}
		a = &assembly{parts: make([][]byte, part.Total), updated: time.Now(), request: part.Request, encoding: part.Encoding, rawSize: part.RawSize}
		c.chunks[part.ID] = a
	}
	if a.encoding != part.Encoding || a.rawSize != part.RawSize || a.request != part.Request || len(a.parts) != part.Total || a.parts[part.Index] != nil {
		c.mu.Unlock()
		return nil
	}
	if a.size+len(part.Data) > qframe.MaxPayload || c.chunkBytes+len(part.Data) > maxChunkBytes {
		c.chunkBytes -= a.size
		delete(c.chunks, part.ID)
		c.mu.Unlock()
		return errors.New(locales.Current().BcChunkTooLarge())
	}
	a.updated = time.Now()
	a.parts[part.Index] = part.Data
	a.count++
	a.size += len(part.Data)
	c.chunkBytes += len(part.Data)
	if a.count != part.Total {
		c.mu.Unlock()
		return nil
	}
	c.chunkBytes -= a.size
	delete(c.chunks, part.ID)
	out := make([]byte, 0, a.size)
	for _, p := range a.parts {
		out = append(out, p...)
	}
	c.mu.Unlock()
	decoded, err := qframe.Decode(out, a.encoding, a.rawSize)
	if err != nil {
		return err
	}
	c.response(decoded)
	return nil
}
func (c *Client) response(b []byte) {
	var v Object
	if json.Unmarshal(b, &v) != nil {
		return
	}
	id, _ := v["id"].(string)
	c.mu.Lock()
	pending := c.pending[id]
	c.mu.Unlock()
	if pending != nil && pending.ctx.Err() == nil {
		sequence, _ := v["sequence"].(float64)
		var seq uint32
		if sequence >= 1 && sequence <= 1<<32-1 && float64(uint32(sequence)) == sequence {
			seq = uint32(sequence)
		}
		pending.responses.PushSequence(v, len(b), seq)
	}

}
func (c *Client) Call(ctx context.Context, request Object) (value any, callErr error) {
	if c.routes != nil {
		v, release := c.routes.Acquire()
		defer release()
		if v == nil {
			return nil, qroute.ErrNoRoute
		}
		value, err := v.Call(ctx, request)
		if errors.Is(err, context.DeadlineExceeded) || v.Path() == "Disconnected" {
			c.routes.Check()
		}
		return value, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r := Object{}
	for k, v := range request {
		r[k] = v
	}
	raw, _ := json.Marshal(r)
	cacheKey := string(raw)
	method, _ := r["method"].(string)
	done := c.meter.Begin(method)
	defer func() { done(callErr) }()
	read := control.ReadOnly(method)
	c.mu.Lock()
	previous := c.cache[cacheKey]
	c.mu.Unlock()
	if control.ConditionalRead(method) && previous.revision != "" && (r["progress"] != true || (method == "transcript" && r["historyItems"] != nil)) {
		delete(r, "progress")
		r["revision"] = previous.revision
	}
	requestID, _ := r["id"].(string)
	if requestID == "" {
		requestID = id()
		r["id"] = requestID
	}
	idle := transport.NewReadIdle(control.CancellableRead(method))
	defer idle.Stop()
	pending := transport.NewInbox[Object]()
	defer pending.Close()
	c.mu.Lock()
	if c.pending[requestID] != nil {
		c.mu.Unlock()
		return nil, errors.New(locales.Current().BcDuplicateRequestID())
	}
	c.pending[requestID] = &pendingCall{ctx: ctx, responses: pending, idle: idle, method: method}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.pending, requestID)
		for id, a := range c.chunks {
			if a.request == requestID {
				c.chunkBytes -= a.size
				delete(c.chunks, id)
			}
		}
	}()
	raw, _ = json.Marshal(r)
	if len(raw) > 1<<20 {
		return nil, errors.New(locales.Current().BcRequestTooLarge())
	}
	cancelRead := func() {
		if !control.CancellableRead(method) {
			return
		}
		go func() {
			cancelCtx, stop := context.WithTimeout(c.ctx, 3*time.Second)
			defer stop()
			cancelID := id()
			raw, _ := json.Marshal(Object{"id": cancelID, "method": control.CancelRead, "cancel": requestID, "provider": r["provider"], "session": r["session"]})
			_ = c.send(cancelCtx, cancelID, control.CancelRead, raw)
		}()
	}
	if e := c.send(ctx, requestID, method, raw); e != nil {
		// The host may already be reading when cancellation wins the sender's
		// completion race. Retire that read even if send returned an error.
		cancelRead()
		return nil, e
	}
	idle.Touch()
	var response Object
	var history provider.TranscriptBuffer
	historyBytes := 0
	for {
		select {
		case <-pending.Ready:
			var ok bool
			var err error
			response, ok, err = pending.Take()
			if err != nil {
				cancelRead()
				return nil, err
			}
			if !ok {
				continue
			}
			if response["partial"] == true {
				if method != "transcript" || r["progress"] != true {
					return nil, errors.New("unexpected partial response")
				}
				raw, err := json.Marshal(response["result"])
				if err != nil {
					return nil, err
				}
				historyBytes += len(raw)
				if historyBytes > 16<<20 {
					return nil, errors.New(locales.Current().BcHistoryTooLarge())
				}
				var fragment provider.Transcript
				if err := json.Unmarshal(raw, &fragment); err != nil {
					return nil, err
				}
				if err := history.Add(fragment); err != nil {
					cancelRead()
					return nil, err
				}
				if err := provider.ObserveTranscript(ctx, fragment); err != nil {
					return nil, err
				}
				continue
			}
		case <-idle.C:
			if !idle.Expired() {
				continue
			}
			cancelRead()
			return nil, errors.New(locales.Current().BcReadStalled())
		case <-ctx.Done():
			cancelRead()
			if read || method == "watch" || method == "attachment.read" {
				return nil, ctx.Err()
			}
			return nil, wrapError(locales.Current().BcWriteUnconfirmed(ctx.Err().Error()), ctx.Err())
		case <-c.ctx.Done():
			if read {
				return nil, errors.New(locales.Current().BcDisconnectedReconnect())
			}
			return nil, errors.New(locales.Current().BcDisconnectedUnconfirmed())
		}
		break
	}
	if e, _ := response["error"].(string); e != "" {
		code, _ := response["code"].(string)
		if code == control.ConnectionAuthorizationExpired {
			l := locales.Current()
			c.note("authorization-renewal", "retry", l.BcAuthRenewing(), l.BcAuthRenewingDetail(), "warning")
			c.Close()
			return nil, errors.New(l.BcAuthRenewalRetry())
		}
		return nil, &control.ResponseError{Code: code, Message: e}
	}
	if response["notModified"] == true {
		if response["revision"] != previous.revision || previous.revision == "" {
			return nil, errors.New(locales.Current().BcInvalidSnapshot())
		}
		return previous.result, nil
	}
	result := response["result"]
	if history.Seen {
		raw, err := json.Marshal(result)
		if err != nil {
			return nil, err
		}
		var metadata provider.Transcript
		if err := json.Unmarshal(raw, &metadata); err != nil {
			return nil, err
		}
		if err := history.Add(metadata); err != nil {
			return nil, err
		}
		raw, err = json.Marshal(history.Transcript)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, err
		}
	}
	if control.ConditionalRead(method) {
		revision, _ := response["revision"].(string)
		b, _ := json.Marshal(result)
		if revision != "" && len(b) <= 16<<20 {
			c.mu.Lock()
			if old, ok := c.cache[cacheKey]; ok {
				c.cacheBytes -= old.bytes
				delete(c.cache, cacheKey)
			}
			for k, v := range c.cache {
				if len(c.cache) < 32 && c.cacheBytes+len(b) <= 16<<20 {
					break
				}
				c.cacheBytes -= v.bytes
				delete(c.cache, k)
			}
			c.cache[cacheKey] = cached{revision, result, len(b)}
			c.cacheBytes += len(b)
			c.mu.Unlock()
		}
	}
	return result, nil
}
func (c *Client) send(ctx context.Context, requestID, method string, raw []byte) error {
	c.mu.Lock()
	pc, crypto := c.pc, c.crypto
	c.mu.Unlock()
	if crypto == nil || c.ctx.Err() != nil {
		return errors.New(locales.Current().BcConnectionClosed())
	}
	direct := pc != nil && pc.Direct()
	sendCtx := transport.WithRequest(ctx, method, requestID)
	priority := transport.PriorityFor(sendCtx, len(raw))
	rawSize := len(raw)
	raw, encoding, err := qframe.Encode(raw)
	if err != nil {
		return err
	}
	count := max(1, (len(raw)+qframe.ChunkSize-1)/qframe.ChunkSize)
	transfer := id()
	for i := 0; i < count; i++ {
		part, err := (chunk{Request: requestID, ID: transfer, Index: i, Total: count, Encoding: encoding, RawSize: rawSize, Data: raw[i*qframe.ChunkSize : min(len(raw), (i+1)*qframe.ChunkSize)]}).MarshalBinary()
		if err != nil {
			return err
		}
		if err := c.sender.Send(sendCtx, c.ctx, priority, func() error { return c.sendPart(part, pc, crypto, direct, transport.IsProbe(method)) }); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) sendPart(part []byte, pc peer, crypto *secure.Cipher, direct, probe bool) (sendErr error) {
	defer func() {
		if sendErr == nil {
			c.meter.Sent(len(part))
		}
	}()
	if direct {
		packet, e := crypto.Seal(c.aad("chunk", true), part)
		if e != nil {
			return e
		}
		if e = pc.Send(packet); e != nil {
			return wrapError(locales.Current().BcDirectSendUnconfirmed(e.Error()), e)
		}
	} else if c.p.directOnly {
		return errors.New(locales.Current().BcDirectDisconnected())
	} else if e := c.relayFrame("chunk", part, probe); e != nil {
		return e
	}
	return nil
}

// HostFeatures comes from the encrypted connection verification.
func (c *Client) HostFeatures() control.HostFeatures {
	if c.routes != nil {
		if v := c.routes.Active(); v != nil {
			return v.HostFeatures()
		}
		return control.HostFeatures{}
	}
	return c.hostFeatures
}

func (c *Client) CheckPaths() {
	if c.routes != nil {
		c.routes.Check()
	}
}

func (c *Client) Path() string {
	if c.routes != nil {
		if v := c.routes.Active(); v != nil {
			return v.Path()
		}
		return "Disconnected"
	}
	if c.ctx.Err() != nil {
		return "Disconnected"
	}
	c.mu.Lock()
	pc := c.pc
	c.mu.Unlock()
	if pc != nil && pc.Direct() {
		return "P2P · WebRTC"
	}
	if c.signalLost.Load() || !c.relayAvailable() {
		return "Disconnected"
	}
	if c.p.RouteName != "" {
		return "Relay · " + c.p.RouteName
	}
	return "Relay · WebSocket"
}
func (c *Client) Connected() bool {
	return c.Path() != "Disconnected"
}
func (c *Client) Close() {
	if c.routes != nil {
		c.routes.Close()
		return
	}
	c.cancel()
	c.closeOnce.Do(func() {
		if c.node != nil {
			c.node.Close()
		}
		if c.ws != nil {
			closeSocket(c.ws)
		}
		if socket := c.dataWS.Swap(nil); socket != nil {
			closeSocket(socket)
		}
		c.mu.Lock()
		pc := c.pc
		c.pc = nil
		c.chunks = map[string]*assembly{}
		c.chunkBytes = 0
		c.mu.Unlock()
		if pc != nil {
			pc.Close()
		}
	})
}
func (c *Client) signal(v Object) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	return c.relaySend("signal", b)
}
func STUN(policy Object) []string {
	values := []string{}
	seen := map[string]bool{}
	for _, key := range []string{"publicStun", "selfStun"} {
		switch v := policy[key].(type) {
		case []any:
			for _, raw := range v {
				if s, ok := raw.(string); ok && strings.HasPrefix(s, "stun:") && !seen[s] && len(values) < 16 {
					seen[s] = true
					values = append(values, s)
				}
			}
		case []string:
			for _, s := range v {
				if strings.HasPrefix(s, "stun:") && !seen[s] && len(values) < 16 {
					seen[s] = true
					values = append(values, s)
				}
			}
		}
	}
	return values
}

func (c *Client) Metrics() map[string]any {
	if c.routes != nil {
		active, result := c.routes.Diagnostics()
		if active != nil {
			result["activePath"] = active.Path()
			for k, v := range active.Metrics() {
				result[k] = v
			}
		}
		return result
	}
	return c.meter.Snapshot()
}

type wrappedError struct {
	msg string
	err error
}

func (e wrappedError) Error() string { return e.msg }
func (e wrappedError) Unwrap() error { return e.err }

func wrapError(msg string, err error) error { return wrappedError{msg: msg, err: err} }
