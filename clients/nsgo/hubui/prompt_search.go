package hubui

import (
	"context"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/pkg/persistence"
	"github.com/nsgo-dev/nsgo/core"
)

type promptSearchState struct {
	cancel                context.CancelFunc
	generation            uint64
	hits                  []persistence.PromptHit
	loading, failed, more bool
}

func promptSession(ss Object) persistence.Session {
	return persistence.Session{Env: str(ss, "deviceId"), Provider: str(ss, "providerId"), ID: str(ss, "id")}
}

func (s *State) searchPrompts(limit int) {
	prev := s.promptSearch
	if prev.cancel != nil {
		prev.cancel()
	}
	generation := prev.generation + 1
	s.promptSearch = promptSearchState{generation: generation}
	q := strings.TrimSpace(s.sessionSearch)
	dao, ok := s.api.(persistence.PromptSearcher)
	if q == "" || !ok {
		return
	}
	var sessions []persistence.Session
	for _, ss := range s.matchCatalogue(s.filters, "") {
		if k := promptSession(ss); k.Valid() {
			sessions = append(sessions, k)
		}
	}
	if len(sessions) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.promptSearch.cancel = cancel
	s.promptSearch.loading = true
	if limit > 50 {
		s.promptSearch.hits = prev.hits
	}
	go func() {
		defer cancel()
		select {
		case <-ctx.Done():
			return
		case <-time.After(160 * time.Millisecond):
		}
		hits, err := dao.SearchPrompts(ctx, sessions, q, limit+1)
		if ctx.Err() != nil {
			return
		}
		s.cx.Post(func() {
			if generation != s.promptSearch.generation || s.ctx.Err() != nil {
				return
			}
			s.promptSearch = promptSearchState{generation: generation, hits: hits[:min(limit, len(hits))], more: len(hits) > limit, failed: err != nil}
			s.catalogueVersion++
			s.changed()
		})
	}()
}

func (s *State) appendPromptRows(r *sidebarRows) {
	p := s.promptSearch
	if strings.TrimSpace(s.sessionSearch) == "" || len(p.hits) == 0 && !p.loading && !p.failed {
		return
	}
	l := locales.For(s.cx)
	add := func(kind, title string) {
		r.browse = append(r.browse, directoryRow{ID: "prompt:" + kind, Kind: kind, Section: "prompt", Title: title})
	}
	if len(p.hits) > 0 {
		available := map[persistence.Session]Object{}
		for _, ss := range s.matchCatalogue(s.filters, "") {
			available[promptSession(ss)] = ss
		}
		header := false
		for i := range p.hits {
			h := &p.hits[i]
			ss := available[h.Session]
			if ss == nil {
				continue
			}
			if !header {
				add("header", l.PromptMatches())
				header = true
			}
			r.browse = append(r.browse, directoryRow{ID: "prompt:" + sessionIdentity(ss) + ":" + h.Landmark.ID, Section: "prompt", Title: h.Preview, Session: ss, Prompt: h})
		}
	}
	switch {
	case p.loading:
		add("loading", l.PromptSearching())
	case p.failed:
		add("failed", l.PromptSearchFailed())
	case p.more:
		add("more", l.PromptMore())
	}
	if len(r.browse) > 0 {
		r.emptyID, r.emptyMessage = "", ""
	}
}

func (s *State) promptRow(cx *core.Scope, item func() directoryRow, brake *listTouchBrake) core.Node {
	data := core.Untracked(cx, item)
	title := func() string { return item().Title }
	if data.Kind != "" {
		v := core.View{TestID: data.ID, Style: core.Style{Padding: core.Symmetric(10, 16)}, Children: []core.Node{dynamicText(cx, title, 12, true)}}
		if data.Kind == "more" || data.Kind == "failed" {
			v.Role = core.RoleButton
			v.LabelFunc = title
			v.StyleFunc = func() core.Style { return pressStyle(cx) }
			v.OnPress = func(core.PressEvent) {
				brake.action(func() {
					s.searchPrompts(len(s.promptSearch.hits) + 50)
					s.catalogueVersion++
					s.changed()
				})()
			}
		}
		return v
	}
	contextLine := func() string {
		ss := item().Session
		return s.environmentName(str(ss, "deviceId")) + " · " + str(ss, "title")
	}
	body := dynamicText(cx, title, 13, false)
	body.MaxLines = 2
	return core.View{TestID: data.ID, Role: core.RoleButton, LabelFunc: func() string { return contextLine() + " · " + title() },
		Style:     core.Style{Gap: 4, CornerRadius: 8, Margin: core.Symmetric(0, sessionRowInset), Padding: core.Symmetric(9, sessionRowContentInset)},
		StyleFunc: func() core.Style { return pressStyle(cx) },
		OnPress: func(core.PressEvent) {
			brake.action(func() {
				row := item()
				if row.Prompt == nil {
					return
				}
				s.selectSession(row.Session)
				s.promptTarget = row.Prompt
				s.changed()
			})()
		},
		Children: []core.Node{singleLine(cx, contextLine, 11, true), body}}
}
