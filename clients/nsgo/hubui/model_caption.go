package hubui

import (
	"encoding/json"
	"reflect"

	"github.com/monkeyWie/reignhub/internal/provider"
)

// Presentation only. Cached choices must never enable a control or affect a send.
type modelCaption struct {
	ID, Name, Effort, EffortLevel, EffortLabel string
}

func (s *State) modelCaptionKey() string {
	return permissionCacheKey(s.target, str(s.selected, "providerId"), str(s.selected, "id")) + "/caption"
}

func (s *State) restoreModelCaption() {
	s.lastCaption = modelCaption{}
	if s.projectDraft(s.selected) != nil {
		return
	}
	if raw, ok := s.cx.Storage().GetItem(s.modelCaptionKey()); ok {
		var c modelCaption
		if json.Unmarshal([]byte(raw), &c) == nil {
			s.lastCaption = c
		}
	}
}

// Model discovery and session settings can arrive in either order. Only the
// settings response can confirm that a previously reported effort has gone.
func (s *State) rememberModelCaption(settings bool) {
	if s.selected == nil || s.projectDraft(s.selected) != nil {
		return
	}
	next := s.lastCaption
	if next.ID != s.model && s.model != "" {
		next = modelCaption{ID: s.model}
	}
	if s.sessionModelsReady || s.composerControlsModel == s.model && s.composerControl("model") != nil {
		for _, option := range s.modelOptions() {
			if option.id == s.model && !option.unavailable {
				next.Name = option.name
				break
			}
		}
	}
	if settings && s.composerControlsModel == s.model {
		next.Effort, next.EffortLevel, next.EffortLabel = "", "", ""
		control := s.modelEffortControl()
		for _, choice := range objects(control["choices"]) {
			if id := str(choice, "id"); id != "" && id == str(control, "selected") {
				label := str(choice, "label")
				level := str(choice, "effortLevel")
				if level == "" {
					level = string(provider.NormalizeEffortLevel(id, label))
				}
				next.Effort, next.EffortLevel, next.EffortLabel = id, level, label
				break
			}
		}
	}
	if next == s.lastCaption {
		return
	}
	s.lastCaption = next
	if raw, err := json.Marshal(next); err == nil {
		_ = s.cx.Storage().SetItem(s.modelCaptionKey(), string(raw))
	}
}

func (s *State) applySessionModels(models []Object) bool {
	changed := !reflect.DeepEqual(s.models, models)
	if s.sessionModelsReady && !changed {
		return false
	}
	s.sessionModelsReady = true
	s.models = models
	previous := s.lastCaption
	s.rememberModelCaption(false)
	return changed || previous != s.lastCaption
}

func (s *State) clearComposerCache(target, agent, id string) {
	key := permissionCacheKey(target, agent, id)
	s.cx.Storage().RemoveItem(key)
	s.cx.Storage().RemoveItem(key + "/caption")
}
