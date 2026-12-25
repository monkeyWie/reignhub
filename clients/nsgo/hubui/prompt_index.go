package hubui

import (
	"context"
	"sync"
	"time"

	"github.com/monkeyWie/reignhub/pkg/persistence"
)

// Only the controller submits loaded rows. Coalesce repeated renders of a
// streaming turn and keep indexing off both the UI and snapshot writer.
type promptIndex struct {
	mu      sync.Mutex
	pending map[persistence.Session]map[string]bool
	wake    chan struct{}

	// The following fields belong to the UI thread.
	session persistence.Session
	window  map[string]string
}

func newPromptIndex(ctx context.Context, api API) *promptIndex {
	dao, ok := api.(persistence.PromptIndexer)
	if !ok {
		return nil
	}
	p := &promptIndex{wake: make(chan struct{}, 1)}
	go p.run(ctx, dao)
	return p
}

func (p *promptIndex) run(ctx context.Context, dao persistence.PromptIndexer) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.wake:
		}
		p.mu.Lock()
		pending := p.pending
		p.pending = nil
		p.mu.Unlock()
		for key, set := range pending {
			ids := make([]string, 0, len(set))
			for id := range set {
				ids = append(ids, id)
			}
			// A failed batch can be reconstructed by opening the same page again.
			for attempt := 0; attempt < 2; attempt++ {
				if ctx.Err() != nil {
					return
				}
				if err := dao.IndexPrompts(ctx, key, ids); err == nil || attempt > 0 {
					break
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(250 * time.Millisecond):
				}
			}
		}
	}
}

func (p *promptIndex) enqueue(key persistence.Session, ids []string) {
	if p == nil || !key.Valid() || len(ids) == 0 {
		return
	}
	p.mu.Lock()
	if p.pending == nil {
		p.pending = make(map[persistence.Session]map[string]bool)
	}
	if p.pending[key] == nil {
		p.pending[key] = map[string]bool{}
	}
	for _, id := range ids {
		p.pending[key][id] = true
	}
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (s *State) indexLoadedPrompts() {
	if s.snapshots == nil || s.snapshots.prompts == nil || s.selected == nil {
		return
	}
	p := s.snapshots.prompts
	key := persistence.Session{Env: s.target, Provider: str(s.selected, "providerId"), ID: str(s.selected, "id")}
	if !key.Valid() || key.Provider == projectDraftProvider {
		return
	}
	loaded := map[string]string{}
	var ids []string
	for _, row := range s.messageRows {
		if row.Role != "user" || row.Delivery != "" || row.Text == "" {
			continue
		}
		loaded[row.ID] = row.Text
		if p.session != key || p.window[row.ID] != row.Text {
			ids = append(ids, row.ID)
		}
	}
	p.session, p.window = key, loaded
	p.enqueue(key, ids)
}
