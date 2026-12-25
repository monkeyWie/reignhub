package agentcli

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net"
	"sync"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
)

type Controller interface {
	List() ([]map[string]any, error)
	Call(context.Context, string, control.Request) (any, error)
}

type Server struct {
	life            context.Context
	revision        string
	changed         chan struct{}
	waiters         chan struct{}
	fetching        chan struct{}
	hub             Controller
	db              *sql.DB
	listener        net.Listener
	cancel          context.CancelFunc
	mu              sync.Mutex
	tasks           map[string]task
	operations      map[string]*operation
	quitting        bool
	directCount     int
	operationOrder  uint64
	historyRevision string
	delegation      context.Context
	stopDelegation  context.CancelFunc
}

func Start(parent context.Context, hub Controller, db *sql.DB) (*Server, error) {
	return StartWithDelegation(parent, hub, db, true)
}

func StartWithDelegation(parent context.Context, hub Controller, db *sql.DB, delegation bool) (*Server, error) {
	l, err := listen()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	s := &Server{db: db, life: ctx, changed: make(chan struct{}), revision: "start", waiters: make(chan struct{}, 32), fetching: make(chan struct{}, 2), hub: hub, listener: l, cancel: cancel, tasks: map[string]task{}, operations: map[string]*operation{}}
	if err := s.restoreOperations(); err != nil {
		s.Close()
		return nil, err
	}
	s.SetDelegation(delegation)
	if delegation {
		if err := s.restore(); err != nil {
			s.Close()
			return nil, err
		}
	}
	go s.serve(ctx)
	return s, nil
}

// Keep the socket and in-flight direct transfers independent of task access.
func (s *Server) SetDelegation(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if enabled && s.delegation == nil {
		s.delegation, s.stopDelegation = context.WithCancel(s.life)
	} else if !enabled && s.delegation != nil {
		s.stopDelegation()
		s.delegation = nil
		clear(s.tasks)
		s.signalLocked()
	}
}

func (s *Server) Close() { s.cancel(); _ = s.listener.Close() }

func (s *Server) serve(ctx context.Context) {
	slots := make(chan struct{}, 12)
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			go s.handle(ctx, conn, slots)
		default:
			conn.Close()
		}
	}
}
func (s *Server) handle(parent context.Context, c net.Conn, slots chan struct{}) {
	defer func() { <-slots }()
	defer c.Close()
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	stop := context.AfterFunc(parent, func() { c.Close() })
	defer stop()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	var r request
	dec := json.NewDecoder(io.LimitReader(c, requestLimit))
	dec.DisallowUnknownFields()
	reply := response{Error: "Invalid request"}
	if dec.Decode(&r) == nil && r.valid() && ctx.Err() == nil {
		s.mu.Lock()
		delegation := s.delegation
		s.mu.Unlock()
		if directCommand(r.Args[0]) {
			directCtx, stopDirect := context.WithTimeout(parent, taskLifetime)
			defer stopDirect()
			_ = c.SetReadDeadline(time.Time{})
			go cancelOnDisconnect(dec, stopDirect)
			reply = s.runDirect(directCtx, r)
		} else if r.Args[0] == "devices" || r.Args[0] == "activity" {
			reply = s.dispatch(ctx, r)
		} else if delegation == nil {
			reply = response{Error: "Enable Agent Swarm in ReignHub Settings → Agent Swarm."}
		} else if r.Args[0] == "wait" || r.Args[0] == "fetch" {
			// Cancellation wakes wait itself. Keep the socket open for its
			// final, bounded reply when the controller shuts down.
			stop()
			select {
			case s.waiters <- struct{}{}:
				<-slots
				slots = s.waiters
				_ = c.SetReadDeadline(time.Time{})
				waitCtx, stopWait := context.WithCancel(delegation)
				defer stopWait()
				go cancelOnDisconnect(dec, stopWait)
				if r.Args[0] == "fetch" {
					reply = s.fetch(waitCtx, r.Args[1], r.Args[2])
				} else if r.Args[1] == "--any" {
					reply = s.waitAny(waitCtx, r.Args[2:])
				} else {
					reply = s.wait(waitCtx, r.Args[1])
				}
				if delegation.Err() != nil && reply.Error != "" {
					if r.Args[0] == "wait" && r.Args[1] == "--any" {
						reply = waitAnyReadError(r.Args[2:], "Agent Swarm stopped while waiting. After restarting ReignHub, resume waiting with the original task IDs. Do not resubmit.")
					} else {
						reply = taskReadError(r.Args[1], "Agent Swarm stopped while waiting. After restarting ReignHub, use agent wait TASK with the original task ID. Do not resubmit.")
					}
				}
			default:
				reply = response{Error: "Too many waiting clients."}
			}
		} else {
			stopRequest := context.AfterFunc(delegation, cancel)
			defer stopRequest()
			reply = s.dispatch(ctx, r)
		}
	}
	data, err := json.Marshal(reply)
	if err != nil || len(data) >= responseLimit {
		data = []byte(`{"error":"Result too large. Inspect ReignHub."}`)
	}
	_ = c.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, _ = c.Write(append(data, '\n'))
}

// Each connection carries one request. The encoder's trailing newline can
// arrive separately. Let the bounded decoder consume whitespace until EOF,
// a read error or an unexpected second request.
func cancelOnDisconnect(dec *json.Decoder, cancel context.CancelFunc) {
	defer cancel()
	_, _ = dec.Token()
}
