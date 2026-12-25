package hubui

import (
	"cmp"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func (s *State) compactConversationTitle(cx *core.Scope, actionsOpen func() bool) core.Node {
	l := locales.For(cx)
	title := func() string {
		s.read()
		return cmp.Or(str(s.selected, "title"), l.UnnamedSession())
	}
	device := func() string { s.read(); return s.environmentName(s.target) }
	agent := func() string { s.read(); return s.providerName(s.target, s.sessionAgent(s.selected)) }
	logo := func() *core.SVG { s.read(); return agentIcon(s.sessionAgent(s.selected)) }
	subtitle := singleLine(cx, func() string {
		s.read()
		dir := projectDirectory(s.selected)
		if dir.Path != "" || str(object(s.selected["project"]), "name") != "" {
			return dir.Title
		}
		return device()
	}, 12, true)
	subtitle.TestID = "conversation-subtitle"
	subtitle.Style.FlexGrow = 1
	icon := core.Icon{TestID: "conversation-agent-icon", SVGFunc: logo, Style: core.Style{Width: core.Pt(15), Height: core.Pt(15), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style { return core.Style{Color: palette(cx).foreground} }}
	heading := dynamicText(cx, title, 16, false)
	heading.Style.FontWeight = core.FontWeightSemibold
	heading.Selectable = core.SelectableOn
	detail := func(id string, svg func() *core.SVG, value func() string) core.Node {
		text := dynamicText(cx, value, 14, false)
		text.Selectable = core.SelectableOn
		return infoRowText(cx, id, svg, text, false)
	}
	model := func() string {
		s.read()
		id := cmp.Or(s.model, str(s.selected, "model"))
		if id != "" && id == s.lastCaption.ID && s.lastCaption.Name != "" {
			return s.lastCaption.Name
		}
		return (provider.Model{ID: id}).DisplayName()
	}
	path := func() string { s.read(); return cmp.Or(str(s.selected, "cwd"), str(s.selected, "projectDir")) }
	optional := func(id string, svg func() *core.SVG, value func() string) core.Node {
		return core.Show{When: func() bool { return value() != "" }, Then: func(cx *core.Scope) core.Node { return detail(id, svg, value) }}
	}
	open := core.NewSignal(cx, false)
	key := s.key()
	cx.Effect(func() {
		s.read()
		if next := s.key(); next != key || actionsOpen() {
			key = next
			open.Set(false)
		}
	})
	return base.Popover{
		TestID: "conversation-title-pill", Open: open.Get, Disabled: actionsOpen,
		OnOpenChange: func(next bool, _ base.Reason) { open.Set(next) },
		LabelFunc: func() string {
			return strings.Join([]string{l.SessionInformation(), title(), device(), agent()}, " · ")
		},
		Placement: core.PlaceBottom, Align: core.AlignCenter, Offset: 8, Margin: 12,
		Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Height: core.Pt(compactHeaderPillHeight), CornerRadius: 26, JustifyContent: core.JustifyCenter, Padding: core.Symmetric(5, 15)},
		StyleFunc: func() core.Style {
			if actionsOpen() {
				return core.Style{Opacity: core.Alpha(0)}
			}
			return floatingPillSurface(cx).Merge(pressStyle(cx))
		},
		Trigger:    core.View{Style: core.Style{MinWidth: core.Pt(0), Gap: 1}, Children: []core.Node{singleLine(cx, title, 14, false), row(subtitle, icon)}},
		PopupStyle: core.Style{CornerRadius: 20, Padding: core.All(18), BorderWidth: 1},
		PopupStyleFunc: func() core.Style {
			c := palette(cx)
			return core.Style{Width: core.Pt(min(348, cx.Env().Window().Width-24)), Background: c.elevated, Color: c.foreground, BorderColor: c.border, Shadows: []core.BoxShadow{{Offset: core.Point{Y: 6}, Blur: 24, Color: core.RGB(0).Faded(choose(cx.Dark(), float32(.3), .13))}}}
		},
		Children: []core.Node{core.Scroll{TestID: "conversation-info-panel", StyleFunc: func() core.Style {
			insets := core.Insets(cx)
			room := cx.Env().Window().Height - insets.Top - max(insets.Bottom, cx.Env().KeyboardHeight()) - compactHeaderPillHeight - 68
			return core.Style{MaxHeight: core.Pt(max(64, room))}
		}, Children: []core.Node{core.View{Style: core.Style{Gap: 13, MinWidth: core.Pt(0)}, Children: []core.Node{
			heading,
			core.View{Style: core.Style{Height: core.Pt(1)}, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).border} }},
			detail("conversation-info-device", func() *core.SVG { return s.hostIcon(cx, s.target) }, device),
			optional("conversation-info-agent", logo, agent),
			optional("conversation-info-model", lucide.Cpu, model),
			optional("conversation-info-path", lucide.Folder, path),
		}}}}},
	}
}
