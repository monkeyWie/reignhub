package hubui

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/clients/nsgo/nativecap"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/messagecontent"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func (s *State) conversation(cx *core.Scope, narrow bool) core.Node {
	if s.selected == nil {
		return s.home(cx)
	}
	bindBrowserMessageSelectAll(cx)
	children := []core.Node{}
	floatingHeader := s.width.GetUntracked() < compactBreakpoint
	if d := s.projectDraft(s.selected); d != nil && len(s.messageRows) == 0 && d.History == nil {
		title := func() string {
			s.read()
			if current := s.projectDraft(s.selected); current != nil {
				return locales.For(cx).HomeProjectHeading(cmp.Or(current.ProjectName, projectDirectory(s.selected).Title))
			}
			return ""
		}
		children = append(children, s.startComposerLayout(cx, title, s.editableComposerLayout(cx, !s.bottomStartComposer(cx))))
		if floatingHeader {
			children = append(children, s.compactConversationHeader(cx, narrow))
		}
		return s.conversationPane(cx, children)
	}
	anchor := &messageScrollAnchor{following: true, atBottom: core.NewSignal(cx, true), questionEditor: core.NewSignal(cx, focusedQuestion{})}
	s.timeline = anchor
	cx.Cleanup(func() {
		if s.timeline == anchor {
			s.timeline = nil
		}
	})
	listRef := &anchor.list
	headerMin := core.NewSignal(cx, core.Points(0))
	historyHeader, historyFooter, checkHistory, scrollHistory := s.historyScroll(cx, anchor, choose(floatingHeader, core.Points(88), core.Points(0)), headerMin.Get)
	viewport := core.NewSignal(cx, core.Size{})
	editingQuestion := core.NewMemo(cx, func() bool {
		return anchor.questionEditor.Get().bar != nil && cx.Env().KeyboardHeight() > 0
	})
	// An early question can have too little history above it to reach the
	// keyboard. Supply only the missing scroll room while that editor is active.
	var cancelReveal func()
	cx.Effect(func() {
		if cancelReveal != nil {
			cancelReveal()
			cancelReveal = nil
		}
		if !editingQuestion.Get() {
			headerMin.Set(0)
			return
		}
		question := anchor.questionEditor.Get()
		editor := question.bar
		room := viewport.Get().Height
		if b, ok := editor.Bounds(); ok {
			if h, ok := historyHeader.Ref.Bounds(); ok {
				afterHeader := b.Origin.Y + b.Size.Height - h.Origin.Y - h.Size.Height
				headerMin.Set(max(0, room-afterHeader-questionKeyboardGap))
			}
			// Pin the question row to the bottom. The list keeps its target
			// through later row measurements as the answer wraps.
			cancelReveal = cx.RequestAnimationFrame(func(time.Time) {
				if anchor.questionEditor.GetUntracked().bar == editor && editingQuestion.GetUntracked() && !anchor.dragging {
					listRef.ScrollToIndexAt(question.index, 1, 0, false)
				}
			})
		}
	})
	// A native resize may finish with the last pre-resize offset. Wait for
	// two quiet layout frames before one absolute alignment; never combine it
	// with the List's relative correction in the same layout/scroll callback.
	var cancelAlignment func()
	settleResize := func() {
		if cancelAlignment != nil {
			cancelAlignment()
			cancelAlignment = nil
		}
		if editingQuestion.GetUntracked() || !anchor.following || !anchor.restoring || anchor.dragging {
			return
		}
		cancelAlignment = cx.RequestAnimationFrame(func(time.Time) {
			cancelAlignment = cx.RequestAnimationFrame(func(time.Time) {
				cancelAlignment = nil
				if !editingQuestion.GetUntracked() && anchor.following && anchor.restoring && !anchor.dragging {
					anchor.list.ScrollToEnd(false)
				}
			})
		})
	}
	var cancelBoundsCheck func()
	updateScroll := func(e core.ScrollEvent) {
		size := anchor.size
		direction := anchor.scroll(e)
		if cancelBoundsCheck != nil {
			cancelBoundsCheck()
			cancelBoundsCheck = nil
		}
		if anchor.needsBoundsCorrection(e) {
			if anchor.following {
				anchor.settle(e)
			} else {
				// Give a paged reading window time to restore its visible row.
				cancelBoundsCheck = cx.RequestAnimationFrame(func(time.Time) {
					cancelBoundsCheck = nil
					anchor.settle(e)
				})
			}
		}
		if !e.Stale && e.Size.Height > 0 {
			if s.reading != nil {
				anchor.following, anchor.restoring = false, false
			}
			if direction != 0 {
				scrollHistory(direction)
			}
		}
		if size.Height > 0 && size != anchor.size {
			settleResize()
		}
		anchor.atBottom.Set(anchor.following)
	}
	// Connection/approval polling must not rebuild the entire list's data and
	// navigation index. Message projections are replaced, never edited in place.
	var previousRows []Message
	previousEdge := s.historyEdge()
	rows := core.NewMemoFunc(cx, func() []Message {
		s.read()
		if edge := s.historyEdge(); edge != previousEdge {
			anchor.boundsCorrected = false
			previousEdge = edge
		}
		anchor.preserveReading(cx, previousRows, s)
		previousRows = s.messageRows
		return s.messageRows
	}, func(a, b []Message) bool {
		return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
	})
	tail := func() bool {
		s.read()
		active := activeTurn(s.transcript)
		if active == nil || !s.connected() {
			return false
		}
		for _, i := range objects(active["items"]) {
			if visibleTool(i) || str(i, "role") == "assistant" && strings.TrimSpace(str(i, "text")) != "" {
				return false
			}
		}
		return true
	}
	tailApprovals := core.NewMemoFunc(cx, func() []string {
		s.read()
		if s.reading != nil || len(s.approvals) == 0 {
			return nil
		}
		ids := make([]string, 0, len(s.approvals))
		for _, a := range s.approvals {
			key := "approval:" + str(a, "id")
			if questionSource(a) == "" {
				ids = append(ids, key)
			}
		}
		return ids
	}, slices.Equal[[]string])
	tailCount := func() int {
		s.read()
		if s.reading != nil {
			return 0
		}
		n := len(tailApprovals.Get())
		if tail() {
			n++
		}
		return n
	}
	// Pending approvals follow the transcript, with the first nearest the composer.
	approvalIndex := func(i int) int { return len(rows.Get()) + tailCount() - 1 - i }
	rowKey := func(i int) string {
		messages := rows.Get()
		if i < len(messages) {
			id := messages[i].ID
			if local := s.confirmedRowKeys[id]; local != "" {
				return local
			}
			return id
		}
		a := approvalIndex(i)
		if a < 0 {
			return "" // Recycled cell from a longer list.
		}
		if tail := tailApprovals.Get(); a < len(tail) {
			return tail[a]
		}
		return "thinking"
	}
	navigate := func(index int) {
		// Declare reading intent before a virtualized jump measures new rows.
		// Those measurements must not restore the previous bottom anchor.
		anchor.following, anchor.restoring = false, false
		anchor.pendingRow = nil
		anchor.boundsCorrected = false
		anchor.rebasing = true
		anchor.atBottom.Set(false)
		listRef.ScrollToIndexAt(index, .5, 0, false)
	}
	alignOnEntry := true
	highlight := core.NewSignal(cx, "")
	cx.Effect(func() {
		s.read()
		hit := s.promptTarget
		if hit == nil || hit.Session != promptSession(s.selected) || s.timeline != anchor {
			return
		}
		s.promptTarget = nil
		jump := func(i int) {
			if s.timeline != anchor || i >= len(s.messageRows) || s.messageRows[i].ID != hit.Landmark.ID {
				return
			}
			alignOnEntry = false
			navigate(i)
			highlight.Set(hit.Landmark.ID)
			cx.AfterFunc(2*time.Second, func() {
				if highlight.GetUntracked() == hit.Landmark.ID {
					highlight.Set("")
				}
			})
		}
		// New history can rerun this effect before the next frame. Keep the
		// pending jump on the timeline until it runs or the timeline leaves.
		cx.Run(func() {
			cx.RequestAnimationFrame(func(time.Time) {
				if s.timeline != anchor || hit.Session != promptSession(s.selected) {
					return
				}
				for i, m := range s.messageRows {
					if m.ID == hit.Landmark.ID {
						jump(i)
						return
					}
				}
				s.openLandmark(hit.Landmark, jump)
			})
		})
	})
	anchor.highlight = highlight
	list := core.List{TestID: "chat-message-list", Ref: listRef, Alignment: core.ListAlignEnd, EstimatedSize: 120, Style: fill.Merge(core.Style{FlexBasis: core.Pt(0)}),
		Count: func() int { return len(rows.Get()) + tailCount() }, Key: func(i int) any { return rowKey(i) },
		OnLayout: func(b core.Bounds) {
			viewport.Set(b.Size)
			checkHistory()
			previous := anchor.size
			anchor.layout(b.Size)
			if previous.Height > 0 && previous != anchor.size {
				settleResize()
			}
		}, OnScroll: updateScroll,

		OnViewableItemsChange: func(items core.ViewableItems) {
			anchor.lastVisible = ""
			if n := len(items.Viewable); n > 0 {
				anchor.lastVisible, _ = items.Viewable[n-1].Key.(string)
				// Commit an absolute end position once the first cells have laid
				// out. Native relative corrections start from an estimated offset.
				if alignOnEntry {
					alignOnEntry = false
					if anchor.following && !anchor.dragging && !anchor.momentum && s.reading == nil {
						listRef.ScrollToEnd(false)
					}
				}
			}
			checkHistory()
		},
		OnScrollDragStart: func(e core.ScrollEvent) {
			anchor.pendingRow = nil
			anchor.boundsCorrected = false
			anchor.rebasing = false
			anchor.dragging, anchor.restoring = true, false
			updateScroll(e)
		}, OnScrollDragEnd: func(e core.ScrollEvent) {
			updateScroll(e)
			anchor.dragging = false
		},
		OnMomentumStart: func(core.ScrollEvent) { anchor.momentum = true },
		OnMomentumEnd: func(e core.ScrollEvent) {
			anchor.momentum = false
			anchor.settle(e)
		},
		OnScrollEnd: func(e core.ScrollEvent) {
			anchor.settle(e)
			checkHistory()
		},
		Row: func(cx *core.Scope, r core.ListRow) core.Node {
			key := core.NewMemo(cx, func() string { return rowKey(r.Index()) })
			return core.Dynamic(func(cx *core.Scope) core.Node {
				id := key.Get()
				if key, ok := strings.CutPrefix(id, "approval:"); ok {
					for _, a := range s.approvals {
						if str(a, "id") == key {
							return s.approvalCard(cx, a, r.Index)
						}
					}
					return nil
				}
				if turn, ok := strings.CutPrefix(id, "delegation:"); ok {
					return s.activityBar(cx, turn)
				}
				if id == "thinking" {
					return s.messageInset(cx, core.View{Style: core.Style{Padding: core.Edges{Top: 12, Bottom: 20}}, Children: []core.Node{activityText(cx, func() string { return locales.For(cx).ThinkingLabel() }, 13, 1, func() core.Color { return palette(cx).mutedText }, func() bool { return true })}})
				}
				get := func() Message {
					index := r.Index()
					v := rows.Get()
					if index < 0 || index >= len(v) {
						return Message{}
					}
					return v[index]
				}
				return s.messageInset(cx, s.message(cx, get))
			})
		}, Footer: historyFooter, Header: historyHeader,
	}
	// Android finds selectable text through the frontmost native view. Keep
	// the scrollbar's hit area at the edge instead of covering every row.
	list.HideIndicator = cx.Env().OS() == core.OSAndroid
	if isMobile(cx) {
		list.Behavior.KeyboardShouldPersistTaps = core.KeyboardTapsHandled
	}
	messageList := core.Func(func(cx *core.Scope) core.Node {
		deriveTheme(cx, func(theme *core.Theme) {
			theme.Light.Text = theme.Light.Colors["reading-foreground"]
			theme.Dark.Text = theme.Dark.Colors["reading-foreground"]
		})
		if list.HideIndicator {
			return core.View{Style: fill.Merge(core.Style{FlexBasis: core.Pt(0)}), Children: []core.Node{list, newWorkspaceScrollbars(cx).Scrollbar(cx, listRef, false)}}
		}
		return list
	})
	timelineChildren := []core.Node{messageList, s.emptyTranscript(cx), s.syncIndicator(cx), core.Show{When: func() bool { return !s.narrowLayout() }, Then: func(cx *core.Scope) core.Node { return s.messageNavigation(cx, rows, viewport, navigate) }}}
	floatingActions := []core.Node{core.Show{When: func() bool { s.read(); return s.reading != nil || !anchor.atBottom.Get() }, Then: func(cx *core.Scope) core.Node {
		v := button(cx, "jump-to-latest", "", lucide.ArrowDown, "outline", func() { s.latestPage(); anchor.jumpToLatest() }).(core.View)
		outline := v.StyleFunc
		v.StyleFunc = func() core.Style {
			st := outline()
			if conversationGlass(cx) {
				st.GlassEffect = core.GlassRegular
				st.Background, st.BorderColor = core.Transparent, core.Transparent
			}
			return st
		}
		v.Label, v.Tooltip = locales.For(cx).JumpToLatest(), tooltipCard(cx, label(cx, locales.For(cx).JumpToLatest(), 12, false))
		v.Style.Width, v.Style.Height, v.Style.MinHeight = core.Pt(36), core.Pt(36), core.Pt(36)
		v.Style.Padding, v.Style.CornerRadius = core.All(8), 18
		if !cx.Env().Desktop() {
			v.Style.Width, v.Style.Height, v.Style.MinHeight, v.Style.CornerRadius = core.Pt(44), core.Pt(44), core.Pt(44), 22
		}
		return v
	}}}
	timelineChildren = append(timelineChildren, core.View{PointerEvents: core.PointerEventsBoxNone,
		Style: core.Style{Position: core.Absolute, Bottom: core.Pt(8), Left: core.Pt(0), Right: core.Pt(0), AlignItems: core.AlignCenter, Gap: 6},
		StyleFunc: func() core.Style {
			if editingQuestion.Get() {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{}
		}, Children: floatingActions})
	if floatingHeader {
		timelineChildren = append(timelineChildren, s.compactConversationHeader(cx, narrow))
	}
	children = append(children, core.View{TestID: "timeline", Style: fill.Merge(core.Style{FlexBasis: core.Pt(0)}), Children: timelineChildren})
	changes := s.changeBar(cx)
	composer := s.composer(cx)
	if isMobile(cx) {
		dock := core.View{Style: core.Style{MinHeight: core.Pt(0)}, StyleFunc: func() core.Style {
			if editingQuestion.Get() {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{}
		}, Children: []core.Node{changes, composer}}
		children = append(children, s.activityBar(cx, ""), dock)
	} else {
		children = append(children, s.activityBar(cx, ""), changes, composer)
	}
	return s.conversationPane(cx, children)
}

func (s *State) conversationPane(cx *core.Scope, children []core.Node) core.Node {
	return core.View{TestID: "conversation", Style: fill, StyleFunc: func() core.Style { return s.conversationSurface(cx) },
		Children: []core.Node{s.withTerminal(cx, s.attachmentDropArea(cx, children))}}
}

func (s *State) conversationSurface(cx *core.Scope) core.Style {
	st := s.workspaceSurface(cx)
	st.Padding.Bottom = max(0, cx.Env().KeyboardHeight()-core.Insets(cx).Bottom)
	return st
}

func floatingPillSurface(cx *core.Scope) core.Style {
	if conversationGlass(cx) {
		return core.Style{GlassEffect: core.GlassRegular}
	}
	c := palette(cx)
	if cx.Env().IncreaseContrast() {
		return core.Style{Background: c.elevated, BorderWidth: 1, BorderColor: c.mutedText}
	}
	return core.Style{Background: c.muted.Faded(.78), BackdropFilters: []core.Filter{core.Blur(10)},
		BorderWidth: 1, BorderColor: c.border.Faded(.46), Shadows: []core.BoxShadow{{Offset: core.Point{Y: 1}, Blur: 5, Color: core.RGB(0).Faded(.06)}}}
}

// The narrow-layout toolbar floats over the recycled list. Only the beginning of the
// history has an inset, so scrolled messages pass beneath the fading backdrop.
func (s *State) compactConversationHeader(cx *core.Scope, menu bool) core.Node {
	actionsOpen := core.NewSignal(cx, false)
	pill := func(children ...core.Node) core.View {
		return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Height: core.Pt(compactHeaderPillHeight), CornerRadius: 26, FlexShrink: core.Shrink(0), Padding: core.Symmetric(0, 4)}, StyleFunc: func() core.Style { return floatingPillSurface(cx) }, Children: children}
	}
	buttons := []core.Node{}
	if menu {
		buttons = append(buttons, pill(s.mobileMenuButton(cx), s.compactHistoryButtons(cx)))
	}
	trailing := pill(s.restorePreviewButton(cx), s.conversationConnectionIndicator(cx), s.compactConversationActions(cx, actionsOpen))
	trailing.StyleFunc = func() core.Style {
		if actionsOpen.Get() {
			return core.Style{}
		}
		return floatingPillSurface(cx)
	}
	buttons = append(buttons, s.compactConversationTitle(cx, actionsOpen.Get), trailing)
	return core.View{TestID: "conversation-header", PointerEvents: core.PointerEventsBoxNone, Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Left: core.Pt(0), Right: core.Pt(0), ZIndex: 5}, Children: []core.Node{
		core.View{TestID: "conversation-header-fade", PointerEvents: core.PointerEventsNone, Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Bottom: core.Pt(0), Left: core.Pt(0), Right: core.Pt(0)}, StyleFunc: func() core.Style {
			bg := palette(cx).background
			return core.Style{Gradients: []core.Gradient{core.LinearGradient(180, bg.Faded(.9), bg.Faded(.6), bg.Faded(0))}}
		}},
		core.View{PointerEvents: core.PointerEventsBoxNone, Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Edges{Top: 8, Left: 12, Right: 12}, MinWidth: core.Pt(0)}, Children: buttons},
	}}
}
func (s *State) messageInset(cx *core.Scope, content core.Node) core.Node {
	return core.View{Style: core.Style{Width: core.Pct(100), MinWidth: core.Pt(0), AlignItems: core.AlignCenter}, Children: []core.Node{core.View{Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(988)}, StyleFunc: func() core.Style {
		inset := core.Points(40)
		width := s.width.Get()
		if width >= compactBreakpoint {
			width -= max(260, min(s.sessionWidth.Get(), width*.46)) + 5
		} else {
			inset = 20
		}
		if width >= wideBreakpoint {
			inset = 64
		}
		return core.Style{Padding: core.Symmetric(0, inset), MaxWidth: core.Pt(860 + inset*2)}
	}, Children: []core.Node{content}}}}
}

func turnFailureText(l locales.Messages, code, agent string) string {
	switch code {
	case "safetyPolicyBlocked":
		return l.TurnSafetyBlocked()
	case provider.InvalidAPIKey:
		return l.TurnInvalidKey()
	case provider.Unauthorized:
		return l.TurnUnauthorized()
	case provider.RateLimitExceeded:
		return l.TurnRateLimit()
	case provider.PlanExpired:
		return l.TurnPlanExpired()
	case provider.InsufficientBalance:
		return l.TurnInsufficientBalance()
	case provider.BillingIssue:
		return l.TurnBillingIssue()
	case provider.SpendLimitExceeded:
		return l.TurnSpendLimitExceeded()
	case provider.SessionBudgetExceeded:
		return l.TurnSessionBudgetExceeded()
	case provider.ServerOverloaded:
		return l.TurnServerOverloaded()
	case provider.ModelNotIncluded:
		return l.TurnModelNotIncluded()
	case provider.AccountRestricted:
		return l.TurnAccountRestricted()
	case provider.UsageLimitExceeded:
		return l.TurnUsageLimit()
	case "contextWindowExceeded":
		return l.TurnContextLimit()
	case "modelNotFound":
		return l.TurnModelMissing()
	case "sessionBusy":
		return l.TurnSessionBusy()
	case "sendUnconfirmed":
		return l.TurnSendUnconfirmed()
	case "hostRestarted":
		return l.TurnHostRestarted()
	case "replyDisconnected":
		return l.TurnReplyDisconnected()
	case provider.AgentLoginExpired:
		if agent == "zcode" {
			return l.TurnAgentLoginExpired()
		}
		return l.TurnLoginExpired()
	case "agentAuthNetworkError":
		return l.TurnAgentAuthNetworkError()
	case "agentAuthTimeout":
		return l.TurnAgentAuthTimeout()
	case "agentAuthUnavailable":
		return l.TurnAgentAuthUnavailable()
	case "credentialLocked":
		return l.TurnCredentialLocked()
	case provider.PlanUnavailable:
		return l.TurnPlanUnavailable()
	default:
		return l.TurnFailed()
	}
}

func (s *State) message(cx *core.Scope, get func() Message) core.Node {
	m := core.Untracked(cx, get)
	if m.Role == "turnFailure" {
		title := dynamicText(cx, func() string {
			return turnFailureText(locales.For(cx), get().FailureCode, str(s.selected, "providerId"))
		}, 13, false)
		title.Style.FlexShrink = core.Shrink(1)
		return core.View{TestID: "message-" + m.ID, Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(9, 12), CornerRadius: 8, BorderWidth: 1}, StyleFunc: func() core.Style { return core.Style{BorderColor: palette(cx).border} }, Children: []core.Node{glyph(cx, lucide.CircleAlert, 16), title}}
	}
	if m.Role == "compaction" {
		icon := core.Icon{SVG: lucide.FoldVertical(), Style: core.Style{Width: core.Pt(15), Height: core.Pt(15), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style { return core.Style{Color: palette(cx).mutedText} }}
		return core.View{TestID: "message-" + m.ID, Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(8, 0)}, Children: []core.Node{icon, label(cx, locales.For(cx).ContextCompacted(), 13, true)}}
	}
	if m.Role == "work" {
		return s.workSummary(cx, get)
	}
	if m.Role == "activity" {
		return s.activity(cx, get)
	}
	hover := core.NewSignal(cx, false)
	user := m.Role == "user"
	// User bubbles use their intrinsic content width; the parent provides the
	// available width for wrapping. Assistant articles fill the message column.
	bodyWidth := core.Pct(100)
	if user {
		bodyWidth = core.Length{}
	}
	content := []core.Node{}
	if user {
		// Keep the original exports available to matching links in the body.
		inputs := core.NewMemoFunc(cx, func() Message {
			m := get()
			m.Attachments = userInputAttachments(m)
			return m
		}, nil)
		content = append(content, s.userImageGallery(cx, inputs.Get), s.attachmentGallery(cx, inputs.Get, true))
	}
	bodyText := smoothReply(cx, func() string {
		if user {
			return strings.TrimRight(displayText(get()), " \t\r\n")
		}
		return displayText(get())
	}, func() bool {
		s.read()
		return !user && s.animateText[get().ID] && !s.transcriptSyncing && s.connected()
	})
	rendered := func() replyFrame { return replyFrame{text: bodyText(), live: get().Live} }
	var onSelection func(core.TextSelection)
	if !user {
		rendered, onSelection = holdSelectedReply(cx, rendered)
	}
	var stream *textview.MarkdownStream
	document := func(source string) textview.Document {
		links := messageLinks{cwd: s.messageCWD(), local: s.localFileActions(cx)}
		if !user && rendered().live {
			if stream == nil {
				stream = textview.NewMarkdownStream(textview.Options{Streaming: true})
			}
			return links.decorate(stream.Update(source), source)
		}
		stream = nil
		return links.decorate(textview.ParseWith(source, textview.Options{Streaming: rendered().live}), source)
	}
	bubbleRef := new(core.Ref)
	var linkPoint *core.Point
	var pictures messagePictures
	withPictures := func() Message { return pictures.include(get()) }
	renderedText := func() string { return rendered().text }
	maxBodyWidth := choose(user, core.Points(680), core.Points(820))
	var linkWidth *core.Signal[core.Points]
	openLink := func(href string) {
		if linkPoint == nil {
			linkPoint = downloadOrigin(bubbleRef)
		}
		s.openLinkFrom(cx, get(), href, linkPoint)
		linkPoint = nil
	}
	var holdLink func(string, core.Point)
	if cx.Env().Desktop() {
		linkWidth = core.NewSignal(cx, maxBodyWidth)
	} else {
		var menu core.Node
		menu, holdLink = s.touchLinkMenu(cx, openLink)
		content = append(content, menu)
	}
	body := ui.TextView{DocumentFunc: func() textview.Document { return document(renderedText()) },
		CustomSpan: func(node textview.Custom) core.Span {
			if target, ok := node.Data.(composerReference); ok {
				return s.targetSpan(target)
			}
			if link, ok := node.Data.(messageLink); ok {
				if holdLink != nil {
					return touchLinkSpan(cx, node.Text, link, openLink, holdLink)
				}
				return s.messageLinkSpan(node.Text, link, linkWidth.Get, openLink, get)
			}
			return sourceReferenceSpan(node)
		},
		Plugins: diagramPlugins(func(cx *core.Scope, block textview.CodeBlock) core.Node {
			return messageDiagram(cx, block, func() bool { return rendered().live })
		}), RenderImage: func(cx *core.Scope, im textview.Image) core.Node {
			// Inline spans can mount before the scoped attachment metadata arrives.
			// Keep the resource reactive even when the Markdown text stays identical.
			resource := core.NewMemoFunc(cx, func() Object {
				for _, a := range get().Attachments {
					if str(a, "source") == im.Src {
						return a
					}
				}
				return nil
			}, func(a, b Object) bool { return reflect.DeepEqual(a, b) })
			return core.Dynamic(func(cx *core.Scope) core.Node {
				a := resource.Get()
				if a == nil {
					if u := webImageURL(im.Src); u != nil {
						return pictures.tile(cx, s, u, im.Alt, withPictures)
					}
					return pictures.linkedTile(cx, s, im, withPictures)
				}
				return s.imageTile(cx, withPictures, resource.Get)
			})
		}, OpenLinks: false, OnLinkPress: func(e textview.LinkPressEvent) {
			openLink(e.URL)
		}, CodeBlockActions: []textview.CodeAction{{ID: textview.CopyAction, Label: locales.For(cx).CopyCode()}},
		RenderCodeBlockAction: func(cx *core.Scope, a textview.CodeBlockAction) core.Node {
			l := locales.For(cx)
			return core.View{TestID: "code-copy-icon", Tooltip: tooltipCard(cx, dynamicText(cx, func() string { return choose(a.Done(), l.CopiedLabel(), l.CopyCode()) }, 12, false)), Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
				return core.View{TestID: choose(a.Done(), "code-copy-done", "code-copy-ready"), Children: []core.Node{glyph(cx, choose(a.Done(), lucide.Check, lucide.Copy), 16)}}
			})}}
		}, Styles: textview.Styles{textview.PartRoot: core.Style{FontSize: 15, LineHeight: 25, MinWidth: core.Pt(0), Width: bodyWidth}}, StyleOf: func(p textview.Part) core.Style {
			c := palette(cx)
			switch p {
			case textview.PartRoot, textview.PartParagraph, textview.PartHeading, textview.PartKeyboard:
				return core.Style{Color: c.readingText}
			case textview.PartCodeBlockCode:
				return core.Style{Color: c.readingText, FontFamily: codeFont(cx)}
			case textview.PartTable, textview.PartTableScroll:
				// Fit the viewport to the message while keeping wide content scrollable.
				return core.Style{MaxWidth: core.Pct(100), MinWidth: core.Pt(0)}
			case textview.PartCodeBlock:
				return core.Style{Background: c.code, BorderWidth: 1, BorderColor: c.border, CornerRadius: 12, Overflow: core.Hidden}
			case textview.PartCodeBlockAction:
				return contextualIconStyle(cx).Merge(core.Style{Width: core.Pt(30), Height: core.Pt(30), Padding: core.All(7), Background: core.RGBA(0, 0), BorderStyle: core.BorderNone, CornerRadius: 6})
			case textview.PartCodeBlockScroll:
				return core.Style{Background: c.code, Padding: core.Edges{Top: 38, Left: 18, Right: 18, Bottom: 18}}
			case textview.PartCode:
				return core.Style{Color: c.brand, Background: c.code, CornerRadius: 4, FontFamily: codeFont(cx)}
			case textview.PartLink, textview.PartFootnoteReference:
				return core.Style{Color: c.brand, TextDecorationColor: c.brand.Faded(.5), Cursor: core.CursorPointer}
			}
			return core.Style{}
		}}
	var bodyContent core.Node = body
	if user {
		// A menu/selection belongs to these text views. Polls, delivery changes,
		// and other messages must not dispose them while this text is unchanged.
		type userBody struct {
			text  string
			spans provider.PromptSpans
		}
		text := core.NewMemoFunc(cx, func() userBody {
			m := get()
			return userBody{executionText(m), m.PromptSpans}
		}, func(a, b userBody) bool { return a.text == b.text && slices.Equal(a.spans, b.spans) })
		bodyContent = core.Dynamic(func(cx *core.Scope) core.Node {
			children := []core.Node{}
			input := text.Get()
			request, history := splitHistoryPrompt(input.text)
			if history != nil {
				children = append(children, history.disclosure(cx))
			}
			parts := messagecontent.Parse(request)
			if len(parts) > 1 && len(input.spans) > 0 {
				// Structured question replies own separate text views.
				parts = messagecontent.Parse(input.spans.PlainText(request))
				input.spans = nil
			}
			for _, part := range parts {
				if len(part.Replies) > 0 {
					children = append(children, questionReplyCard(cx, part.Replies))
				} else if strings.TrimSpace(part.Text) != "" {
					text := part.Text
					view := body
					view.DocumentFunc = func() textview.Document {
						links := messageLinks{cwd: s.messageCWD(), local: s.localFileActions(cx)}
						return links.userDocument(text, input.spans)
					}
					children = append(children, view)
				}
			}
			return core.View{Style: core.Style{Gap: 12, MinWidth: core.Pt(0)}, Children: children}
		})
	} else if m.Role == "assistant" {
		bodyContent = s.visualMessageBody(cx, get, renderedText, body, document)
	}
	bubble := core.View{Ref: bubbleRef, OnTouchCapture: func(e core.TouchEvent) {
		if len(e.Touches) > 0 {
			point := e.Touches[0].PagePosition
			linkPoint = &point
		}
	}, TestID: "message-body-" + m.ID, Selectable: true, OnTextSelection: onSelection, Style: core.Style{UserSelect: core.UserSelectText, Width: bodyWidth, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MaxWidth: core.Pt(maxBodyWidth)}, StyleFunc: func() core.Style {
		if user {
			if s.timeline != nil && s.timeline.highlight != nil && s.timeline.highlight.Get() == get().ID {
				return core.Style{Background: palette(cx).accent.Faded(.19), CornerRadius: 16, Padding: core.Symmetric(10, 16)}
			}
			return core.Style{Background: palette(cx).muted, CornerRadius: 16, Padding: core.Symmetric(10, 16)}
		}
		return core.Style{}
	}, Children: []core.Node{bodyContent}}
	if !isWeb() {
		bindSelectionCopy(cx, &bubble, core.KeyAuto)
	}
	var bubbleContent core.Node = bubble
	if user {
		bubbleContent = core.View{Style: core.Style{Direction: core.Row, Width: core.Pct(100), MinWidth: core.Pt(0), JustifyContent: core.JustifyEnd}, Children: []core.Node{bubble}}
	}
	content = append(content, core.Show{When: func() bool { return strings.TrimSpace(displayText(get())) != "" }, Then: func(cx *core.Scope) core.Node {
		messageOverflow.Provide(cx, true)
		return bubbleContent
	}})
	if !user {
		content = append(content, s.attachmentGallery(cx, get, false))
	}
	actions := core.Show{When: func() bool { return !get().Live && get().Delivery != "sending" }, Then: func(cx *core.Scope) core.Node {
		l := locales.For(cx)
		copyAction := s.copyButton(cx, "copy-message-"+m.ID, "", "ghost", func() string { return messageCopyText(get()) })
		stamp := dynamicText(cx, func() string {
			ts := get().Timestamp
			if ts == 0 {
				return l.UnknownTime()
			}
			return s.localTime(time.UnixMilli(ts)).Format("15:04")
		}, 11, true)
		children := []core.Node{copyAction, stamp}
		margin := core.Edges{Left: -buttonHorizontalPadding}
		if user {
			retryAction := core.Show{When: func() bool { return get().Delivery == "failed" }, Then: func(cx *core.Scope) core.Node {
				retry := button(cx, "retry-message-"+m.ID, "", lucide.RotateCcw, "ghost", func() { s.retryOutgoing(m.ID) }).(core.View)
				retry.Label = l.RetrySend()
				retry.Tooltip = tooltipCard(cx, label(cx, l.RetrySend(), 12, false))
				retry.Disabled = func() bool { return !s.canSubmitMessage() }
				return retry
			}}
			children = []core.Node{stamp, retryAction, copyAction}
			margin = core.Edges{Right: -buttonHorizontalPadding}
		}
		resolving := func() bool { return m.ID != "" && s.linkLookup.pending.Get() == m.ID }
		children = append(children, core.Show{When: resolving, Then: func(cx *core.Scope) core.Node {
			return actionSpinner(cx, "link-loading-"+m.ID, locales.For(cx).PreviewLoading(), false, 14)
		}})
		return core.View{TestID: "message-actions-" + m.ID, Style: core.Style{Height: core.Pt(32), Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Margin: margin}, StyleFunc: func() core.Style {
			visible := resolving() || hover.Get() || s.narrowLayout() || get().Delivery == "failed"
			return core.Style{Opacity: core.Alpha(choose(visible, float32(1), float32(0))), PointerEvents: choose(visible, core.PointerEventsAuto, core.PointerEventsNone)}
		}, Children: children}
	}}
	if user {
		state := core.NewMemo(cx, func() string { return get().Delivery })
		content = append(content, core.Show{When: func() bool {
			return state.Get() == "failed" && provider.FailureMessage(get().FailureCode) != ""
		}, Then: func(cx *core.Scope) core.Node {
			return dynamicText(cx, func() string {
				return turnFailureText(locales.For(cx), get().FailureCode, str(s.selected, "providerId"))
			}, 13, false)
		}})
		delivery := core.Dynamic(func(cx *core.Scope) core.Node {
			l := locales.For(cx)
			var feedback core.Node
			switch state.Get() {
			case "failed":
				feedback = label(cx, l.SendFailed(), 11, true)
			case "uncertain":
				feedback = label(cx, l.SendResultUnconfirmed(), 11, true)
			default:
				return nil
			}
			return core.View{TestID: "delivery-" + m.ID, Role: core.RoleStatus, Style: core.Style{JustifyContent: core.JustifyCenter}, Children: []core.Node{feedback}}
		})
		content = append(content, core.View{Style: core.Style{Direction: core.Row, Height: core.Pt(32), AlignItems: core.AlignCenter, Gap: 8}, Children: []core.Node{delivery, actions}})
	} else {
		content = append(content, actions)
	}
	return core.View{TestID: "message-" + m.ID, OnLayout: func(b core.Bounds) {
		if linkWidth == nil {
			return
		}
		// Desktop links measure at their intrinsic size. Bound long
		// URLs by the available row, even when the user bubble shrinks.
		width := min(b.Size.Width, maxBodyWidth)
		if user {
			width -= 32
		}
		linkWidth.Set(max(1, width))
	}, OnMouseEnter: func(core.MouseEvent) { hover.Set(true) }, OnMouseLeave: func(core.MouseEvent) { hover.Set(false) }, Style: core.Style{AlignItems: choose(user, core.AlignEnd, core.AlignStretch), Padding: core.Edges{Top: 10, Bottom: 10}, Width: core.Pct(100), MinWidth: core.Pt(0)}, Children: content}
}

type replyFrame struct {
	text string
	live bool
}

// Appending a list item or table row can rebuild the selected native text.
// Hold this reply's displayed Markdown until the reader clears its selection.
func holdSelectedReply(cx *core.Scope, source func() replyFrame) (func() replyFrame, func(core.TextSelection)) {
	held := core.NewSignal[*replyFrame](cx, nil)
	frame := core.NewMemo(cx, func() replyFrame {
		if saved := held.Get(); saved != nil {
			return *saved
		}
		return source()
	})
	return frame.Get, func(selection core.TextSelection) {
		if selection.Text == "" {
			held.Set(nil)
		} else if held.GetUntracked() == nil {
			current := frame.GetUntracked()
			held.Set(&current)
		}
	}
}

// Bind copy only for the lifetime of the native text selection.
func bindSelectionCopy(cx *core.Scope, area *core.View, when core.KeyWhen) {
	var selected string
	hasSelection := core.NewSignal(cx, false)
	onSelection := area.OnTextSelection
	area.OnTextSelection = func(selection core.TextSelection) {
		if onSelection != nil {
			onSelection(selection)
		}
		selected = selection.Text
		hasSelection.Set(selected != "")
	}
	cx.Effect(func() {
		if hasSelection.Get() {
			cx.OnKeyWith("mod+c", core.KeyOptions{When: when}, func() { cx.SetClipboard(selected) })
		}
	})
	// An application handler takes precedence over the platform's selection menu.
	if !needsMessageSelectionMenu {
		return
	}
	area.OnContextMenu = func(event core.ContextMenuEvent) {
		text := selected
		if text == "" {
			return
		}
		msgs := locales.For(cx)
		desktop.PopupMenu(cx, []desktop.MenuItem{
			// Keep the range the user clicked even if opening the menu changes focus.
			{Label: msgs.Copy(), OnSelect: func() { cx.SetClipboard(text) }},
			// The platform extends its selection across this selectable bubble.
			{Label: msgs.SelectAll(), Role: desktop.MenuSelectAll},
		}, event.PagePosition, nil)
	}
}

func (s *State) activity(cx *core.Scope, get func() Message) core.Node {
	open := core.NewSignal(cx, false)
	hover := core.NewSignal(cx, false)
	tools := func() []Object { return get().Tools }
	summary := core.NewMemo(cx, func() activitySummary { return activityHeading(locales.For(cx), get()) })
	title := func() string { return summary.Get().title }
	// A command can finish while the Agent is still processing its result.
	// Keep the live tail lit across the switch from action to count.
	active := func() bool { return get().Live && s.connected() && len(s.approvals) == 0 }
	color := func() core.Color {
		if hover.Get() {
			return ui.Mix(palette(cx).mutedText, palette(cx).foreground, .65)
		}
		return palette(cx).mutedText
	}
	icon := core.Icon{SVGFunc: func() *core.SVG { return activityType(summary.Get().kind).icon() }, Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style { return core.Style{Color: color()} }}
	integration := func() bool {
		return summary.Get().kind == "integration"
	}
	arrow := core.Icon{SVGFunc: func() *core.SVG {
		if integration() {
			if open.Get() {
				return lucide.ChevronDown()
			}
			return lucide.ChevronRight()
		}
		return lucide.ChevronUp()
	}, Style: core.Style{Width: core.Pt(13), Height: core.Pt(13), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style { return core.Style{Color: color()} }}
	lines := choose(core.Untracked(cx, integration), 2, 1)
	toggle := core.View{TestID: "tool-group-toggle", Role: core.RoleButton, ShowsExpanded: true, Expanded: open.Get, LabelFunc: title,
		OnMouseEnter: func(core.MouseEvent) { hover.Set(true) }, OnMouseLeave: func(core.MouseEvent) { hover.Set(false) }, OnPress: func(core.PressEvent) { open.Set(!open.Get()) },
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 9, Padding: core.Symmetric(8, 0), CornerRadius: 8}, StyleFunc: func() core.Style {
			return core.Style{Active: &core.Style{Opacity: core.Alpha(.65)}, FocusVisible: &core.Style{OutlineWidth: 2, OutlineColor: palette(cx).focus}}
		}, Children: []core.Node{icon, activityText(cx, title, 12, lines, color, active),
			core.Show{When: func() bool { return integration() || open.Get() }, Then: func(*core.Scope) core.Node { return arrow }}}}
	return core.View{TestID: "tool-group", Style: core.Style{Padding: core.Edges{Top: 10, Bottom: 10}, Gap: 8}, Children: []core.Node{toggle, core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
		if integration() {
			return integrationSteps(cx, get)
		}
		return core.List{Count: func() int { return len(tools()) }, EstimatedSize: 36, StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(core.Points(min(8, len(tools()))) * 44), MaxHeight: core.Pt(352)}
		}, Row: func(cx *core.Scope, r core.ListRow) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				v := tools()
				if r.Index() >= len(v) {
					return nil
				}
				t := v[r.Index()]
				acts := objects(t["activities"])
				parts := []core.Node{}
				l := locales.For(cx)
				for _, a := range acts {
					title, d := str(a, "title"), str(a, "detail")
					kind := str(a, "kind")
					if (kind == "command" || kind == "execute") && d != "" {
						title = l.ActivityCommand()
					}
					parts = append(parts, row(glyph(cx, activityTypeFor(l, kind).icon, 13), label(cx, title, 12, true)))
					if d != "" {
						parts = append(parts, label(cx, d, 11, true))
					}
				}
				if len(parts) == 0 {
					parts = append(parts, label(cx, choose(str(t, "status") == "completed", l.ActivityStepDone(), l.ActivityStepRunning()), 12, true))
				}
				return core.View{Style: core.Style{Padding: core.Symmetric(6, 0), Gap: 4}, Children: parts}
			})
		}}
	}}}}
}
func (s *State) composer(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { s.read(); return s.sessionWriteAccess() == writeLocked }, Then: s.lockedComposer, Else: s.editableComposer}
}

func (s *State) editableComposer(cx *core.Scope) core.Node {
	s.watchQuotaSends(cx)
	return s.editableComposerLayout(cx, false)
}

func (s *State) editableComposerLayout(cx *core.Scope, centered bool) core.Node {
	s.watchComposerControls(cx)
	input := &core.Ref{}
	key, generation := s.key(), s.sessionGeneration
	entryID := fmt.Sprintf("composer-entry-%d", generation)
	focusRequested, passiveFocus := false, false
	cx.Effect(func() {
		s.read()
		if focusRequested || s.key() != key || s.sessionGeneration != generation || !s.draftReady() {
			return
		}
		focusRequested = true
		if !isWeb() && cx.Env().OS() == core.OSMacOS {
			// NSGo reads NSTextView.layoutManager to measure scrolling. Let
			// AppKit switch to TextKit 1 before the first wrap can end an IME composition.
			input.ScrollToEnd(false)
		}
		// Focus after the restored draft and enabled editor reach the platform.
		// This scope belongs to the entry, so navigation cancels a pending focus.
		cx.Post(func() {
			input.Measure(func(_, _ core.Bounds, mounted bool) {
				if mounted {
					nativecap.ConfigureComposerDrop()
				}
				if mounted && s.key() == key && s.sessionGeneration == generation && s.draftReady() &&
					s.dialog.GetUntracked() == "" && s.hostAuthorization.GetUntracked() == "" && !s.terminalVisible() && s.conversationVisible() && !input.HoldsFocus() {
					passiveFocus = true
					focusComposerOnEntry(cx, input, entryID)
				}
			})
		})
	})
	running := func() bool { s.read(); return s.connected() && activeTurn(s.transcript) != nil }
	disabled := func() bool { s.read(); return !s.connected() || !s.draftReady() }
	compact := s.width.GetUntracked() < compactBreakpoint
	modelOpen := core.NewSignal(cx, false)
	card := s.composerCard(cx, composerContent{
		centered: centered, input: input, modelOpen: modelOpen.Get,
		passiveFocus: func() bool { passive := passiveFocus; passiveFocus = false; return passive },
		disabled:     func() bool { s.read(); return !s.draftReady() || s.bindingProject() },
		submit:       func(text string) { s.submitDraft(text, s.inputMethod(running())) },
		model:        s.composerModelPicker(cx, running, modelOpen), settings: s.composerSettingsRow,
		canAttach:      func() bool { return s.agentCapability("imageInput") || s.agentCapability("fileInput") },
		attachDisabled: disabled,
		action:         s.sessionComposerAction(cx, running),
	})
	inset := composerInset(compact)
	container := core.Style{AlignItems: core.AlignCenter, MinHeight: core.Pt(0), Padding: core.Edges{Top: 6, Left: inset, Right: inset, Bottom: inset}}
	if centered {
		container = core.Style{Width: core.Pct(100), MaxWidth: core.Pt(startComposerWidth), MinWidth: core.Pt(0)}
	}
	return core.View{TestID: entryID, Style: container, Children: []core.Node{core.Show{When: s.errorAtComposer, Then: func(cx *core.Scope) core.Node { return s.errorOverlay(cx, true) }}, s.draftCreationStatus(), s.messageQueueView(cx), s.quotaSendRows(cx), core.Show{When: func() bool { s.read(); return s.draftSaveFailed }, Then: func(cx *core.Scope) core.Node {
		return button(cx, "retry-save-draft", locales.For(cx).RetrySaveDraft(), lucide.RotateCcw, "ghost", func() { s.draftSaveFailed = false; s.draftWriter.retry(); s.changed() })
	}}, core.Show{When: func() bool { s.read(); return s.draftLoads[s.key()] == "failed" }, Then: func(cx *core.Scope) core.Node {
		return button(cx, "retry-draft", locales.For(cx).RetryLoadDraft(), lucide.RotateCcw, "ghost", func() { s.loadDraft(); s.changed() })
	}}, card}}
}

func (s *State) sessionComposerAction(cx *core.Scope, running func() bool) composerAction {
	stop := core.NewMemo(cx, func() bool { return s.canInterrupt() && !s.hasDraftContent() })
	scheduled := core.NewMemo(cx, s.quotaLimited)
	busy := func() bool { return s.pendingSend() != "" || !stop.Get() && s.quotaBusy() }
	disabled := func() bool { return !stop.Get() && !s.canSend() }
	queued := func() bool { return s.inputMethod(running()) == "queue.add" }
	label := func() string {
		l := locales.For(cx)
		switch s.pendingSend() {
		case "interrupt":
			return l.StoppingGeneration()
		case "":
			if !stop.Get() && s.quotaBusy() {
				return l.QuotaChecking()
			}
			if !stop.Get() && scheduled.Get() {
				return l.QuotaSend()
			}
			if !stop.Get() && queued() {
				return l.QueueMessage()
			}
			return choose(stop.Get(), l.StopGeneration(), l.SendMessage())
		default:
			return l.SendingMessage()
		}
	}
	reason := func() string {
		if disabled() && !busy() && s.hasDraftContent() {
			return s.sendBlockedReason(cx)
		}
		return ""
	}
	directMethod := func() string {
		if running() {
			return "steer"
		}
		return "send"
	}
	return composerAction{
		id: "send-message", loadingID: "send-loading", menuID: "send-delivery-menu", label: label, reason: reason,
		busy: busy, disabled: disabled, stop: stop.Get, queued: queued, scheduled: scheduled.Get,
		press: func() {
			if stop.Get() {
				s.send("interrupt")
				return
			}
			s.send(s.inputMethod(running()))
		},
		menuEnabled: func() bool {
			return !stop.Get() && !busy() && !scheduled.Get() && s.hasDraftContent()
		},
		menu: func(cx *core.Scope) []contextMenuItem {
			l := locales.For(cx)
			return []contextMenuItem{
				{
					TestID: "send-delivery-direct",
					Text:   l.SendDirect(),
					Icon:   lucide.ArrowUp,
					Disabled: func() bool {
						return !s.canSendMethod(directMethod())
					},
					OnSelect: func() {
						s.send(directMethod())
					},
				},
				{
					TestID: "send-delivery-queue",
					Text:   l.SendQueue(),
					Icon:   lucide.ListEnd,
					Disabled: func() bool {
						return !s.canSendMethod("queue.add")
					},
					OnSelect: func() {
						s.send("queue.add")
					},
				},
			}
		},
	}
}

func (s *State) approvalCard(cx *core.Scope, a Object, rowIndex func() int) core.Node {
	if len(objects(a["questions"])) > 0 {
		return s.questionCard(cx, a, rowIndex)
	}
	params := object(a["params"])
	options := objects(params["options"])
	buttons := []core.Node{}
	for _, option := range options {
		o := option
		style := "outline"
		if str(o, "kind") == "allow_once" {
			style = "primary"
		}
		buttons = append(buttons, button(cx, "approval-option-"+str(a, "id")+"-"+str(o, "id"), str(o, "name"), nil, style, func() { s.decision(a, str(o, "id")) }))
	}
	l := locales.For(cx)
	if flag(params, "input") {
		value := core.NewSignal(cx, str(params, "value"))
		buttons = append(buttons, editorInput{TestID: "approval-input-" + str(a, "id"), Label: l.ApprovalInputLabel(), Value: value.Get, OnChange: value.Set, Multiline: true, Style: core.Style{MinHeight: core.Pt(72), MaxHeight: core.Pt(180)}, StyleFunc: func() core.Style { return textInputStyle(cx) }}, button(cx, "approval-submit-"+str(a, "id"), l.DialogSubmit(), nil, "primary", func() { s.answerApproval(a, value.Get()) }))
	}
	if len(buttons) == 0 {
		buttons = []core.Node{button(cx, "approve-"+str(a, "id"), l.DialogAllow(), nil, "primary", func() { s.decision(a, "accept") }), button(cx, "deny-"+str(a, "id"), l.DialogDeny(), nil, "outline", func() { s.decision(a, "decline") })}
	}
	for i, node := range buttons {
		if v, ok := node.(core.View); ok {
			v.Disabled = func() bool { return !s.canWriteSession() || s.actionPending(s.approvalKey(a)) }
			buttons[i] = v
		}
	}
	buttons = append(buttons, core.Show{When: func() bool { return s.actionPending(s.approvalKey(a)) }, Then: func(cx *core.Scope) core.Node {
		return row(actionSpinner(cx, "approval-loading-"+str(a, "id"), l.ApprovalSubmitting(), false, 16), label(cx, l.ApprovalSubmittingEllipsis(), 12, true))
	}})
	title := str(params, "title")
	if title == "" {
		title = str(a, "method")
	}
	return s.messageInset(cx, card(cx, label(cx, l.ApprovalTitle(), 14, false), label(cx, title, 12, true), core.View{Style: core.Style{Gap: 8}, Children: buttons}))
}

func (s *State) workspaceSurface(cx *core.Scope) core.Style {
	return core.Style{Background: palette(cx).background}
}
