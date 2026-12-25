package agents

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/device"
	"github.com/monkeyWie/reignhub/internal/provider"
)

// Only the execution host keeps the scoped upload IDs. Queue previews never
// supply a path or an ID that can be used to fetch an attachment.
type queuedInput struct {
	provider.QueuedMessage
	PromptSpans provider.PromptSpans `json:"promptSpans,omitempty"`
	Files       []string             `json:"files,omitempty"`
}

// Called with p.mu held. Events must retain their own immutable snapshot.
func (s *session) inputQueue() *provider.MessageQueue {
	q := &provider.MessageQueue{State: "ready", Messages: make([]provider.QueuedMessage, len(s.pending))}
	for i, input := range s.pending {
		m := input.QueuedMessage
		m.Text = input.PromptSpans.PlainText(m.Text)
		switch {
		case s.paused:
			m.Status = "paused"
		case i == 0 && s.preparing:
			m.Status = "preparing"
		default:
			m.Status = "queued"
		}
		q.Messages[i] = m
	}
	return q
}

func (p *Provider) publishQueue(s *session) {
	p.log.Publish(provider.StreamEvent{SessionID: s.Session.ID, Kind: "queue", Queue: s.inputQueue()})
}

func (p *Provider) Enqueue(ctx context.Context, id, turn, text string, ids []string) error {
	if turn == "" || strings.TrimSpace(text) == "" && len(ids) == 0 {
		return provider.ErrTurnChanged
	}
	if len(ids) > 64 {
		return errors.New("待发送附件过多")
	}
	files, _, err := p.inputFiles(id, ids)
	if err != nil {
		return err
	}
	input := queuedInput{QueuedMessage: provider.QueuedMessage{ID: device.Random()[:16], Text: text}, Files: slices.Clone(ids), PromptSpans: provider.SelectedSpans(ctx)}
	for _, f := range files {
		input.Attachments = append(input.Attachments, provider.QueuedAttachment{Name: f.Name, Kind: f.Kind})
	}
	return p.editQueue(ctx, id, func(s *session) error {
		if !s.sending || s.turn != turn || s.paused {
			return provider.ErrTurnChanged
		}
		size := len(text)
		for _, q := range s.pending {
			size += len(q.Text)
		}
		if len(s.pending) >= 32 || size > 512<<10 {
			return errors.New("待发送消息过多，请稍后再试")
		}
		s.pending = append(s.pending, input)
		return nil
	})
}

func (p *Provider) RemoveQueued(ctx context.Context, id, message string) error {
	return p.editQueue(ctx, id, func(s *session) error {
		for i, q := range s.pending {
			if q.ID == message {
				s.pending = slices.Delete(slices.Clone(s.pending), i, i+1)
				if len(s.pending) == 0 {
					s.paused = false
				}
				return nil
			}
		}
		return provider.ErrTurnChanged
	})
}

// Queue edits use the same transaction boundary as history. Holding persistMu
// also prevents a just-completed turn from advancing an uncommitted input.
func (p *Provider) editQueue(ctx context.Context, id string, edit func(*session) error) error {
	p.persistMu.Lock()
	defer p.persistMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	s := p.sessions[id]
	if p.closed || !p.enabled || !p.caps.QueueInput || s == nil || p.removed[id] || s.removing {
		p.mu.Unlock()
		return provider.ErrUnavailable
	}
	if s.preparing {
		p.mu.Unlock()
		return provider.ErrTurnChanged
	}
	before, paused := s.pending, s.paused
	if err := edit(s); err != nil {
		p.mu.Unlock()
		return err
	}
	if s.Turns == nil {
		s.Turns = []provider.Turn{}
	}
	p.mu.Unlock()
	err := p.persistLocked(id)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		s.pending, s.paused = before, paused
		return err
	}
	p.publishQueue(s)
	return nil
}

func (p *Provider) ResumeQueue(ctx context.Context, id, head string) error {
	p.persistMu.Lock()
	defer p.persistMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sessions[id]
	if p.closed || !p.enabled || !p.caps.QueueInput || s == nil || p.removed[id] || s.removing {
		return provider.ErrUnavailable
	}
	if !s.paused || s.sending || len(s.pending) == 0 || s.pending[0].ID != head {
		return provider.ErrTurnChanged
	}
	p.prepareNext(s)
	return nil
}

func (p *Provider) advanceQueue(id, turn string, completed bool) {
	p.persistMu.Lock()
	defer p.persistMu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sessions[id]
	if s == nil || s.turn != turn || s.sending || len(s.pending) == 0 || s.preparing || s.paused {
		return
	}
	if !completed || p.closed || !p.enabled || p.removed[id] {
		s.paused = true
		p.publishQueue(s)
		return
	}
	p.prepareNext(s)
}

// Reserve just the head. Runtime checks and native startup run outside both
// locks, on the host lifetime, even when the controller has disconnected.
func (p *Provider) prepareNext(s *session) {
	s.paused, s.preparing = false, true
	p.publishQueue(s)
	id, input := s.Session.ID, s.pending[0]
	go func() {
		ctx, cancel := context.WithTimeout(p.life, 45*time.Second)
		defer cancel()
		ctx = provider.WithPromptSpans(ctx, input.PromptSpans)
		if err := p.sendAttachments(ctx, id, input.Text, "", input.Files, input.ID); err != nil {
			p.mu.Lock()
			defer p.mu.Unlock()
			if s.preparing && len(s.pending) > 0 && s.pending[0].ID == input.ID {
				s.preparing, s.paused = false, true
				p.lastError = err.Error()
				p.publishQueue(s)
			}
		}
	}()
}
