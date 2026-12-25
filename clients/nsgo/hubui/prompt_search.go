package hubui

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/pkg/persistence"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

const promptPageSize = 50

type promptGroup struct {
	cancel context.CancelFunc
	hits   []persistence.PromptHit
	failed bool
}

type promptSearchState struct {
	groups                map[persistence.Session]*promptGroup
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
	groups := prev.groups
	if limit <= promptPageSize {
		for _, g := range groups {
			if g.cancel != nil {
				g.cancel()
			}
		}
		groups = make(map[persistence.Session]*promptGroup)
	}
	s.promptSearch = promptSearchState{generation: generation, groups: groups}
	q := strings.TrimSpace(s.sessionSearch)
	dao := s.promptSearcher
	if q == "" || dao == nil {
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
	if limit > promptPageSize {
		s.promptSearch.hits = prev.hits
	}
	go func() {
		defer cancel()
		select {
		case <-ctx.Done():
			return
		case <-time.After(160 * time.Millisecond):
		}
		hits, err := dao.SearchPrompts(ctx, persistence.PromptQuery{Sessions: sessions, Text: q, Limit: limit + 1, Group: true})
		if ctx.Err() != nil {
			return
		}
		s.cx.Post(func() {
			if generation != s.promptSearch.generation || s.ctx.Err() != nil {
				return
			}
			p := &s.promptSearch
			p.loading, p.failed = false, err != nil
			if err == nil {
				p.hits = hits[:min(limit, len(hits))]
				p.more = len(hits) > limit
			}
			s.promptRowsChanged()
		})
	}()
}

func (s *State) promptRowsChanged() {
	s.catalogueVersion++
	s.changed()
}

func (s *State) togglePromptGroup(h *persistence.PromptHit) {
	if h == nil || h.Matches < 2 || s.promptSearcher == nil {
		return
	}
	k := h.Session
	if s.promptSearch.groups == nil {
		s.promptSearch.groups = make(map[persistence.Session]*promptGroup)
	}
	groups := s.promptSearch.groups
	if g := groups[k]; g != nil && !g.failed {
		if g.cancel != nil {
			g.cancel()
		}
		delete(groups, k)
		s.promptRowsChanged()
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	g := &promptGroup{cancel: cancel}
	groups[k] = g
	s.promptRowsChanged()
	q := persistence.PromptQuery{Sessions: []persistence.Session{k}, Text: s.sessionSearch, Limit: h.Matches}
	dao := s.promptSearcher
	go func() {
		defer cancel()
		hits, err := dao.SearchPrompts(ctx, q)
		if ctx.Err() != nil {
			return
		}
		s.cx.Post(func() {
			if s.ctx.Err() != nil || s.promptSearch.groups[k] != g {
				return
			}
			g.cancel = nil
			g.failed = err != nil
			g.hits = hits
			s.promptRowsChanged()
		})
	}()
}

func (s *State) choosePrompt(row directoryRow) {
	if row.Session == nil || row.Prompt == nil {
		return
	}
	s.selectSession(row.Session)
	s.promptTarget = row.Prompt
	s.changed()
}

func (s *State) appendPromptRows(r *sidebarRows) {
	p := s.promptSearch
	if strings.TrimSpace(s.sessionSearch) == "" || len(p.hits) == 0 && !p.loading && !p.failed {
		return
	}
	l := s.messages()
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
			matches := p.hits[i : i+1]
			if g := p.groups[h.Session]; g != nil && len(g.hits) > 0 {
				matches = g.hits
			}
			for j := range matches {
				row := sessionDirectoryRow("prompt", ss, 0)
				row.Prompt = &matches[j]
				row.ID += ":" + row.Prompt.Landmark.ID
				if j > 0 {
					row.Kind = "prompt-detail"
				}
				row.Count = len(matches) - j
				r.browse = append(r.browse, row)
			}
		}
	}
	switch {
	case p.loading:
	// The search field owns the spinner. Do not add a placeholder row.
	case p.failed:
		add("failed", l.PromptSearchFailed())
	case !p.loading && p.more:
		add("more", l.PromptMore())
	}
	if p.loading || len(r.browse) > 0 {
		r.emptyID, r.emptyMessage = "", ""
	}
}

func (s *State) promptStatusRow(cx *core.Scope, item func() directoryRow, brake *listTouchBrake) core.Node {
	data := core.Untracked(cx, item)
	title := func() string { return item().Title }
	v := core.View{TestID: data.ID, Style: core.Style{Padding: core.Symmetric(10, 16)}, Children: []core.Node{dynamicText(cx, title, 12, true)}}
	if data.Kind == "more" || data.Kind == "failed" {
		icon := lucide.ChevronsDown
		if data.Kind == "failed" {
			icon = lucide.RotateCw
		}
		v.Children = []core.Node{glyph(cx, icon, 15)}
		v.Style.AlignItems = core.AlignCenter
		v.Style.JustifyContent = core.JustifyCenter
		v.Style.MinHeight = core.Pt(choose(ui.Touch(cx), core.Points(44), 32))
		v.Tooltip = tooltipCard(cx, dynamicText(cx, title, 12, false))
		v.Role = core.RoleButton
		v.LabelFunc = title
		v.StyleFunc = func() core.Style { return pressStyle(cx) }
		v.OnPress = func(core.PressEvent) {
			brake.action(func() {
				s.searchPrompts(len(s.promptSearch.hits) + promptPageSize)
				s.catalogueVersion++
				s.changed()
			})()
		}
	}
	return v
}

// Keep the original casing even when lowercasing a character changes its
// UTF-8 length. The excerpt is already bounded by the search index.
func (s *State) promptPreview(cx *core.Scope, id string, item func() directoryRow, hover func(bool)) core.Node {
	over := core.NewSignal(cx, false)
	preview := label(cx, "", 12, true)
	preview.TestID = "excerpt-" + id
	preview.Style.Margin.Right = sessionRowContentInset
	preview.MaxLines = 2
	preview.StyleFunc = func() core.Style {
		c := palette(cx)
		return core.Style{Color: choose(over.Get(), c.foreground, c.mutedText)}
	}
	preview.SpansFunc = func() []core.Span {
		h := item().Prompt
		if h == nil {
			return nil
		}
		q := strings.ToLower(persistence.PromptText(s.sessionSearch))
		before, _, found := strings.Cut(strings.ToLower(h.Preview), q)
		if !found || q == "" {
			return []core.Span{{Content: h.Preview}}
		}
		start := utf8.RuneCountInString(before)
		end := start + utf8.RuneCountInString(q)
		text := []rune(h.Preview)
		return []core.Span{
			{Content: string(text[:start])},
			{Content: string(text[start:end]), Style: core.Style{Color: palette(cx).foreground, FontWeight: core.FontWeightSemibold}},
			{Content: string(text[end:])},
		}
	}
	set := func(on bool) {
		over.Set(on)
		if hover != nil {
			hover(on)
		}
	}
	return core.View{TestID: "match-" + id, OnMouseEnter: func(core.MouseEvent) { set(true) }, OnMouseLeave: func(core.MouseEvent) { set(false) }, Style: core.Style{MinWidth: core.Pt(0), JustifyContent: core.JustifyCenter}, Children: []core.Node{preview}}
}

func (s *State) promptDisclosure(cx *core.Scope, id string, item func() directoryRow, brake *listTouchBrake) core.Node {
	group := func() *promptGroup {
		s.read()
		if h := item().Prompt; h != nil {
			return s.promptSearch.groups[h.Session]
		}
		return nil
	}
	count := func() string {
		if h := item().Prompt; h != nil {
			return strconv.Itoa(h.Matches)
		}
		return ""
	}
	text := dynamicText(cx, count, 12, true)
	expanded := func() bool { g := group(); return g != nil && !g.failed }
	return core.View{TestID: "matches-" + id, Role: core.RoleButton, Expanded: expanded, LabelFunc: func() string {
		l := locales.For(cx)
		if g := group(); g != nil {
			if g.failed {
				return l.PromptSearchFailed() + " · " + l.NetworkRetry()
			}
			if g.cancel != nil {
				return l.PromptSearching()
			}
			return l.PromptCollapse() + " · " + count()
		}
		return l.PromptExpand() + " · " + count()
	}, OnPress: func(core.PressEvent) { brake.action(func() { s.togglePromptGroup(item().Prompt) })() }, Style: core.Style{Position: core.Absolute, Top: core.Pt(-5), Right: core.Pt(sessionAgentInset(cx)), Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter, JustifyContent: core.JustifyEnd, MinWidth: core.Pt(44), Height: core.Pt(44), CornerRadius: 7},
		StyleFunc: func() core.Style { st := pressStyle(cx); st.Hover = nil; return st },
		Children: []core.Node{text, core.Show{When: func() bool { g := group(); return g != nil && g.cancel != nil }, Then: func(cx *core.Scope) core.Node {
			return actionSpinner(cx, "matches-loading-"+id, locales.For(cx).PromptSearching(), false, 13)
		}, Else: func(cx *core.Scope) core.Node {
			return sidebarDisclosure(cx, "matches-disclosure-"+id, expanded, func() bool { g := group(); return g != nil && g.failed })
		}}}}
}
