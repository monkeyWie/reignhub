package hubui

import (
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

const composerMaxWidth = 860

func composerInset(compact bool) core.Points {
	return choose(compact, core.Points(10), 18)
}

var composerTextStyle = core.Style{FontSize: 14, LineHeight: 23}

func messageSubmitBehavior(cx *core.Scope) core.SubmitBehavior {
	return choose(isMobile(cx), core.SubmitBehaviorNewline, core.SubmitBehaviorSubmit)
}

func (s *State) composerSubmitBehavior(cx *core.Scope) core.SubmitBehavior {
	if isMobile(cx) || s.sendKey == "mod+enter" {
		return core.SubmitBehaviorNewline
	}
	return core.SubmitBehaviorSubmit
}

// Home owns an unbound prompt. Sessions own their editor, uploads and delivery
// state. Both supply their actions to the same editor and toolbar.
type composerContent struct {
	home, centered            bool
	input                     *core.Ref
	passiveFocus, disabled    func() bool
	submit                    func(string)
	openDraft                 func(func())
	field                     editorInput
	editing                   *core.Signal[bool]
	modelOpen                 func() bool
	model                     core.Node
	settings                  func(*core.Scope) core.Node
	canAttach, attachDisabled func() bool
	attach                    func(*core.Scope)
	action                    composerAction
}

// Bind editor events once for home, project drafts and live conversations.
func (s *State) bindComposer(cx *core.Scope, c *composerContent, compact bool) {
	l := locales.For(cx)
	input := c.input
	if input == nil {
		input = &core.Ref{}
	}
	s.composerRef = input
	s.composerComposing = false
	cx.Cleanup(func() {
		if s.composerRef == input {
			s.composerRef = nil
			s.composerComposing = false
		}
	})
	c.editing = core.NewSignal(cx, false)
	activate := func() {
		if compact {
			c.editing.Set(true)
		}
	}
	beginEdit := func() {
		activate()
		if !c.home {
			s.beginDraftEdit()
		}
	}
	draft, change := s.draft, s.changeDraft
	id, label, placeholder := "chat-input", l.MessageInputLabel(), l.MessageInputPlaceholder()
	if c.home {
		id, label = "home-input", l.HomePrompt()
		draft = s.homeDraft
		change = func(text string) { s.restoreSession = nil; draft.Set(text) }
	}
	if c.home || c.centered {
		placeholder = l.HomePrompt()
	}
	withDraft := func(action func()) {
		if c.attachDisabled() {
			s.showNotice(l.AttachmentsUnavailable())
			return
		}
		if c.openDraft != nil {
			c.openDraft(action)
		} else {
			action()
		}
	}
	c.attach = func(*core.Scope) { withDraft(func() { s.chooseFiles(s.cx) }) }
	c.field = editorInput{
		Ref: input, TestID: id, Label: label, Placeholder: placeholder,
		Disabled: c.disabled, Value: draft.Get, OnSubmit: c.submit,
		OnChange: func(text string) {
			if text != draft.GetUntracked() {
				activate()
			}
			change(text)
		},
		OnKeyPress: func(key string) {
			if key == "Enter" {
				activate()
			} else {
				beginEdit()
			}
		},
		OnCompositionChange: func(event core.Composition) {
			if s.composerRef == input {
				s.composerComposing = event.Composing
			}
			if event.Composing {
				beginEdit()
			}
		},
		OnPaste: func(e core.PasteEvent) {
			beginEdit()
			if len(e.Files) > 0 || len(e.URIs) > 0 {
				withDraft(func() { s.paste(s.cx, e) })
			}
		},
		OnFocus: func() {
			if c.passiveFocus == nil || !c.passiveFocus() {
				activate()
			}
		},
	}
}

func (s *State) composerCard(cx *core.Scope, c composerContent) core.View {
	compact := s.width.GetUntracked() < compactBreakpoint
	s.bindComposer(cx, &c, compact)
	destination := c.home || s.projectDraft(s.selected) != nil
	hasAttachments := core.NewMemo(cx, func() bool {
		if c.home {
			return false
		}
		s.read()
		return len(s.uploads) > 0
	})
	// Home always exposes the model picker or the setup action, even before
	// the user starts typing. A compact session can collapse to one line.
	expanded := core.NewMemo(cx, func() bool {
		return compact && (c.home || c.modelOpen() || c.editing.Get() || c.field.Value() != "" || hasAttachments.Get())
	})
	field := &c.field
	field.Multiline, field.NoAutoCorrect = true, true
	field.SubmitBehavior = s.composerSubmitBehavior(cx)
	field.Style = composerTextStyle
	if !isMobile(cx) {
		cx.OnKeyWith("mod+enter", core.KeyOptions{When: core.KeyAlways}, func() {
			if s.sendKey != "mod+enter" || c.field.Disabled != nil && c.field.Disabled() || c.field.OnSubmit == nil {
				return
			}
			if c.field.Ref != nil && !c.field.Ref.HoldsFocus() {
				return
			}
			if s.composerRef == c.field.Ref && s.composerComposing {
				return
			}
			if c.field.Expanded != nil && c.field.Expanded() {
				return
			}
			c.field.OnSubmit(c.field.Value())
		})
	}
	height := core.NewSignal(cx, core.Points(44))
	field.OnContentSizeChange = func(size core.Size) { height.Set(size.Height) }
	field.StyleFunc = func() core.Style {
		h := min(168, max(56, height.Get()+12))
		padding := core.Symmetric(10, 4)
		if compact {
			h = composerTextStyle.LineHeight
			padding = core.Symmetric(0, 4)
			if expanded.Get() {
				lines := choose(c.home, core.Points(5), 7)
				hasChanges := !c.home && len(s.latestChanges().files) > 0
				h = min(max(40, height.Get()), compactEditorLimit(cx, lines, hasAttachments.Get(), destination, hasChanges))
				padding = core.Symmetric(0, 9)
			}
		} else if c.centered {
			h = min(h, max(56, min(120, cx.Env().Window().Height/5)))
		}
		return textInputStyle(cx).Merge(core.Style{Height: core.Pt(h), Padding: padding})
	}
	refs := s.referenceEditor(cx, c)
	sendKeyMode := core.NewMemo(cx, func() string { s.read(); return s.sendKey })
	input := core.Dynamic(func(cx *core.Scope) core.Node {
		_ = sendKeyMode.Get()
		return core.Untracked(cx, func() core.Node {
			refs.field.SubmitBehavior = s.composerSubmitBehavior(cx)
			return refs.input(cx)
		})
	})
	attach := refs.addButton(cx, c, compact)
	action := composerActionButton(cx, c.action)
	var body core.Node
	if compact {
		body = c.compactBody(cx, input, attach, action, expanded.Get)
	} else {
		editor := core.View{Style: core.Style{Overflow: core.Hidden, MinWidth: core.Pt(0)}, Children: []core.Node{input}}
		tools := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10}, Children: []core.Node{attach, c.settings(cx), spacer(), c.model, action}}
		body = core.Group{editor, tools}
	}
	card := core.View{Ref: &refs.card, OnLayout: func(core.Bounds) { refs.alignPicker() },
		TestID: choose(c.home, "home-composer", "composer-card"),
		Style: core.Style{
			Width: core.Pct(100), MaxWidth: core.Pt(choose(c.centered, core.Points(startComposerWidth), composerMaxWidth)), MinWidth: core.Pt(0), FlexShrink: core.NoShrink,
			Padding: choose(compact, core.Symmetric(3, 5), core.All(12)), CornerRadius: choose(compact, core.Points(25), 18), BorderWidth: 1, Gap: choose(compact, core.Points(4), 10),
		},
		StyleFunc: func() core.Style {
			p := palette(cx)
			return core.Style{Background: p.elevated, BorderColor: p.border, Color: p.foreground, Shadows: []core.BoxShadow{{Offset: core.Point{Y: 5}, Blur: 20, Color: core.RGB(0x000000).Faded(choose(cx.Dark(), float32(.18), float32(.07)))}}}
		},
		Children: []core.Node{core.Show{When: hasAttachments.Get, Then: s.uploadPreviews}, refs.workspaceHint(cx), body, refs.picker(cx)},
	}
	if destination {
		return s.draftComposer(cx, card, c.home)
	}
	return card
}

type composerAction struct {
	id, loadingID, menuID   string
	label, reason           func() string
	busy, disabled          func() bool
	stop, queued, scheduled func() bool
	press                   func()
	menuEnabled             func() bool
	menu                    func(*core.Scope) []contextMenuItem
}

func composerActionButton(cx *core.Scope, a composerAction) core.Node {
	iconColor := func() core.Color {
		c := palette(cx)
		if conversationGlass(cx) {
			return c.foreground
		}
		return c.background
	}
	tooltip := func() string {
		if a.reason != nil {
			if text := a.reason(); text != "" {
				return text
			}
		}
		return a.label()
	}
	var anchor *core.Ref
	var open *core.Signal[bool]
	suppressPress := false
	openMenu := func() {
		if open == nil || a.menuEnabled != nil && !a.menuEnabled() {
			return
		}
		open.Set(true)
	}
	if a.menu != nil {
		anchor = new(core.Ref)
		open = core.NewSignal(cx, false)
		cx.Effect(func() {
			if open.Get() && a.menuEnabled != nil && !a.menuEnabled() {
				open.Set(false)
			}
		})
	}
	btn := core.View{Ref: anchor, TestID: a.id, Role: core.RoleButton, LabelFunc: a.label, AccessibilityDescriptionFunc: a.reason,
		Tooltip: tooltipCard(cx, dynamicText(cx, tooltip, 12, false)), Busy: a.busy, Disabled: a.disabled,
		OnPress: func(core.PressEvent) {
			if suppressPress || open != nil && open.GetUntracked() {
				suppressPress = false
				return
			}
			a.press()
		},
		Style: core.Style{Width: core.Pt(36), Height: core.Pt(36), CornerRadius: 18, FlexShrink: core.Shrink(0), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
		StyleFunc: func() core.Style {
			busy, disabled := a.busy(), a.disabled()
			if conversationGlass(cx) {
				st := pressStyle(cx)
				st.GlassEffect, st.Color = core.GlassRegular, iconColor()
				st.GlassInteractive = !disabled && !busy
				if !busy && disabled {
					st.Color = palette(cx).mutedText.Faded(.65)
				}
				return st
			}
			st := filledButtonStyle(cx)
			if !busy && disabled {
				st.Opacity = core.Alpha(.35)
			}
			return st
		},
		Children: []core.Node{core.Show{When: a.busy, Then: func(cx *core.Scope) core.Node {
			return ui.Spinner{TestID: a.loadingID, LabelFunc: a.label, Variant: ui.SpinnerSpokes, Size: 18, Tint: iconColor}
		}, Else: func(cx *core.Scope) core.Node {
			return core.Show{When: func() bool { return a.stop != nil && a.stop() }, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: core.Style{Width: core.Pt(11), Height: core.Pt(11), CornerRadius: 2}, StyleFunc: func() core.Style { return core.Style{Background: iconColor()} }}
			}, Else: func(cx *core.Scope) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					if a.scheduled != nil && a.scheduled() {
						return core.Icon{TestID: "quota-send-icon", SVG: lucide.ClockArrowUp(), Style: core.Style{Width: core.Pt(19), Height: core.Pt(19)}}
					}
					return core.Icon{SVGFunc: func() *core.SVG {
						if a.queued != nil && a.queued() {
							return lucide.ListEnd()
						}
						return lucide.ArrowUp()
					}, Style: core.Style{Width: core.Pt(16), Height: core.Pt(16)}}
				})
			}}
		}}},
	}
	if a.menu == nil {
		return btn
	}
	btn.OnContextMenu = func(core.ContextMenuEvent) { openMenu() }
	btn.OnLongPress = func(core.PressEvent) {
		if a.menuEnabled != nil && !a.menuEnabled() {
			return
		}
		suppressPress = true
		openMenu()
	}
	btn.OnTouch = func(e core.TouchEvent) {
		if e.Phase == core.TouchStart {
			suppressPress = false
		}
	}
	return core.Group{
		btn,
		core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
			closeMenu := func() { open.Set(false) }
			items := a.menu(cx)
			rows := make([]core.Node, 0, len(items))
			for _, item := range items {
				it := item
				rows = append(rows, core.View{
					TestID:   it.TestID,
					Role:     core.RoleMenuItem,
					Label:    it.Text,
					Disabled: it.Disabled,
					Style:    contextMenuRow(cx),
					StyleFunc: func() core.Style {
						return contextMenuHighlight(cx)
					},
					OnPress: func(core.PressEvent) {
						closeMenu()
						if it.OnSelect != nil {
							it.OnSelect()
						}
					},
					Children: it.face(cx),
				})
			}
			popup := core.Overlay{
				TestID:    a.menuID,
				Anchor:    anchor,
				Placement: core.PlaceTop,
				Align:     core.AlignEnd,
				Offset:    8,
				Margin:    8,
				Role:      core.RoleMenu,
				OnCancel:  closeMenu,
				StyleFunc: func() core.Style {
					st := contextMenuSurface(cx)
					st.MinWidth = core.Pt(min(152, cx.Env().Window().Width-16))
					return st
				},
				Children: rows,
			}
			if cx.Env().Desktop() {
				popup.OnPressOutside = func(core.Point) { closeMenu() }
				return popup
			}
			backdrop := core.Overlay{
				Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Right: core.Pt(0), Bottom: core.Pt(0), Left: core.Pt(0)},
				Children: []core.Node{core.View{
					Style:   core.Style{Width: core.Pct(100), Height: core.Pct(100)},
					NoFocus: true,
					OnPress: func(core.PressEvent) { closeMenu() },
				}},
			}
			return core.Group{backdrop, popup}
		}},
	}
}
