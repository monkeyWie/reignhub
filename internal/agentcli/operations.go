package agentcli

import (
	"cmp"
	"context"
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/terminal"
)

const progressInterval = 400 * time.Millisecond

// Operation is local controller metadata for one exec, push or pull.
type Operation struct {
	ID            string `json:"id"`
	Kind          string `json:"kind"`
	Target        string `json:"target"`
	DeviceName    string `json:"deviceName,omitempty"`
	Platform      string `json:"platform,omitempty"`
	ParentAgent   string `json:"parentAgent"`
	ParentSession string `json:"parentSession"`
	ParentTurn    string `json:"parentTurn"`
	Name          string `json:"name"`
	Path          string `json:"path,omitempty"`
	Size          int64  `json:"size,omitempty"`
	Done          int64  `json:"done,omitempty"`
	SHA256        string `json:"sha256,omitempty"`
	ExitCode      *int   `json:"exitCode,omitempty"`
	Truncated     bool   `json:"truncated,omitempty"`
	State         string `json:"state"`
	Failure       string `json:"failure,omitempty"`
	Order         uint64 `json:"order"`
	Created       int64  `json:"created"`
	Finished      int64  `json:"finished,omitempty"`
}

type operation struct {
	Operation
	resolved chan struct{}
	signaled time.Time
}

// directError separates the conversation status from the Agent's message.
type directError struct{ failure, message string }

func (e *directError) Error() string { return e.message }

type transferResult struct {
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Path      string `json:"path"`
	localPath string
}

func fileName(p string) string {
	return path.Base(strings.ReplaceAll(p, "\\", "/"))
}

// Only the executable name belongs in activity. Arguments can include
// credentials, inline scripts or file contents.
func commandSummary(executable string) string {
	name := []rune(strings.Join(strings.Fields(fileName(executable)), " "))
	return string(name[:min(len(name), 60)])
}

// Verify the parent concurrently. Unattributed commands do not evict cards.
func (s *Server) beginOperation(ctx context.Context, r request, cmd terminal.Command) *operation {
	op := &operation{resolved: make(chan struct{}), Operation: Operation{ID: device.Random(), Kind: r.Args[0], Target: r.Args[1], State: "running", Created: time.Now().UnixMilli()}}
	s.mu.Lock()
	s.operationOrder++
	op.Order = s.operationOrder
	s.mu.Unlock()
	if op.Kind == "exec" {
		op.Name = commandSummary(cmd.Argv[0])
	} else {
		op.Name = fileName(r.Args[3])
	}
	go func() {
		defer close(op.resolved)
		p, _ := s.parent(ctx, r)
		if p.session == "" || ctx.Err() != nil {
			return
		}
		s.mu.Lock()

		s.operations[op.ID] = op
		op.ParentAgent, op.ParentSession, op.ParentTurn = p.agent, p.session, p.turn
		op.signaled = time.Now()
		snapshot := op.Operation
		s.signalLocked()
		s.mu.Unlock()
		s.saveOperation(snapshot)
	}()
	return op
}

func (s *Server) progress(op *operation, done, size int64) {
	if op == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	op.Done, op.Size = done, size
	if op.ParentSession != "" && (done == 0 || time.Since(op.signaled) >= progressInterval) {
		op.signaled = time.Now()
		s.signalLocked()
	}
}

// finishOperation waits for the parent check before the reply reaches the
// Agent: its command must still be active for the check to succeed.
func (s *Server) finishOperation(op *operation, result any, err error, cancelled bool) {
	finished := time.Now().UnixMilli()
	// parent bounds its read to four seconds and inherits caller cancellation.
	<-op.resolved
	s.mu.Lock()
	o := &op.Operation
	if o.ParentSession == "" {
		s.mu.Unlock()
		return
	}
	o.Finished = finished
	var de *directError
	switch {
	case err == nil:
		o.State = "completed"
		switch v := result.(type) {
		case terminal.CommandResult:
			code := v.ExitCode
			o.ExitCode, o.Truncated = &code, v.Truncated
			if code != 0 {
				o.State = "failed"
			}
		case transferResult:
			o.Size, o.Done, o.SHA256, o.Path = v.Size, v.Size, v.SHA256, v.localPath
		}
	case errors.As(err, &de) && de.failure == "unconfirmed":
		o.State = "unconfirmed"
	case cancelled:
		o.State = "cancelled"
	case errors.As(err, &de):
		o.State, o.Failure = "failed", de.failure
	case errors.Is(err, terminal.ErrFileChecksum):
		o.State, o.Failure = "failed", "checksum"
	case errors.Is(err, terminal.ErrFileDestination):
		o.State, o.Failure = "failed", "destination"
	default:
		o.State = "failed"
	}
	snapshot := *o
	s.mu.Unlock()
	s.saveOperation(snapshot)
	s.mu.Lock()
	delete(s.operations, op.ID)
	s.signalLocked()
	s.historyRevision = s.revision
	s.mu.Unlock()
}

func (s *Server) operationsLocked(local bool) []Operation {
	out := []Operation{}
	for _, op := range s.operations {
		o := op.Operation
		if !local {
			o.Path = ""
		}
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b Operation) int {
		return cmp.Or(cmp.Compare(a.Order, b.Order), cmp.Compare(a.ID, b.ID))
	})
	return out
}
