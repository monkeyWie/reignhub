package hubui

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func mergeMessageQueue(old, next Object) Object {
	if str(next, "state") == "ready" {
		return next // An explicit empty list clears the queue.
	}
	out := copyObject(next)
	messages := append([]Object{}, objects(next["messages"])...)
	seen := map[string]bool{}
	for _, m := range messages {
		seen[str(m, "id")] = true
	}
	for _, m := range objects(old["messages"]) {
		if !seen[str(m, "id")] {
			messages = append(messages, m)
		}
	}
	// A stale union cannot grow forever while one source is unavailable.
	if len(messages) > 200 {
		out["messages"] = old["messages"]
	} else {
		out["messages"] = messages
	}
	return out
}

func queuedMessagePreview(l locales.Messages, message Object) string {
	if text := strings.TrimSpace(str(message, "text")); text != "" {
		return strings.Join(strings.Fields(text), " ")
	}
	if attachments := objects(message["attachments"]); len(attachments) > 0 {
		if len(attachments) == 1 && str(attachments[0], "name") != "" {
			return str(attachments[0], "name")
		}
		return l.QueueAttachmentCount(len(attachments))
	}
	return l.QueuePendingTitle()
}

func queuedMessageStatus(l locales.Messages, message Object) string {
	switch str(message, "status") {
	case "preparing":
		return l.QueuePreparing()
	case "paused":
		return l.QueuePaused()
	case "uncertain":
		return l.QueueWaitingConfirm()
	default:
		return l.QueueWaitingSend()
	}
}

func (s *State) messageQueueView(cx *core.Scope) core.Node {
	// Transcript text changes preserve this immutable object. Avoid reflowing
	// every queued preview for each assistant delta or unrelated status update.
	queue := core.NewMemoFunc(cx, func() Object { s.read(); return object(s.transcript["queue"]) }, func(a, b Object) bool { return reflect.DeepEqual(a, b) }).Get
	return core.Show{When: func() bool { return len(objects(queue()["messages"])) > 0 }, Then: func(cx *core.Scope) core.Node {
		l := locales.For(cx)
		headingText := dynamicText(cx, func() string {
			s.read()
			if !s.connected() || str(queue(), "state") != "ready" {
				return l.QueuePendingSync()
			}
			return l.QueuePendingShort()
		}, 11.5, true)
		headingText.Style.FontWeight = core.FontWeightMedium
		countBadge := core.Show{When: func() bool {
			s.read()
			return s.connected() && str(queue(), "state") == "ready" && len(objects(queue()["messages"])) > 1
		}, Then: func(cx *core.Scope) core.Node {
			count := dynamicText(cx, func() string { return fmt.Sprint(len(objects(queue()["messages"]))) }, 11, true)
			count.Style.FontWeight = core.FontWeightMedium
			return core.View{Style: core.Style{CornerRadius: 8, Padding: core.Symmetric(0, 6), FlexShrink: core.NoShrink}, StyleFunc: func() core.Style {
				return core.Style{Background: palette(cx).muted}
			}, Children: []core.Node{count}}
		}}
		header := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Padding: core.Edges{Left: 8, Right: 8, Bottom: 2}, FlexShrink: core.NoShrink}, Children: []core.Node{headingText, countBadge}}
		return core.View{TestID: "message-queue", Label: l.QueuePendingTitle(), Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(composerMaxWidth), MinWidth: core.Pt(0), MinHeight: core.Pt(0), FlexShrink: core.Shrink(1), Overflow: core.Hidden, Padding: core.Edges{Left: 6, Right: 6, Bottom: 6}, Gap: 2}, Children: []core.Node{
			header,
			core.Scroll{TestID: "message-queue-scroll", Style: core.Style{MinWidth: core.Pt(0), MinHeight: core.Pt(0), FlexShrink: core.Shrink(1), Gap: 2}, StyleFunc: func() core.Style {
				return core.Style{MaxHeight: core.Pt(min(144, max(72, cx.Env().Window().Height/4)))}
			}, Children: []core.Node{core.Each(func() []Object { return objects(queue()["messages"]) }, func(m Object) string { return str(m, "id") }, func(cx *core.Scope, message func() Object, _ func() int) core.Node {
				return s.queuedMessageRow(cx, message)
			})}},
		}}
	}}
}

func (s *State) queuedMessageRow(cx *core.Scope, message func() Object) core.Node {
	id := core.Untracked(cx, func() string { return str(message(), "id") })
	open := core.NewSignal(cx, false)
	desktop := cx.Env().Desktop()
	touch := ui.Touch(cx) || !desktop
	actionKey := func() string { return "queue:" + s.key() + ":" + id }
	pending := func() bool { return s.actionPending(actionKey()) }
	canManage := func() bool {
		return !flag(message(), "readOnly") && s.agentCapability("queueInput") && s.canWriteSession() && str(message(), "status") != "preparing"
	}
	isPausedHead := func() bool {
		s.read()
		messages := objects(object(s.transcript["queue"])["messages"])
		return str(message(), "status") == "paused" && len(messages) > 0 && str(messages[0], "id") == id
	}
	act := func(method string) {
		open.Set(false)
		key, target, p, session := s.key(), s.target, str(s.selected, "providerId"), str(s.selected, "id")
		s.runAction("queue:"+key+":"+id, func(ctx context.Context) (any, error) {
			return rpc(ctx, s.api, target, p, session, method, Object{"params": Object{"id": id}})
		}, func(any) { s.refreshAfterSend(key, target, p, session, false) }, func() bool { return s.key() == key })
	}

	statusKind := func() string { return str(message(), "status") }
	warningStatus := func() bool {
		st := statusKind()
		return st == "paused" || st == "uncertain"
	}
	l := locales.For(cx)
	leadingIcon := core.Show{When: func() bool { return statusKind() == "preparing" || pending() }, Then: func(cx *core.Scope) core.Node {
		return s.loadingRing("queue-loading-"+id, queuedMessageStatus(l, message()), 13)
	}, Else: func(cx *core.Scope) core.Node {
		return core.Icon{SVGFunc: func() *core.SVG {
			switch statusKind() {
			case "paused":
				return lucide.Pause()
			case "uncertain":
				return lucide.CircleAlert()
			default:
				return lucide.CornerDownRight()
			}
		}, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink}, StyleFunc: func() core.Style {
			if warningStatus() {
				return core.Style{Color: cx.Palette().Warning}
			}
			return core.Style{Color: palette(cx).mutedText}
		}}
	}}

	previewLine := singleLine(cx, func() string { return queuedMessagePreview(l, message()) }, 13, false)
	previewLine.Style.LineHeight = 18
	previewLine.StyleFunc = func() core.Style { return core.Style{Color: palette(cx).readingText} }

	attachmentsBadge := core.Show{When: func() bool {
		return len(objects(message()["attachments"])) > 0 && strings.TrimSpace(str(message(), "text")) != ""
	}, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 3, FlexShrink: core.NoShrink}, Children: []core.Node{
			core.Icon{SVG: lucide.Paperclip(), Style: core.Style{Width: core.Pt(12), Height: core.Pt(12)}, StyleFunc: func() core.Style { return core.Style{Color: palette(cx).mutedText} }},
			dynamicText(cx, func() string { return fmt.Sprint(len(objects(message()["attachments"]))) }, 11, true),
		}}
	}}

	statusChip := core.Show{When: func() bool { return statusKind() != "queued" && statusKind() != "" }, Then: func(cx *core.Scope) core.Node {
		text := dynamicText(cx, func() string { return queuedMessageStatus(l, message()) }, 11, true)
		text.Style.FontWeight = core.FontWeightMedium
		text.StyleFunc = func() core.Style {
			if warningStatus() {
				return core.Style{Color: cx.Palette().Warning}
			}
			return core.Style{Color: palette(cx).mutedText}
		}
		return core.View{Style: core.Style{CornerRadius: 6, Padding: core.Symmetric(1, 6), FlexShrink: core.NoShrink}, StyleFunc: func() core.Style {
			if warningStatus() {
				return core.Style{Background: cx.Palette().Warning.Faded(.14)}
			}
			return core.Style{Background: palette(cx).muted}
		}, Children: []core.Node{text}}
	}}

	detailsAffordance := core.Show{When: func() bool { return !desktop || !canManage() }, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{FlexShrink: core.NoShrink}, StyleFunc: func() core.Style {
			return contextualAffordance(cx, "queued-message-"+id, true)
		}, Children: []core.Node{
			core.Icon{SVG: lucide.ChevronRight(), Style: core.Style{Width: core.Pt(14), Height: core.Pt(14)}, StyleFunc: func() core.Style { return core.Style{Color: palette(cx).mutedText} }},
		}}
	}}

	// Popover body content.
	headerStatusDot := core.Show{When: func() bool { return statusKind() == "preparing" }, Then: func(cx *core.Scope) core.Node {
		return s.loadingRing("queue-preview-loading-"+id, l.QueuePreparing(), 12)
	}, Else: func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{Width: core.Pt(6), Height: core.Pt(6), CornerRadius: 3, FlexShrink: core.NoShrink}, StyleFunc: func() core.Style {
			if warningStatus() {
				return core.Style{Background: cx.Palette().Warning}
			}
			return core.Style{Background: palette(cx).mutedText.Faded(.7)}
		}}
	}}
	headerLabel := dynamicText(cx, func() string { return queuedMessageStatus(l, message()) }, 12, true)
	headerLabel.Style.FontWeight = core.FontWeightMedium
	headerLabel.StyleFunc = func() core.Style {
		if warningStatus() {
			return core.Style{Color: cx.Palette().Warning}
		}
		return core.Style{Color: palette(cx).mutedText}
	}
	closeBtn := contextualIconButton(cx, "queued-message-close-"+id, l.ClosePreview(), lucide.X, func() { open.Set(false) })
	if touch {
		closeBtn.Style.Width, closeBtn.Style.Height, closeBtn.Style.MinHeight, closeBtn.Style.Padding = core.Pt(36), core.Pt(36), core.Pt(36), core.All(10)
	} else {
		closeBtn.Style.Width, closeBtn.Style.Height, closeBtn.Style.MinHeight, closeBtn.Style.Padding = core.Pt(26), core.Pt(26), core.Pt(26), core.All(5)
	}
	popoverHeader := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 7, Padding: core.Edges{Top: 9, Bottom: 7, Left: 14, Right: 8}}, Children: []core.Node{
		headerStatusDot, headerLabel, spacer(), closeBtn,
	}}

	bodyText := dynamicText(cx, func() string { return str(message(), "text") }, 13.5, false)
	bodyText.Selectable = core.SelectableOn
	bodyText.Style.LineHeight = 21
	bodyText.Style.WhiteSpace = core.WhiteSpaceNormal
	bodyText.StyleFunc = func() core.Style { return core.Style{Color: palette(cx).readingText} }

	attachmentsList := core.Show{When: func() bool { return len(objects(message()["attachments"])) > 0 }, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{Gap: 6, MinWidth: core.Pt(0)}, Children: []core.Node{
			core.Each(func() []int {
				rows := make([]int, len(objects(message()["attachments"])))
				for i := range rows {
					rows[i] = i
				}
				return rows
			}, func(i int) int { return i }, func(cx *core.Scope, index func() int, _ func() int) core.Node {
				attachment := func() Object {
					rows := objects(message()["attachments"])
					if index() >= len(rows) {
						return nil
					}
					return rows[index()]
				}
				name := singleLine(cx, func() string {
					if n := str(attachment(), "name"); n != "" {
						return n
					}
					return choose(str(attachment(), "kind") == "image", l.ImageAttachmentLabel(), l.AttachmentLabel())
				}, 12.5, false)
				name.EllipsizeMode = core.EllipsizeMiddle
				name.StyleFunc = func() core.Style { return core.Style{Color: palette(cx).readingText} }
				return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 7, Padding: core.Symmetric(6, 10), CornerRadius: 8, MinWidth: core.Pt(0)}, StyleFunc: func() core.Style {
					return core.Style{Background: palette(cx).muted}
				}, Children: []core.Node{
					core.Icon{SVGFunc: func() *core.SVG {
						if str(attachment(), "kind") == "image" {
							return lucide.Image()
						}
						return lucide.File()
					}, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink}, StyleFunc: func() core.Style {
						return core.Style{Color: palette(cx).mutedText}
					}},
					name,
				}}
			}),
		}}
	}}

	popoverBody := core.Scroll{TestID: "queued-message-preview-" + id, StyleFunc: func() core.Style {
		return core.Style{MaxHeight: core.Pt(min(280, max(100, cx.Env().Window().Height-220))), MinWidth: core.Pt(0)}
	}, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Edges{Top: 2, Bottom: 12, Left: 14, Right: 14}, Gap: 10, MinWidth: core.Pt(0)}, Children: []core.Node{
			core.Show{When: func() bool { return strings.TrimSpace(str(message(), "text")) != "" }, Then: func(*core.Scope) core.Node { return bodyText }},
			attachmentsList,
		}},
	}}

	actionHeight := choose(touch, core.Points(36), 30)
	popoverFooter := core.Show{When: canManage, Then: func(cx *core.Scope) core.Node {
		l := locales.For(cx)
		removeBtn := busyButton(cx, "queue-remove-"+id, l.QueueDiscard(), lucide.Trash, "ghost", pending, func() { act("queue.remove") }).(core.View)
		removeBtn.Style.MinHeight, removeBtn.Style.Padding, removeBtn.Style.CornerRadius, removeBtn.Style.Gap = core.Pt(actionHeight), core.Symmetric(5, 10), 8, 6
		removeBtn.StyleFunc = func() core.Style {
			danger := ui.ColorsOf(cx).Now().Danger
			return core.Style{
				Color:        danger,
				Hover:        &core.Style{Background: danger.Faded(.10)},
				Active:       &core.Style{Background: danger.Faded(.18)},
				FocusVisible: &core.Style{OutlineWidth: 2, OutlineColor: palette(cx).focus},
				Disabled:     &core.Style{Opacity: core.Alpha(.5)},
			}
		}
		resumeBtn := core.Show{When: isPausedHead, Then: func(cx *core.Scope) core.Node {
			v := busyButton(cx, "queue-resume-"+id, l.QueueContinue(), lucide.Play, "primary", pending, func() { act("queue.resume") }).(core.View)
			v.Style.MinHeight, v.Style.Padding, v.Style.CornerRadius, v.Style.Gap = core.Pt(actionHeight), core.Symmetric(5, 12), 8, 6
			return v
		}}
		return core.View{Children: []core.Node{
			sectionDivider(cx),
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(8, 10)}, Children: []core.Node{
				core.Show{When: isPausedHead, Then: func(*core.Scope) core.Node {
					return core.Group{removeBtn, spacer(), resumeBtn}
				}, Else: func(*core.Scope) core.Node {
					return core.Group{spacer(), removeBtn}
				}},
			}},
		}}
	}}

	popover := base.Popover{
		TestID: "queued-message-" + id, Label: l.ViewQueuedMessage(),
		Open: open.Get, OnOpenChange: func(value bool, _ base.Reason) { open.Set(value) },
		Placement: core.PlaceTop, Align: core.AlignStart, Offset: 6, Margin: 8,
		Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MinHeight: core.Pt(choose(touch, core.Points(40), 32)), JustifyContent: core.JustifyCenter, Padding: core.Symmetric(5, 8), CornerRadius: 8},
		StyleFunc: func() core.Style {
			return core.Style{
				Active:       &core.Style{Opacity: core.Alpha(.72)},
				FocusVisible: &core.Style{OutlineWidth: 2, OutlineColor: palette(cx).focus, OutlineOffset: -2},
			}
		},
		Trigger: core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, MinWidth: core.Pt(0)}, Children: []core.Node{
			leadingIcon, previewLine, spacer(), attachmentsBadge, statusChip, detailsAffordance,
		}},
		PopupStyle: core.Style{CornerRadius: 14, BorderWidth: 1, Overflow: core.Hidden},
		PopupStyleFunc: func() core.Style {
			p := palette(cx)
			maxW := min(core.Points(380), max(core.Points(200), cx.Env().Window().Width-24))
			minW := min(core.Points(240), maxW)
			return core.Style{
				MinWidth: core.Pt(minW), MaxWidth: core.Pt(maxW),
				Background: p.elevated, Color: p.foreground, BorderColor: p.border,
				Shadows: []core.BoxShadow{ui.Shadow(0, 8, 28, 0, ui.Black(choose(cx.Dark(), float32(.36), .12)))},
			}
		},
		Children: []core.Node{popoverHeader, popoverBody, popoverFooter},
	}

	// Desktop quick actions sit beside the preview trigger so removing or resuming
	// a queued entry takes one click without opening the popover.
	inlineActions := core.Show{When: func() bool { return desktop && (canManage() || pending()) }, Then: func(cx *core.Scope) core.Node {
		l := locales.For(cx)
		quickResume := core.Show{When: isPausedHead, Then: func(cx *core.Scope) core.Node {
			v := contextualIconButton(cx, "queue-row-resume-"+id, l.QueueContinue(), lucide.Play, func() { act("queue.resume") })
			v.Disabled = pending
			v.Style.Width, v.Style.Height, v.Style.MinHeight, v.Style.Padding, v.Style.CornerRadius = core.Pt(26), core.Pt(26), core.Pt(26), core.All(5), 6
			v.StyleFunc = func() core.Style {
				c := palette(cx)
				return core.Style{
					Color:        c.brand,
					Hover:        &core.Style{Background: c.brand.Faded(.14)},
					Active:       &core.Style{Background: c.brand.Faded(.22)},
					FocusVisible: &core.Style{OutlineWidth: 2, OutlineColor: c.focus},
					Disabled:     &core.Style{Opacity: core.Alpha(.45)},
				}
			}
			return v
		}}
		quickRemove := core.Show{When: canManage, Then: func(cx *core.Scope) core.Node {
			v := contextualIconButton(cx, "queue-row-remove-"+id, l.QueueDiscard(), lucide.Trash, func() { act("queue.remove") })
			v.Disabled = pending
			v.Style.Width, v.Style.Height, v.Style.MinHeight, v.Style.Padding, v.Style.CornerRadius = core.Pt(26), core.Pt(26), core.Pt(26), core.All(5), 6
			v.StyleFunc = func() core.Style {
				c := palette(cx)
				danger := ui.ColorsOf(cx).Now().Danger
				baseStyle := contextualAffordance(cx, "queued-message-"+id, false)
				if open.Get() {
					baseStyle = core.Style{Opacity: core.Alpha(1), PointerEvents: core.PointerEventsOn}
				}
				return baseStyle.Merge(core.Style{
					Color:        c.mutedText,
					Hover:        &core.Style{Color: danger, Background: danger.Faded(.10)},
					Active:       &core.Style{Color: danger, Background: danger.Faded(.18)},
					FocusVisible: &core.Style{Color: danger, OutlineWidth: 2, OutlineColor: c.focus},
					Disabled:     &core.Style{Opacity: core.Alpha(.45)},
				})
			}
			return v
		}}
		return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 2, Padding: core.Edges{Right: 4}, FlexShrink: core.NoShrink}, Children: []core.Node{
			quickResume, quickRemove,
		}}
	}}

	return core.View{
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Group: "queued-message-" + id, MinWidth: core.Pt(0), CornerRadius: 8},
		StyleFunc: func() core.Style {
			tint := palette(cx).muted.Faded(.72)
			st := core.Style{Hover: &core.Style{Background: tint}, FocusWithin: &core.Style{Background: tint}}
			if open.Get() {
				st.Background = tint
			}
			return st
		},
		Children: []core.Node{popover, inlineActions},
	}
}
