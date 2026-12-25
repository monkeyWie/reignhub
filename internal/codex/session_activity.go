package codex

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/monkeyWie/reignhub/internal/codexipc"
	"github.com/monkeyWie/reignhub/internal/provider"
)

// ScheduledSessionReady handles the Codex states left by a failed or unloaded
// thread. The scheduler has already checked the last turn and queue. A private
// reader can see notLoaded even while another writer is running the thread.
func (p *Provider) ScheduledSessionReady(ctx context.Context, history provider.Transcript) bool {
	s := history.Session
	if s.Status != "notLoaded" && s.Status != "systemError" {
		return false
	}
	b := p.appBridge()
	if b == nil || !safeThreadID(s.ID) || ctx.Err() != nil || history.Queue == nil || len(history.Turns) == 0 {
		return false
	}
	observed := history.Turns[len(history.Turns)-1]
	if observed.ID == "" {
		return false
	}
	p.mu.Lock()
	for _, request := range p.pending {
		if request.approval.SessionID == s.ID {
			p.mu.Unlock()
			return false
		}
	}
	p.mu.Unlock()
	locked, err := codexipc.WriterLocked(filepath.Join(b.home, "thread-writer-locks", s.ID+".lock"))
	if err != nil || ctx.Err() != nil {
		return false
	}
	if !locked {
		return true
	}
	if s.Status != "systemError" {
		return false
	}
	if b.owns(s.ID) {
		return true
	}
	// A held external writer must confirm the same terminal turn over IPC.
	b.mu.Lock()
	f := b.followed[s.ID]
	if b.conn == nil || !b.conn.Alive() || f == nil || f.owner == "" || f.err != nil || f.refreshErr != nil || f.refresh != nil || f.refreshGeneration != f.refreshedGeneration {
		b.mu.Unlock()
		return false
	}
	raw := f.state
	b.mu.Unlock()
	state := decodeObject(raw)
	if stringValue(state["id"]) != s.ID || stringValue(object(state["threadRuntimeStatus"])["type"]) != "systemError" || len(array(state["requests"])) != 0 {
		return false
	}
	turns, _, err := stateTurns(state)
	if err != nil || len(turns) == 0 {
		return false
	}
	last := turns[len(turns)-1]
	return stringValue(last["id"]) == observed.ID && stringValue(last["status"]) == observed.Status
}

// The private reader's notLoaded status is not the App owner's runtime status.
// Probe only OS-locked threads, follow their existing owner without resuming,
// and return metadata to the controller. No history RPC is issued for the list.
func (p *Provider) enrichSessionActivity(ctx context.Context, sessions []provider.Session) {
	b := p.appBridge()
	if b == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i := range sessions {
		ss := &sessions[i]
		// Each directory page reports the current check, independently of earlier reads.
		ss.WriteAccess = provider.WriteUnconfirmed
		if ss.ID == "" || filepath.Base(ss.ID) != ss.ID || ss.ID == "." || ss.ID == ".." {
			continue
		}
		if b.owns(ss.ID) || ss.Status != "notLoaded" && p.loadedRuntimeClient(ss.ID) != nil {
			ss.WriteAccess = provider.WriteAllowed
			continue // The private backend owns this thread and its list status.
		}
		locked, err := codexipc.WriterLocked(filepath.Join(b.home, "thread-writer-locks", ss.ID+".lock"))
		if err != nil {
			ss.Status = "unknown"
			continue
		}
		if !locked {
			b.clearOwnerUnreachable(ss.ID)
			ss.WriteAccess = provider.WriteAllowed
			// Owners may release their writer immediately after publishing the
			// final state. Preserve that terminal observation before unsubscribing.
			if raw := b.activityState(ss.ID); len(raw) > 0 {
				last := *ss
				last.Status = "unknown"
				applyIPCActivity(&last, raw)
				if last.Status == "completed" || last.Status == "failed" || last.Status == "interrupted" || last.Status == "idle" {
					*ss = last
				}
			}
			b.releaseDirectoryFollower(ctx, ss.ID)
			continue
		}
		ss.Status = "unknown" // A failed owner read cannot assert idle/completion.
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			raw := b.activityState(ss.ID)
			if len(raw) == 0 {
				owner, err := b.followForRead(ctx, ss.ID, true)
				if err != nil || owner == "" {
					if errors.Is(err, errOwnerUnreachable) && b.ownerUnreachable(ss.ID) {
						ss.WriteAccess = provider.WriteReadOnly
					}
					return
				}
				raw, err = b.waitState(ctx, ss.ID, owner)
				if err != nil {
					return
				}
			}
			ss.WriteAccess = provider.WriteAllowed
			applyIPCActivity(ss, raw)
		}()
	}
	wg.Wait()
}

func (b *appIPC) activityState(id string) json.RawMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	if f := b.followed[id]; f != nil && f.owner != "" && f.err == nil {
		return f.state
	}
	return nil
}

func applyIPCActivity(ss *provider.Session, raw json.RawMessage) {
	state := decodeObject(raw)
	if stringValue(state["id"]) != ss.ID {
		return
	}
	turns, _, err := stateTurns(state)
	if err != nil {
		return
	}
	for _, turn := range turns {
		ss.RecencyAt = max(ss.RecencyAt, provider.ConversationRecency([]provider.Turn{normalizeTurn(rawJSON(turn))}))
	}
	runtime := object(state["threadRuntimeStatus"])
	status := stringValue(runtime["type"])
	ss.ActiveTurnID = ""
	if status == "active" {
		ss.Status = "running"
		if len(array(runtime["activeFlags"])) > 0 || len(array(state["requests"])) > 0 {
			ss.Status = "waiting"
		}
	} else if status == "systemError" {
		ss.Status = "failed"
	} else if len(turns) > 0 {
		last := turns[len(turns)-1]
		ss.Status = stringValue(last["status"])
		if ss.Status == "inProgress" {
			ss.Status = "running"
			if len(array(state["requests"])) > 0 {
				ss.Status = "waiting"
			}
		}
	} else if status == "idle" {
		ss.Status = "idle"
	}
	if provider.SessionBusy(*ss) && len(turns) > 0 {
		ss.ActiveTurnID = stringValue(turns[len(turns)-1]["id"])
	}
	if updated, ok := ipcTimestamp(state["updatedAt"]); ok && updated > ss.UpdatedAt {
		ss.UpdatedAt = updated
	}
}

func (b *appIPC) releaseDirectoryFollower(ctx context.Context, id string) {
	b.mu.Lock()
	f := b.followed[id]
	if f == nil || !f.directory {
		b.mu.Unlock()
		return
	}
	delete(b.followed, id)
	b.signal(f)
	owner := f.owner
	b.mu.Unlock()
	if owner != "" {
		_ = b.broadcast(ctx, "thread-stream-following-changed", map[string]any{"hostId": "local", "conversationId": id, "following": false}, []string{owner})
	}
}
