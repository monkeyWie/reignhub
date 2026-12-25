package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/monkeyWie/qent/packet"
)

const registerReadIdle = 75 * time.Second

type Invitation struct {
	Host   string `json:"host"`
	Device string `json:"device"` // controller
	Peer   string `json:"peer"`
}
type memberRequest struct {
	Invitation
	Challenge  string `json:"challenge,omitempty"`
	Op         string `json:"op"`
	Namespace  string `json:"namespace"`
	ControlURL string `json:"controlUrl,omitempty"`
}
type rendezvous struct {
	control    controlPool
	revoked    map[string]bool
	admitted   map[*packet.Link]Invitation
	mu         sync.Mutex
	hosts      map[string]*packet.Link
	registered chan struct{}
	waiting    map[string]*meeting
	lastLog    map[string]time.Time
}
type meeting struct {
	invitation Invitation
	accept     chan *packet.Link
	done       chan struct{}
}

func (r *rendezvous) logf(key, format string, args ...any) {
	r.mu.Lock()
	if r.lastLog == nil {
		r.lastLog = make(map[string]time.Time)
	}
	now := time.Now()
	if now.Sub(r.lastLog[key]) < 30*time.Second {
		r.mu.Unlock()
		return
	}
	r.lastLog[key] = now
	r.mu.Unlock()
	log.Printf("native relay: "+format, args...)
}

func sendObject(ctx context.Context, l *packet.Link, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return l.Send(ctx, 0, data)
}
func (e *Enrollment) Open(ctx context.Context, l *packet.Link, op string, invite Invitation) error {
	proof, err := e.answerChallenge(ctx, l, op, invite)
	if err != nil {
		return err
	}
	return confirmAdmission(ctx, l, proof)
}

func (e *Enrollment) answerChallenge(ctx context.Context, l *packet.Link, op string, invite Invitation) ([]byte, error) {
	req := memberRequest{Invitation: invite, Op: op, Namespace: e.Namespace, ControlURL: e.ControlURL}
	if l.Network == "WSS" {
		req.Challenge = ID()
	}
	if err := sendObject(ctx, l, req); err != nil {
		return nil, err
	}
	nonce, err := l.Setup(ctx)
	if err != nil {
		return nil, err
	}
	if l.Network == "WSS" {
		// The public HTTPS certificate may belong to a reverse proxy. Bind the
		// application-layer challenge to the node advertised during enrollment.
		pub, err := b64.DecodeString(e.Pin)
		if err != nil || len(pub) != ed25519.PublicKeySize || len(nonce) != 32+ed25519.SignatureSize || !ed25519.Verify(pub, nodeChallenge(req, nonce[:32]), nonce[32:]) {
			return nil, errors.New("relay node identity mismatch")
		}
		nonce = nonce[:32]
	}
	if !idPattern.Match(nonce) {
		return nil, errors.New("invalid node challenge")
	}
	key, err := hex.DecodeString(e.Key)
	if err != nil || len(key) != 32 {
		return nil, errors.New("invalid enrollment")
	}
	return signingMAC(key, "join", op, invite.Host, invite.Device, invite.Peer, string(nonce)), nil
}

func confirmAdmission(ctx context.Context, l *packet.Link, proof []byte) error {
	if err := l.Send(ctx, 0, proof); err != nil {
		return err
	}
	ack, err := l.Setup(ctx)
	if err != nil {
		return err
	}
	if string(ack) != "ready" {
		return errors.New("node did not admit connection")
	}
	return nil
}
func nodeChallenge(req memberRequest, nonce []byte) []byte {
	return bytes.Join([][]byte{[]byte("reign-node-v1"), []byte(req.Namespace), []byte(req.Op), []byte(req.Peer), []byte(req.Challenge), nonce}, []byte{0})
}
func (r *rendezvous) serve(ctx, setup context.Context, l *packet.Link, secret []byte, signer ed25519.PrivateKey, req memberRequest) {
	i := req.Invitation
	if !namespacePattern.MatchString(req.Namespace) || !idPattern.MatchString(i.Host) || !idPattern.MatchString(i.Device) || !idPattern.MatchString(i.Peer) {
		r.logf("invalid-req", "rejected invalid request net=%s op=%s", l.Network, req.Op)
		return
	}
	role, device := "host", i.Host
	switch req.Op {
	case "connect":
		role, device = "client", i.Device
	case "register":
		if i.Device != i.Host {
			return
		}
	case "accept":
	default:
		return
	}
	nonce := ID()
	challenge := []byte(nonce)
	if l.Network == "WSS" {
		if !idPattern.MatchString(req.Challenge) {
			return
		}
		challenge = append(challenge, ed25519.Sign(signer, nodeChallenge(req, challenge))...)
	}
	if l.Send(setup, 0, challenge) != nil {
		return
	}
	proof, err := l.Setup(setup)
	if err != nil {
		r.logf("proof-read:"+l.Network+":"+req.Op, "proof read failed net=%s op=%s: %v", l.Network, req.Op, err)
		return
	}
	if !hmac.Equal(proof, signingMAC(memberKey(secret, req.Namespace, req.ControlURL, i.Host, device, role), "join", req.Op, i.Host, i.Device, i.Peer, nonce)) {
		r.logf("proof-bad:"+l.Network+":"+req.Op, "rejected mismatched membership proof net=%s op=%s", l.Network, req.Op)
		return
	}
	r.mu.Lock()
	if r.revoked[i.Host] || r.revoked[i.Device] {
		r.mu.Unlock()
		r.logf("revoked:"+req.Op, "rejected revoked device net=%s op=%s", l.Network, req.Op)
		return
	}
	if r.admitted == nil {
		r.admitted = make(map[*packet.Link]Invitation)
	}
	r.admitted[l] = i
	r.mu.Unlock()
	defer func() { r.mu.Lock(); delete(r.admitted, l); r.mu.Unlock() }()
	var usage *relayAdmission
	if req.Op == "connect" && req.ControlURL != "" {
		usage = &relayAdmission{pool: &r.control, endpoint: req.ControlURL, signer: signer, invite: i, close: l.Close}
		defer usage.release()
	}
	hostKey := req.Namespace + "/" + i.Host
	meetingKey := req.Namespace + "/" + i.Peer
	switch req.Op {
	case "register":
		if l.Send(setup, 0, []byte("ready")) != nil {
			return
		}
		r.mu.Lock()
		if r.hosts == nil {
			r.hosts = make(map[string]*packet.Link)
		}
		old := r.hosts[hostKey]
		r.hosts[hostKey] = l
		if r.registered != nil {
			close(r.registered)
			r.registered = nil
		}
		r.mu.Unlock()
		defer func() {
			r.mu.Lock()
			if r.hosts[hostKey] == l {
				delete(r.hosts, hostKey)
			}
			r.mu.Unlock()
		}()
		if old != nil {
			old.Close()
		}
		l.ReceiveIdle(registerReadIdle, func(lane byte, b []byte) error {
			if lane != 0 || string(b) != "ping" {
				return errors.New("invalid registration record")
			}
			return l.Send(ctx, 0, []byte("pong"))
		})
	case "connect":
		m := &meeting{invitation: i, accept: make(chan *packet.Link), done: make(chan struct{})}
		r.mu.Lock()
		host := r.hosts[hostKey]
		if r.waiting == nil {
			r.waiting = make(map[string]*meeting)
		}
		if r.waiting[meetingKey] != nil || len(r.waiting) >= 256 {
			r.mu.Unlock()
			return
		}
		r.waiting[meetingKey] = m
		r.mu.Unlock()
		defer func() { r.mu.Lock(); delete(r.waiting, meetingKey); r.mu.Unlock(); close(m.done) }()
		for host == nil {
			r.mu.Lock()
			host = r.hosts[hostKey]
			if r.registered == nil {
				r.registered = make(chan struct{})
			}
			registered := r.registered
			r.mu.Unlock()
			if host == nil {
				select {
				case <-setup.Done():
					r.logf("host-absent:"+l.Network, "connect timed out waiting for host registration net=%s", l.Network)
					return
				case <-registered:
				}
			}
		}
		if err := sendObject(setup, host, i); err != nil {
			r.logf("invite-send:"+l.Network, "failed delivering invitation to host net=%s: %v", l.Network, err)
			return
		}
		var other *packet.Link
		select {
		case other = <-m.accept:
		case <-setup.Done():
			r.logf("accept-timeout:"+l.Network, "connect timed out waiting for host accept net=%s", l.Network)
			return
		}
		defer other.Close()
		if l.Send(setup, 0, []byte("ready")) != nil {
			return
		}
		var wg sync.WaitGroup
		forward := func(src, dst *packet.Link) {
			defer dst.Close()
			src.Receive(func(lane byte, b []byte) error {
				if len(b) == 1 && b[0] == 4 && src == l {
					if usage != nil {
						usage.release()
					}
					return nil
				}
				if usage != nil {
					if err := usage.admit(ctx, b); err != nil {
						r.logf("admit:"+l.Network, "relay admission rejected net=%s: %v", l.Network, err)
						return err
					}
				}
				return dst.Send(ctx, lane, b)
			})
		}
		wg.Go(func() { forward(other, l) })
		forward(l, other)
		wg.Wait()
	case "accept":
		r.mu.Lock()
		m := r.waiting[meetingKey]
		r.mu.Unlock()
		if m == nil || m.invitation != i {
			return
		}
		if l.Send(setup, 0, []byte("ready")) != nil {
			return
		}
		select {
		case m.accept <- l:
		case <-setup.Done():
			return
		case <-m.done:
			return
		}
		select {
		case <-ctx.Done():
		case <-m.done:
		}
	}
}

// ReceiveInvitations runs on a link already admitted for registration.
func (e *Enrollment) ReceiveInvitations(ctx context.Context, l *packet.Link, notify func(Invitation)) error {
	life, end := context.WithCancel(ctx)
	defer end()
	var mu sync.Mutex
	last := time.Now()
	go func() {
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-life.Done():
				return
			case <-tick.C:
				mu.Lock()
				stale := time.Since(last) > 65*time.Second
				mu.Unlock()
				if stale || l.Send(life, 0, []byte("ping")) != nil {
					l.Close()
					return
				}
			}
		}
	}()
	l.Receive(func(lane byte, b []byte) error {
		if lane != 0 {
			return errors.New("invalid invitation lane")
		}
		mu.Lock()
		last = time.Now()
		mu.Unlock()
		if string(b) == "pong" {
			return nil
		}
		var i Invitation
		if json.Unmarshal(b, &i) != nil || i.Host != e.Host || !idPattern.MatchString(i.Peer) || !idPattern.MatchString(i.Device) {
			return errors.New("invalid invitation")
		}
		notify(i)
		return nil
	})
	return errors.New("node registration disconnected")
}

func (s *Server) SetRevokedDevices(ids []string) {
	blocked := make(map[string]bool, len(ids))
	for _, id := range ids {
		blocked[id] = true
	}
	r := &s.meet
	r.mu.Lock()
	r.revoked = blocked
	var closeLinks []*packet.Link
	for link, invite := range r.admitted {
		if blocked[invite.Host] || blocked[invite.Device] {
			closeLinks = append(closeLinks, link)
		}
	}
	r.mu.Unlock()
	for _, link := range closeLinks {
		link.Close()
	}
}
