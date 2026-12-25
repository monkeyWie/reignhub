package relay

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/monkeyWie/qent/packet"
)

// One authenticated management socket per operator and relay identity. Data
// never crosses it. A lost socket fences all of its grants before redial.
type controlPool struct {
	mu      sync.Mutex
	sockets map[string]*controlSocket
	http    *http.Client
	lastLog map[string]time.Time
}

func (p *controlPool) logf(key, format string, args ...any) {
	p.mu.Lock()
	if p.lastLog == nil {
		p.lastLog = make(map[string]time.Time)
	}
	now := time.Now()
	if now.Sub(p.lastLog[key]) < 30*time.Second {
		p.mu.Unlock()
		return
	}
	p.lastLog[key] = now
	p.mu.Unlock()
	log.Printf("relay control: "+format, args...)
}

type controlSocket struct {
	pool  *controlPool
	key   string
	conn  *websocket.Conn
	ready chan struct{}
	done  chan struct{}
	mu    sync.Mutex
	slots map[string]*controlSlot
	idle  *time.Timer
}

type controlSlot struct {
	result chan bool
	close  func()
	until  int64
	timer  *time.Timer
}

type controlMessage struct {
	Op     string `json:"op"`
	Holder string `json:"holder"`
	Host   string `json:"host,omitempty"`
	Client string `json:"client,omitempty"`
	Until  int64  `json:"until,omitempty"`
}

var errAdmission = errors.New("managed relay authorization unavailable")

func (p *controlPool) get(ctx context.Context, endpoint string, signer ed25519.PrivateKey) (*controlSocket, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "wss" || u.Host == "" || u.User != nil || u.EscapedPath() != "/api/relay/control" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errAdmission
	}
	pin := packet.Pin(signer)
	key := endpoint + "|" + pin
	p.mu.Lock()
	if p.sockets == nil {
		p.sockets = make(map[string]*controlSocket)
	}
	s := p.sockets[key]
	if s == nil {
		s = &controlSocket{pool: p, key: key, ready: make(chan struct{}), done: make(chan struct{}), slots: make(map[string]*controlSlot)}
		p.sockets[key] = s
		go s.run(endpoint, pin, signer)
	}
	p.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		return nil, errAdmission
	case <-s.ready:
		return s, nil
	}
}

func (s *controlSocket) run(endpoint, pin string, signer ed25519.PrivateKey) {
	defer s.shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	conn, err := s.pool.dialControl(ctx, endpoint, pin, signer)
	cancel()
	if err != nil {
		s.pool.logf("dial:"+endpoint, "connect %s failed: %v", endpoint, err)
		return
	}
	conn.SetReadLimit(4096)
	s.mu.Lock()
	s.conn = conn
	s.armIdle()
	close(s.ready)
	s.mu.Unlock()
	go s.watch()
	for {
		typ, data, err := conn.Read(context.Background())
		if err != nil || typ != websocket.MessageText {
			if err != nil {
				s.pool.logf("read:"+endpoint, "control socket closed: %v", err)
			}
			return
		}
		var m controlMessage
		if json.Unmarshal(data, &m) != nil || !idPattern.MatchString(m.Holder) || (m.Op != "allow" && m.Op != "deny" && m.Op != "revoke") {
			return
		}
		s.apply(m)
	}
}

func (s *controlSocket) watch() {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-tick.C:
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			err := s.conn.Ping(ctx)
			cancel()
			if err != nil {
				s.shutdown()
				return
			}
		}
	}
}

func (s *controlSocket) armIdle() {
	if len(s.slots) == 0 {
		s.idle = time.AfterFunc(15*time.Minute, func() { s.stop(true) })
	}
}

func (s *controlSocket) shutdown() { s.stop(false) }
func (s *controlSocket) stop(idle bool) {
	s.mu.Lock()
	if idle && len(s.slots) > 0 {
		s.mu.Unlock()
		return
	}
	select {
	case <-s.done:
		s.mu.Unlock()
		return
	default:
	}
	close(s.done)
	if s.idle != nil {
		s.idle.Stop()
	}
	holders := s.slots
	s.slots = nil
	for _, slot := range holders {
		if slot.timer != nil {
			slot.timer.Stop()
		}
	}
	s.mu.Unlock()
	s.pool.mu.Lock()
	if s.pool.sockets[s.key] == s {
		delete(s.pool.sockets, s.key)
	}
	s.pool.mu.Unlock()
	if s.conn != nil {
		s.conn.CloseNow()
	}
	for _, slot := range holders {
		slot.close()
	}
}

func (s *controlSocket) send(ctx context.Context, m controlMessage) error {
	b, _ := json.Marshal(m)
	err := s.conn.Write(ctx, websocket.MessageText, b)
	if err != nil {
		s.shutdown()
	}
	return err
}

func (s *controlSocket) apply(m controlMessage) {
	s.mu.Lock()
	slot := s.slots[m.Holder]
	if slot == nil {
		s.mu.Unlock()
		return
	}
	if slot.timer != nil {
		slot.timer.Stop()
	}
	now := time.Now()
	allowed := m.Op == "allow" && m.Until > now.Unix() && m.Until <= now.Unix()+3660
	if allowed {
		slot.until = m.Until
		slot.timer = time.AfterFunc(time.Unix(m.Until, 0).Sub(now), func() {
			s.mu.Lock()
			valid := s.slots[m.Holder] == slot && slot.until <= time.Now().Unix()
			if valid {
				delete(s.slots, m.Holder)
				s.armIdle()
			}
			s.mu.Unlock()
			if valid {
				slot.close()
			}
		})
	} else {
		delete(s.slots, m.Holder)
		s.armIdle()
	}
	select {
	case slot.result <- allowed:
	default:
	}
	s.mu.Unlock()
	if !allowed {
		slot.close()
	}
}

func (s *controlSocket) release(holder string) {
	s.mu.Lock()
	slot := s.slots[holder]
	if slot != nil {
		delete(s.slots, holder)
		if slot.timer != nil {
			slot.timer.Stop()
		}
		s.armIdle()
	}
	s.mu.Unlock()
	if slot != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.send(ctx, controlMessage{Op: "release", Holder: holder})
	}
}

type relayAdmission struct {
	pool       *controlPool
	endpoint   string
	signer     ed25519.PrivateKey
	invite     Invitation
	close      func()
	mu         sync.Mutex
	socket     *controlSocket
	holder     string
	window     time.Time
	probeBytes int
}

func (u *relayAdmission) admit(ctx context.Context, b []byte) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	now := time.Now()
	if u.socket != nil {
		s := u.socket
		s.mu.Lock()
		slot := s.slots[u.holder]
		valid := slot != nil && slot.until > now.Unix()
		s.mu.Unlock()
		if !valid {
			return errAdmission
		}
		return nil
	}
	// Bound setup and health probes before the first business frame.
	if len(b) > 0 && (b[0] == 2 || b[0] == 3 || b[0] == '{') {
		if now.Sub(u.window) >= time.Minute {
			u.window = now
			u.probeBytes = 0
		}
		u.probeBytes += len(b)
		if u.probeBytes <= 65536 {
			return nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	s, err := u.pool.get(ctx, u.endpoint, u.signer)
	if err != nil {
		return err
	}
	holder := ID()
	slot := &controlSlot{result: make(chan bool, 1), close: u.close}
	s.mu.Lock()
	if s.slots == nil || len(s.slots) >= 8192 {
		s.mu.Unlock()
		return errAdmission
	}
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
	s.slots[holder] = slot
	s.mu.Unlock()
	if err = s.send(ctx, controlMessage{Op: "acquire", Holder: holder, Host: u.invite.Host, Client: u.invite.Device}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		s.release(holder)
		return ctx.Err()
	case <-s.done:
		return errAdmission
	case ok := <-slot.result:
		if !ok {
			return errAdmission
		}
	}
	s.mu.Lock()
	active := s.slots[holder] == slot && slot.until > time.Now().Unix()
	s.mu.Unlock()
	if !active {
		return errAdmission
	}
	u.socket, u.holder = s, holder
	return nil
}

func (u *relayAdmission) release() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.socket != nil {
		u.socket.release(u.holder)
		u.socket = nil
	}
}
