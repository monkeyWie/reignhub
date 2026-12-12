package relay

import (
	"context"
	"github.com/coder/websocket"
	"time"
)

func (s *Server) watchOnline(parent context.Context, ws *websocket.Conn, id, credential, device string) {
	ctx, cancel := context.WithTimeout(parent, 6*time.Hour)
	defer cancel()
	ws.SetReadLimit(128)
	wake := make(chan struct{})
	s.mu.Lock()
	if s.rooms[id] != nil {
		close(wake)
	} else {
		if s.waiting == nil {
			s.waiting = map[string]map[chan struct{}]bool{}
		}
		if len(s.waiting[id]) >= 64 {
			s.mu.Unlock()
			return
		}
		if s.waiting[id] == nil {
			s.waiting[id] = map[chan struct{}]bool{}
		}
		s.waiting[id][wake] = true
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.waiting[id], wake)
		if len(s.waiting[id]) == 0 {
			delete(s.waiting, id)
		}
		s.mu.Unlock()
	}()
	go func() {
		defer cancel()
		for {
			_, b, err := ws.Read(ctx)
			if err != nil || string(b) != "reign:ping" || !replyPing(ctx, ws) {
				return
			}
		}
	}()
	select {
	case <-ctx.Done():
		return
	case <-wake:
	}
	if s.AuthorizeContext != nil {
		if d, ok := s.AuthorizeContext(ctx, credential, id, "client"); !ok || d != device {
			return
		}
	} else if s.Authorize != nil {
		if d, ok := s.Authorize(credential, id, "client"); !ok || d != device {
			return
		}
	}
	write, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	_ = ws.Write(write, websocket.MessageText, []byte("online:"+id))
}
