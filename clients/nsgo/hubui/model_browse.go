package hubui

import (
	"context"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

// A picker owns these choices until it closes. Discovery must never overwrite
// the source session's model, even if several Agents are browsed in succession.
type modelBrowse struct {
	source, agent, model, effort string
	workspace                    string
	models                       []Object
	loading                      bool
	err                          string
}

func (b *modelBrowse) effortControl() Object {
	for _, m := range b.models {
		if str(m, "id") == b.model {
			return object(m["effort"])
		}
	}
	return nil
}

func (s *State) browseModels(cx *core.Scope, view *core.Signal[*modelBrowse], agent string) context.CancelFunc {
	if agent == s.sessionAgent(s.selected) {
		view.Set(nil)
		return func() {}
	}
	previous := view.GetUntracked()
	pending := &modelBrowse{source: s.key(), agent: agent, loading: true}
	if previous != nil && previous.source == pending.source && previous.agent == agent {
		pending.models, pending.model, pending.effort = previous.models, previous.model, previous.effort
	}
	view.Set(pending)
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	target, path := s.target, s.messageCWD()
	go func() {
		v, err := rpc(ctx, s.api, target, agent, "", "models", Object{"fresh": true, "options": Object{"cwd": path}})
		cx.Post(func() {
			defer cancel()
			if ctx.Err() == context.Canceled || view.GetUntracked() != pending || s.key() != pending.source {
				return
			}
			next := *pending
			next.setCatalogue(v, err)
			for _, m := range next.models {
				if str(m, "id") == pending.model {
					next.model = pending.model
					break
				}
			}
			view.Set(&next)
		})
	}()
	return cancel
}

func (s *State) refreshSessionModels() {
	if s.selected == nil || !s.connected() || s.actionPending("refresh-models") {
		return
	}
	s.modelRequest++
	request, key, target, agent, id := s.modelRequest, s.key(), s.target, str(s.selected, "providerId"), str(s.selected, "id")
	s.runScopedAction(s.ctx, "refresh-models", true, func(ctx context.Context) (any, error) {
		ctx, stop := context.WithTimeout(ctx, 12*time.Second)
		defer stop()
		return rpc(ctx, s.api, target, agent, id, "models", Object{"fresh": true})
	}, func(v any) { s.models = objects(v); s.composerControlsRevision++; s.changed() }, func() bool { return request == s.modelRequest && s.key() == key })
}

func (b *modelBrowse) setCatalogue(value any, err error) {
	b.loading = false
	if err != nil {
		b.err = err.Error()
		return
	}
	b.models = objects(value)
	for _, m := range b.models {
		if flag(m, "default") {
			b.model = str(m, "id")
			break
		}
	}
}

func (s *State) setDraftBrowseChoice(d *projectDraft, pick *modelBrowse) {
	d.Model, d.Effort = pick.model, pick.effort
	s.model, s.models = pick.model, pick.models
	s.updateProjectEffort(d)
	s.saveProjectDrafts()
	s.changed()
}
