package hubui

import (
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (s *State) shortcutSettings(cx *core.Scope) core.Node {
	l := locales.For(cx)
	recording := core.NewSignal(cx, "")
	errorFor := core.NewSignal(cx, "")
	message := core.NewSignal(cx, "")
	stop := func() {
		recording.Set("")
		errorFor.Set("")
		message.Set("")
	}
	save := func(action shortcut, stroke string) {
		if err := s.saveShortcut(action, stroke); err != "" {
			errorFor.Set(action.id)
			message.Set(err)
			return
		}
		stop()
	}
	entry := func(action shortcut) core.Node {
		ref := &core.Ref{}
		active := func() bool { return recording.Get() == action.id }
		title := action.label(cx)
		value := func() string {
			if active() {
				return l.ShortcutRecording()
			}
			return cx.KeyLabel(s.shortcutKey(action))
		}
		chip := core.View{Ref: ref, TestID: "shortcut-" + action.id, Role: core.RoleButton,
			LabelFunc: func() string { return title + " · " + value() },
			Style:     core.Style{MinHeight: core.Pt(30), MinWidth: core.Pt(56), CornerRadius: 7, BorderWidth: 1, Padding: core.Symmetric(4, 10), JustifyContent: core.JustifyCenter, AlignItems: core.AlignCenter},
			StyleFunc: func() core.Style {
				c := palette(cx)
				st := pressStyle(cx)
				st.Background, st.BorderColor = c.muted, c.border
				if active() {
					st.Background, st.BorderColor = c.selected, c.accent
				}
				return st
			},
			OnPress: func(core.PressEvent) {
				if recording.GetUntracked() == action.id {
					stop()
					return
				}
				stop()
				recording.Set(action.id)
				ref.Focus()
			},
			OnBlur: func() {
				if recording.GetUntracked() == action.id {
					stop()
				}
			},
			OnKeyDown: func(e core.KeyEvent) bool {
				if recording.GetUntracked() != action.id {
					return false
				}
				switch e.Key {
				case "escape":
					stop()
					return true
				case "tab":
					stop()
					return false
				}
				if stroke := e.Shortcut(); stroke != "" && !e.Repeat {
					save(action, stroke)
				}
				return true
			},
			Children: []core.Node{dynamicText(cx, value, 13, false)},
		}
		name := label(cx, title, 14, false)
		name.Style = name.Style.Merge(fill)
		restore := core.Show{When: func() bool { return s.shortcuts.Get()[action.id] != "" && !active() }, Then: func(cx *core.Scope) core.Node {
			return contextualIconButton(cx, "shortcut-reset-"+action.id, l.ShortcutReset(), lucide.RotateCcw, func() { save(action, action.key) })
		}}
		line := row(name, restore, chip).(core.View)
		line.Style.MinHeight = core.Pt(40)
		return core.View{Children: []core.Node{line, core.Show{When: func() bool { return active() || errorFor.Get() == action.id }, Then: func(cx *core.Scope) core.Node {
			hint := dynamicText(cx, func() string {
				if errorFor.Get() == action.id {
					return message.Get()
				}
				return l.ShortcutCancel()
			}, 12, true)
			hint.Style.TextAlign = core.TextAlignRight
			hint.Role = core.RoleStatus
			hint.TestID = "shortcut-feedback"
			return hint
		}}}}
	}
	guide := dynamicText(cx, func() string {
		if errorFor.Get() == "" && message.Get() != "" {
			return message.Get()
		}
		return l.ShortcutGuide()
	}, 13, true)
	guide.Style = guide.Style.Merge(fill)
	header := row(guide, core.Show{When: func() bool { return len(s.shortcuts.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
		return button(cx, "shortcut-reset-all", l.ShortcutResetAll(), lucide.RotateCcw, "ghost", func() { save(shortcut{}, "") })
	}}).(core.View)
	header.Style.MinHeight = core.Pt(36)
	nodes := []core.Node{header}
	for _, g := range shortcutGroups {
		title := label(cx, g.title(cx), 12, true)
		title.Style.FontWeight = core.FontWeightMedium
		rule := core.View{Style: core.Style{Height: core.Pt(1), FlexGrow: 1}, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).border.Faded(.6)} }}
		children := []core.Node{row(title, rule)}
		for _, action := range g.items {
			children = append(children, entry(action))
		}
		nodes = append(nodes, core.View{Style: core.Style{Gap: 1}, Children: children})
	}
	return core.View{TestID: "shortcut-settings", Style: core.Style{Gap: 16}, Children: nodes}
}
