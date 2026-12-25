package agentcli

import (
	"context"
	"time"
)

func waitAnyReadError(ids []string, message string) response {
	return response{Result: map[string][]string{"tasks": ids}, Error: message}
}

// A whole set uses one listener slot and one subscription to task changes.
// Only terminal and approval candidates need fresh transcript verification.
// Bound those reads and let a verified sibling win over a failed read.
func (s *Server) waitAny(ctx context.Context, ids []string) response {
	const parallel = 4
	type candidate struct {
		id, state string
		reply     response
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	replies := make(chan candidate, parallel)
	inflight := map[string]bool{}
	checked := map[string]<-chan struct{}{}
	var failure response
	var earliest time.Time
	var first string
	var expires *time.Timer

	for {
		if ctx.Err() != nil {
			return waitAnyReadError(ids, "Wait cancelled.")
		}
		s.mu.Lock()
		changed := s.changed
		var ready []candidate
		for _, id := range ids {
			t, ok := s.tasks[id]
			if !ok || !time.Now().Before(t.expiry) {
				s.mu.Unlock()
				return taskReadError(id, "Unknown or expired task")
			}
			if earliest.IsZero() || t.expiry.Before(earliest) {
				earliest, first = t.expiry, id
			}
			if active(t.state) && t.state != "needsApproval" || inflight[id] {
				continue
			}
			// A nil revision marks a failed read. Unrelated notifications
			// must not retry it ahead of other ready candidates.
			if revision, seen := checked[id]; seen && (revision == nil || revision == changed) {
				continue
			}
			if len(inflight)+len(ready) < parallel {
				ready = append(ready, candidate{id: id, state: t.state})
			}
		}
		s.mu.Unlock()

		// A queued child can expire before it has a session monitor.
		if expires == nil {
			expires = time.NewTimer(time.Until(earliest))
			defer expires.Stop()
		}
		for _, item := range ready {
			inflight[item.id], checked[item.id] = true, changed
			go func() {
				read, stop := context.WithTimeout(ctx, timeout)
				defer stop()
				item.reply = s.inspect(read, item.id, false)
				replies <- item
			}()
		}
		if len(inflight) == 0 && failure.Error != "" {
			return failure
		}
		select {
		case <-ctx.Done():
			return waitAnyReadError(ids, "Wait cancelled.")
		case <-expires.C:
			return taskReadError(first, "Unknown or expired task")
		case <-changed:
		case item := <-replies:
			delete(inflight, item.id)
			reply := item.reply
			r, ok := reply.Result.(taskResult)
			if reply.Error != "" || !ok {
				checked[item.id] = nil
				failure = reply
				if !ok {
					failure = taskReadError(item.id, reply.Error)
				}
				continue
			}
			if !active(r.State) || r.State == "needsApproval" {
				return reply
			}
			// Approval may have been resolved, or inspect may have recovered
			// a stale takeover state. A terminal task without a live monitor
			// cannot produce a future wake-up.
			if !active(item.state) {
				s.mu.Lock()
				current, present := s.tasks[item.id]
				s.mu.Unlock()
				if !present || current.state == item.state {
					checked[item.id] = nil
					failure = taskReadError(item.id, "Cannot confirm the final task state. Check the original task in ReignHub. Do not resubmit.")
				}
			}
		}
	}
}
