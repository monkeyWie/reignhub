// Package server implements Qent's account-free rendezvous and opaque relay.
package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	r "github.com/monkeyWie/qent/internal/rendezvous"
)

type registration struct {
	c     net.Conn
	write sync.Mutex
}
type pending struct {
	host string
	join chan net.Conn
	deny chan struct{}
}
type Server struct {
	// DERP advertises a trusted operator endpoint for the UDP tunnel.
	DERP string
	// Admit may further restrict authenticated registrations and calls.
	Admit   func(host, peer string) bool
	Origins []string
	mu      sync.Mutex
	hosts   map[string]*registration
	waits   map[string]*pending
	active  map[net.Conn]bool
	closed  bool
}

func New() *Server {
	return &Server{hosts: map[string]*registration{}, waits: map[string]*pending{}, active: map[net.Conn]bool{}}
}
func (s *Server) Close() error {
	s.mu.Lock()
	s.closed = true
	var cs []net.Conn
	for c := range s.active {
		cs = append(cs, c)
	}
	s.mu.Unlock()
	for _, c := range cs {
		c.Close()
	}
	return nil
}
func (s *Server) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if len(req.URL.Path) != len("/qent/")+43 || req.URL.Path[:6] != "/qent/" || !r.Valid(req.URL.Path[6:]) {
		http.NotFound(w, req)
		return
	}
	ws, e := websocket.Accept(w, req, &websocket.AcceptOptions{OriginPatterns: s.Origins, Subprotocols: []string{r.WatchProtocol}})
	if e != nil {
		return
	}
	kind := websocket.MessageBinary
	if ws.Subprotocol() == r.WatchProtocol {
		kind = websocket.MessageText
	}
	c := websocket.NetConn(context.Background(), ws, kind)
	ws.SetReadLimit(65536)
	s.serve(c, req.URL.Path[6:])
}
func (s *Server) serve(c net.Conn, room string) {
	s.mu.Lock()
	if s.closed || len(s.active) >= 4096 {
		s.mu.Unlock()
		c.Close()
		return
	}
	s.active[c] = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.active, c); s.mu.Unlock(); c.Close() }()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	nonce := r.Random()
	if r.Send(c, r.Frame{Op: "challenge", Token: nonce, DERP: s.DERP}) != nil {
		return
	}
	f, e := r.Read(c)
	if e != nil || (room != "" && room != f.Host) || !f.Verify(nonce) || (s.Admit != nil && !s.Admit(f.Host, f.ID)) {
		return
	}
	ok := r.Frame{Op: "ok"}
	switch f.Op {
	case "listen":
		if f.Host != f.ID {
			return
		}
		reg := &registration{c: c}
		reg.write.Lock()
		s.mu.Lock()
		old := s.hosts[f.ID]
		s.hosts[f.ID] = reg
		s.mu.Unlock()
		err := r.Send(c, ok)
		reg.write.Unlock()
		if old != nil {
			old.c.Close()
		}
		defer func() {
			s.mu.Lock()
			if s.hosts[f.ID] == reg {
				delete(s.hosts, f.ID)
			}
			s.mu.Unlock()
		}()
		if err != nil {
			return
		}
		for {
			c.SetReadDeadline(time.Now().Add(90 * time.Second))
			h, e := r.Read(c)
			if e == nil && h.Op == "reject" {
				s.mu.Lock()
				if p := s.waits[h.Token]; p != nil && p.host == f.Host && s.hosts[f.ID] == reg {
					delete(s.waits, h.Token)
					close(p.deny)
				}
				s.mu.Unlock()
				continue
			}
			if e != nil || h.Op != "ping" {
				return
			}
			if reg.send(r.Frame{Op: "pong"}) != nil {
				return
			}
		}
	case "dial":
		token := r.Random()
		p := &pending{f.Host, make(chan net.Conn), make(chan struct{})}
		s.mu.Lock()
		reg := s.hosts[f.Host]
		if reg != nil {
			s.waits[token] = p
		}
		s.mu.Unlock()
		if reg == nil {
			return
		}
		defer func() { s.mu.Lock(); delete(s.waits, token); s.mu.Unlock() }()
		if reg.send(r.Frame{Op: "invite", ID: f.ID, Token: token}) != nil {
			return
		}
		select {
		case <-p.deny:
			r.Send(c, r.Frame{Op: "denied"})
			return
		case join := <-p.join:
			if r.Send(c, ok) != nil {
				join.Close()
				return
			}
			c.SetDeadline(time.Time{})
			copyPair(c, join)
		case <-time.After(8 * time.Second):
		}
	case "join":
		if f.Host != f.ID {
			return
		}
		s.mu.Lock()
		p := s.waits[f.Token]
		if p != nil && p.host == f.Host {
			delete(s.waits, f.Token)
		}
		s.mu.Unlock()
		if p == nil || p.host != f.Host || r.Send(c, ok) != nil {
			return
		}
		c.SetDeadline(time.Time{})
		done := make(chan struct{})
		leg := &joined{Conn: c, done: done}
		select {
		case p.join <- leg:
			<-done
		case <-time.After(time.Second):
		}
	}
}

type joined struct {
	net.Conn
	done chan struct{}
	once sync.Once
}

func (j *joined) Close() error { j.once.Do(func() { close(j.done) }); return nil }
func (rg *registration) send(m r.Frame) error {
	rg.write.Lock()
	defer rg.write.Unlock()
	rg.c.SetWriteDeadline(time.Now().Add(4 * time.Second))
	return r.Send(rg.c, m)
}
func copyPair(a, b net.Conn) {
	done := make(chan struct{})
	go func() { io.Copy(b, a); b.Close(); close(done) }()
	io.Copy(a, b)
	a.Close()
	<-done
	b.Close()
}
