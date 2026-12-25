package codex

import (
	"context"
	"errors"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

var _ provider.InputQueue = (*Provider)(nil)

// Staging belongs to the App. The durable queue is shared across app-server
// processes. Never replace a desktop staging snapshot or acquire its writer.
func (p *Provider) queueClient(id string) (*rpc.Client, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !safeThreadID(id) || p.client == nil || !p.client.Alive() {
		return nil, provider.ErrUnavailable
	}
	return p.client, nil
}

func (p *Provider) Enqueue(ctx context.Context, id, turn, text string, attachments []string) error {
	if turn == "" {
		return provider.ErrTurnChanged
	}
	input, err := p.attachmentInput(id, text, attachments)
	if err != nil {
		return err
	}
	params := serverInputParams(id, submissionInput(ctx, input))
	c, err := p.queueClient(id)
	if err != nil {
		return err
	}
	// A second app-server can see an interrupted rollout for a live desktop
	// turn. Validate against the actual owner's current stream in that case.
	if err = p.checkQueueTurn(ctx, c, id, turn); err != nil {
		return err
	}
	var out struct {
		QueuedSubmission struct{ ID, ClientUserMessageID string }
	}
	defer p.queueSnapshot(id, true)
	if err = p.threadWrite(ctx, c, "thread/queue/add", params, &out); err != nil {
		return err
	}
	if out.QueuedSubmission.ID == "" || out.QueuedSubmission.ClientUserMessageID != params["clientUserMessageId"] {
		return &serverWriteOutcome{errors.New("invalid Codex queue acknowledgement")}
	}
	return nil
}

func (p *Provider) checkQueueTurn(ctx context.Context, c *rpc.Client, id, turn string) error {
	if b := p.appBridge(); b != nil {
		b.mu.Lock()
		f := b.followed[id]
		owner := ""
		if f != nil {
			owner = f.owner
		}
		b.mu.Unlock()
		if owner != "" {
			raw, err := b.waitState(ctx, id, owner)
			if err != nil {
				return err
			}
			turns, _, err := stateTurns(decodeObject(raw))
			if err != nil {
				return err
			}
			if len(turns) == 0 || turns[len(turns)-1]["id"] != turn || turns[len(turns)-1]["status"] != "inProgress" {
				return provider.ErrTurnChanged
			}
			return nil
		}
	}
	var out struct{ Data []struct{ ID, Status string } }
	if err := c.Call(ctx, "thread/turns/list", map[string]any{"threadId": id, "limit": 1, "sortDirection": "desc", "itemsView": "notLoaded"}, &out); err != nil {
		return err
	}
	if len(out.Data) != 1 || out.Data[0].ID != turn || out.Data[0].Status != "inProgress" {
		return provider.ErrTurnChanged
	}
	return nil
}

func (p *Provider) RemoveQueued(ctx context.Context, id, message string) error {
	c, err := p.queueClient(id)
	if err != nil {
		return err
	}
	if message == "" {
		return provider.ErrTurnChanged
	}
	var out struct{ Deleted bool }
	defer p.queueSnapshot(id, true)
	if err = p.threadWrite(ctx, c, "thread/queue/delete", map[string]string{"threadId": id, "queuedSubmissionId": message}, &out); err != nil {
		return err
	}
	if !out.Deleted {
		return provider.ErrTurnChanged
	}
	return nil
}

func (p *Provider) ResumeQueue(ctx context.Context, id, head string) error {
	if head == "" || !safeThreadID(id) {
		return provider.ErrTurnChanged
	}
	c, owner, err := p.writeRoute(ctx, id)
	if err != nil {
		return err
	}
	if owner != "" || c == nil {
		return provider.ErrUnavailable
	}
	q := p.readServerQueue(ctx, id).queue
	if q.State != "ready" || len(q.Messages) == 0 || q.Messages[0].ID != head {
		return provider.ErrTurnChanged
	}
	var state struct{ Thread thread }
	if err = c.Call(ctx, "thread/read", map[string]string{"threadId": id}, &state); err != nil {
		return err
	}
	if state.Thread.ID != id || state.Thread.Status.Type != "idle" {
		return provider.ErrTurnChanged
	}
	defer p.queueSnapshot(id, true)
	return p.threadWrite(ctx, c, "thread/queue/start", map[string]string{"threadId": id, "queuedSubmissionId": head}, nil)
}
