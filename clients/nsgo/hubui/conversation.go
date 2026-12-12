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
		project := cmp.Or(d.ProjectName, projectDirectory(s.selected).Title)
		title := locales.For(cx).HomeProjectHeading(project)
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
	anchor.highlight = highlight
	list := core.List{TestID: "chat-message-list", Ref: listRef, Alignment: core.ListAlignEnd, EstimatedSize: 120, Style: fill,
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
				if id == "thinking" {
					return s.messageInset(cx, core.View{Style: core.Style{Padding: core.Edges{Top: 12, Bottom: 20}}, Children: []core.Node{activityText(cx, func() string { return "Thinking…" }, 13, func() core.Color { return palette(cx).mutedText }, func() bool { return true })}})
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
		theme := *cx.Theme()
		theme.Light.Text = theme.Light.Colors["reading-foreground"]
		theme.Dark.Text = theme.Dark.Colors["reading-foreground"]
		cx.SetTheme(&theme)
		if list.HideIndicator {
			return core.View{Style: fill, Children: []core.Node{list, newWorkspaceScrollbars(cx).Scrollbar(cx, listRef, false)}}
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
	}}, s.changeChip(cx)}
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
	children = append(children, core.View{TestID: "timeline", Style: fill, Children: timelineChildren})
	composer := s.composer(cx)
	if isMobile(cx) {
		composer = core.View{StyleFunc: func() core.Style {
			if editingQuestion.Get() {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{}
		}, Children: []core.Node{composer}}
	}
	children = append(children, composer)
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
	buttons = append(buttons, core.View{TestID: "conversation-title-pill", Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Height: core.Pt(compactHeaderPillHeight), CornerRadius: 26, JustifyContent: core.JustifyCenter, Padding: core.Symmetric(6, 16), Gap: 2}, StyleFunc: func() core.Style {
		if actionsOpen.Get() {
			return core.Style{Opacity: core.Alpha(0)}
		}
		return floatingPillSurface(cx)
	}, Children: []core.Node{
		singleLine(cx, func() string { s.read(); return str(s.selected, "title") }, 14, false),
		singleLine(cx, func() string {
			s.read()
			cwd := strings.TrimRight(strings.ReplaceAll(str(s.selected, "cwd"), "\\", "/"), "/")
			if i := strings.LastIndex(cwd, "/"); i >= 0 {
				cwd = cwd[i+1:]
			}
			return cwd
		}, 11, true),
	}}, trailing)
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
func (s *State) message(cx *core.Scope, get func() Message) core.Node {
	m := core.Untracked(cx, get)
	if m.Role == "turnFailure" {
		title := dynamicText(cx, func() string {
			l := locales.For(cx)
			switch get().FailureCode {
			case "invalid_api_key":
				return l.TurnInvalidKey()
			case "unauthorized":
				return l.TurnUnauthorized()
			case "rateLimitExceeded":
				return l.TurnRateLimit()
			case "usageLimitExceeded":
				return l.TurnUsageLimit()
			case "contextWindowExceeded":
				return l.TurnContextLimit()
			case "modelNotFound":
				return l.TurnModelMissing()
			case "sessionBusy":
				return l.TurnSessionBusy()
			case "sendUnconfirmed":
				return l.TurnSendUnconfirmed()
			case "replyDisconnected":
				return l.TurnReplyDisconnected()
			case "agentLoginExpired":
				return l.TurnAgentLoginExpired()
			case "credentialLocked":
				return l.TurnCredentialLocked()
			case "planUnavailable":
				return l.TurnPlanUnavailable()
			default:
				return l.TurnFailed()
			}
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
		content = append(content, s.userImageGallery(cx, get), s.attachmentGallery(cx, get, true))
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
		cwd := str(s.selected, "cwd")
		if cwd == "" {
			cwd = str(object(s.transcript["session"]), "cwd")
		}
		if !user && rendered().live {
			if stream == nil {
				stream = textview.NewMarkdownStream(textview.Options{Streaming: true})
			}
			return decorateMessageDocument(stream.Update(source), source, cwd)
		}
		stream = nil
		return messageDocument(source, cwd, rendered().live)
	}
	bubbleRef := new(core.Ref)
	var linkPoint *core.Point
	renderedText := func() string { return rendered().text }
	body := ui.TextView{DocumentFunc: func() textview.Document { return document(renderedText()) }, CustomSpan: sourceReferenceSpan,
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
					return label(cx, choose(im.Alt != "", im.Alt, "图片不可用"), 13, true)
				}
				return s.imageTile(cx, get, resource.Get)
			})
		}, OpenLinks: false, OnLinkPress: func(e textview.LinkPressEvent) {
			if linkPoint == nil {
				linkPoint = downloadOrigin(bubbleRef)
			}
			s.openLinkFrom(cx, get(), e.URL, linkPoint)
			linkPoint = nil
		}, CodeBlockActions: []textview.CodeAction{{ID: textview.CopyAction, Label: "复制代码"}},
		RenderCodeBlockAction: func(cx *core.Scope, a textview.CodeBlockAction) core.Node {
			return core.View{TestID: "code-copy-icon", Tooltip: tooltipCard(cx, dynamicText(cx, func() string { return choose(a.Done(), "已复制", "复制代码") }, 12, false)), Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
				return core.View{TestID: choose(a.Done(), "code-copy-done", "code-copy-ready"), Children: []core.Node{glyph(cx, choose(a.Done(), lucide.Check, lucide.Copy), 16)}}
			})}}
		}, Styles: textview.Styles{textview.PartRoot: core.Style{FontSize: 15, LineHeight: 25, MinWidth: core.Pt(0), Width: bodyWidth}}, StyleOf: func(p textview.Part) core.Style {
			c := palette(cx)
			switch p {
			case textview.PartRoot, textview.PartParagraph, textview.PartHeading, textview.PartCodeBlockCode, textview.PartKeyboard:
				return core.Style{Color: c.readingText}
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
				return core.Style{Color: c.brand, Background: c.code, CornerRadius: 4}
			case textview.PartLink, textview.PartFootnoteReference:
				return core.Style{Color: c.brand, TextDecorationColor: c.brand.Faded(.5), Cursor: core.CursorPointer}
			}
			return core.Style{}
		}}
	var bodyContent core.Node = body
	if user {
		// A menu/selection belongs to these text views. Polls, delivery changes,
		// and other messages must not dispose them while this text is unchanged.
		text := core.NewMemo(cx, func() string { return displayText(get()) })
		bodyContent = core.Dynamic(func(cx *core.Scope) core.Node {
			children := []core.Node{}
			request, history := splitHistoryPrompt(text.Get())
			if history != nil {
				children = append(children, history.disclosure(cx))
			}
			for _, part := range messagecontent.Parse(request) {
				if len(part.Replies) > 0 {
					children = append(children, questionReplyCard(cx, part.Replies))
				} else if strings.TrimSpace(part.Text) != "" {
					text := part.Text
					view := body
					view.DocumentFunc = func() textview.Document {
						return document(messagecontent.UserMarkdown(strings.TrimRight(text, " \t\r\n")))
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
	}, TestID: "message-body-" + m.ID, Selectable: true, OnTextSelection: onSelection, Style: core.Style{UserSelect: core.UserSelectText, Width: bodyWidth, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), MaxWidth: core.Pt(choose(user, core.Points(680), core.Points(820)))}, StyleFunc: func() core.Style {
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
		copyAction := s.copyButton(cx, "copy-message-"+m.ID, "", "ghost", func() string { return messageCopyText(get()) })
		stamp := dynamicText(cx, func() string {
			ts := get().Timestamp
			if ts == 0 {
				return "时间未知"
			}
			return s.localTime(time.UnixMilli(ts)).Format("15:04")
		}, 11, true)
		children := []core.Node{copyAction, stamp}
		margin := core.Edges{Left: -buttonHorizontalPadding}
		if user {
			retryAction := core.Show{When: func() bool { return get().Delivery == "failed" }, Then: func(cx *core.Scope) core.Node {
				retry := button(cx, "retry-message-"+m.ID, "", lucide.RotateCcw, "ghost", func() { s.retryOutgoing(m.ID) }).(core.View)
				retry.Label = "重试发送"
				retry.Tooltip = tooltipCard(cx, label(cx, "重试发送", 12, false))
				retry.Disabled = func() bool { return !s.canSubmitMessage() }
				return retry
			}}
			children = []core.Node{stamp, retryAction, copyAction}
			margin = core.Edges{Right: -buttonHorizontalPadding}
		}
		return core.View{TestID: "message-actions-" + m.ID, Style: core.Style{Height: core.Pt(32), Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Margin: margin}, StyleFunc: func() core.Style {
			visible := hover.Get() || s.narrowLayout() || get().Delivery == "failed"
			return core.Style{Opacity: core.Alpha(choose(visible, float32(1), float32(0))), PointerEvents: choose(visible, core.PointerEventsAuto, core.PointerEventsNone)}
		}, Children: children}
	}}
	if user {
		state := core.NewMemo(cx, func() string { return get().Delivery })
		delivery := core.Dynamic(func(cx *core.Scope) core.Node {
			var feedback core.Node
			switch state.Get() {
			case "failed":
				feedback = label(cx, "发送失败", 11, true)
			case "uncertain":
				feedback = label(cx, "发送结果待确认", 11, true)
			default:
				return nil
			}
			return core.View{TestID: "delivery-" + m.ID, Tooltip: tooltipCard(cx, dynamicText(cx, func() string { return get().DeliveryError }, 12, false)), Style: core.Style{JustifyContent: core.JustifyCenter}, Children: []core.Node{feedback}}
		})
		content = append(content, core.View{Style: core.Style{Direction: core.Row, Height: core.Pt(32), AlignItems: core.AlignCenter, Gap: 8}, Children: []core.Node{delivery, actions}})
	} else {
		content = append(content, actions)
	}
	return core.View{TestID: "message-" + m.ID, OnMouseEnter: func(core.MouseEvent) { hover.Set(true) }, OnMouseLeave: func(core.MouseEvent) { hover.Set(false) }, Style: core.Style{AlignItems: choose(user, core.AlignEnd, core.AlignStretch), Padding: core.Edges{Top: 10, Bottom: 10}, Width: core.Pct(100), MinWidth: core.Pt(0)}, Children: content}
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
	summary := core.NewMemo(cx, func() activitySummary { return summarizeActivity(get()) })
	title := func() string { return summary.Get().title }
	color := func() core.Color {
		if hover.Get() {
			return ui.Mix(palette(cx).mutedText, palette(cx).foreground, .65)
		}
		return palette(cx).mutedText
	}
	icon := core.Icon{SVGFunc: func() *core.SVG { return activityType(summary.Get().kind).icon() }, Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style { return core.Style{Color: color()} }}
	return core.View{TestID: "tool-group", Style: core.Style{Padding: core.Edges{Top: 10, Bottom: 10}, Gap: 8}, Children: []core.Node{core.View{TestID: "tool-group-toggle", Role: core.RoleButton, ShowsExpanded: true, Expanded: open.Get, LabelFunc: title, OnMouseEnter: func(core.MouseEvent) { hover.Set(true) }, OnMouseLeave: func(core.MouseEvent) { hover.Set(false) }, OnPress: func(core.PressEvent) { open.Set(!open.Get()) }, Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 9, Padding: core.Symmetric(8, 0), CornerRadius: 8}, StyleFunc: func() core.Style {
		return core.Style{Active: &core.Style{Opacity: core.Alpha(.65)}, FocusVisible: &core.Style{OutlineWidth: 2, OutlineColor: palette(cx).focus}}
	}, Children: []core.Node{icon, activityText(cx, title, 12, color, func() bool { return summary.Get().running && s.connected() }), core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node { return glyph(cx, lucide.ChevronUp, 12) }}}}, core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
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
				for _, a := range acts {
					title, d := str(a, "title"), str(a, "detail")
					kind := str(a, "kind")
					if (kind == "command" || kind == "execute") && d != "" {
						title = "运行命令"
					}
					parts = append(parts, row(glyph(cx, activityType(kind).icon, 13), label(cx, title, 12, true)))
					if d != "" {
						parts = append(parts, label(cx, d, 11, true))
					}
				}
				if len(parts) == 0 {
					parts = append(parts, label(cx, choose(str(t, "status") == "completed", "操作已完成", "正在执行…"), 12, true))
				}
				return core.View{Style: core.Style{Padding: core.Symmetric(6, 0), Gap: 4}, Children: parts}
			})
		}}
	}}}}
}
func (s *State) composer(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { s.read(); return s.sessionWriteAccess() == writeLocked }, Then: s.lockedComposer, Else: s.editableComposer}
}

func messageSubmitBehavior(cx *core.Scope) core.SubmitBehavior {
	return choose(isMobile(cx), core.SubmitBehaviorNewline, core.SubmitBehaviorSubmit)
}

func (s *State) editableComposer(cx *core.Scope) core.Node {
	return s.editableComposerLayout(cx, false)
}

func (s *State) editableComposerLayout(cx *core.Scope, centered bool) core.Node {
	s.watchComposerControls(cx)
	input := &core.Ref{}
	s.composerRef = input
	cx.Cleanup(func() {
		if s.composerRef == input {
			s.composerRef = nil
		}
	})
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
	inputHeight := core.NewSignal(cx, core.Points(56))
	running := func() bool { s.read(); return s.connected() && activeTurn(s.transcript) != nil }
	disabled := func() bool { s.read(); return !s.connected() || !s.draftReady() }
	compact := s.width.GetUntracked() < compactBreakpoint
	editing := core.NewSignal(cx, false)
	modelOpen := core.NewSignal(cx, false)
	expanded := core.NewMemo(cx, func() bool { return compact && (modelOpen.Get() || editing.Get() || s.draft.Get() != "") })
	activate := func() {
		if compact {
			editing.Set(true)
		}
	}
	beginEdit := func() {
		activate()
		s.beginDraftEdit()
	}
	field := editorInput{
		Ref: input, TestID: "chat-input", Label: "消息", Placeholder: "发送消息…",
		Disabled: func() bool { s.read(); return !s.draftReady() || s.bindingProject() },
		Value:    s.draft.Get, Multiline: true, NoAutoCorrect: true, SubmitBehavior: messageSubmitBehavior(cx),
		OnChange: func(text string) {
			if text != s.draft.GetUntracked() {
				activate()
			}
			s.changeDraft(text)
		},
		OnKeyPress: func(key string) {
			activate()
			if key != "Enter" {
				s.beginDraftEdit()
			}
		},
		OnCompositionChange: func(c core.Composition) {
			if c.Composing {
				beginEdit()
			}
		},
		OnSubmit: func(text string) { s.submitDraft(text, choose(running(), "steer", "send")) }, OnPaste: func(e core.PasteEvent) {
			beginEdit()
			if !isMobile(cx) {
				s.paste(cx, e)
			}
		}, OnContentSizeChange: func(size core.Size) { inputHeight.Set(max(56, size.Height+12)) }, Style: core.Style{FontSize: 14, LineHeight: 23}, StyleFunc: func() core.Style {
			height := min(168, inputHeight.Get())
			padding := core.Symmetric(10, 4)
			if compact {
				padding = core.Symmetric(0, 4)
				if !expanded.Get() {
					height = 23
				} else {
					s.read()
					height = min(max(40, inputHeight.Get()-12), compactEditorLimit(cx, 23, 7, len(s.uploads) > 0))
					padding = core.Symmetric(0, 9)
				}
			}
			return textInputStyle(cx).Merge(core.Style{Height: core.Pt(height), Padding: padding})
		}}
	attach := core.Show{When: func() bool { return s.agentCapability("imageInput") || s.agentCapability("fileInput") }, Then: func(cx *core.Scope) core.Node {
		v := labelledIconButton(cx, "attach-files", "添加附件", lucide.Plus, func() { s.chooseFiles(cx) }).(core.View)
		if compact {
			v.Style.Width, v.Style.Height = core.Pt(44), core.Pt(44)
			v.Style.Padding = core.All(0)
		}
		v.Disabled = disabled
		return v
	}}
	action := s.composerActionButton(cx, running)
	model := s.composerModelPicker(cx, running, modelOpen)
	var body core.Node
	if centered {
		styleStartEditor(cx, &field, core.NewSignal(cx, core.Points(46)))
	}
	if compact && !centered {
		// The first programmatic focus is for hardware keyboards. Only an
		// editing gesture, key or subsequent focus should expand the field.
		field.OnFocus = func() {
			if !passiveFocus {
				activate()
			}
			passiveFocus = false
		}
		body = s.compactComposerBody(cx, field, attach, model, action, editing, expanded.Get)
	} else {
		body = core.Group{field, core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10}, Children: []core.Node{attach, s.composerSettingsRow(cx), spacer(), model, action}}}
	}
	inset := choose(compact, core.Points(10), 18)
	container := core.Style{AlignItems: core.AlignCenter, Padding: core.Edges{Top: 6, Left: inset, Right: inset, Bottom: inset}}
	if centered {
		container = core.Style{Width: core.Pct(100), MaxWidth: core.Pt(startComposerWidth), MinWidth: core.Pt(0)}
	}
	cardContent := []core.Node{core.Show{When: func() bool { s.read(); return len(s.uploads) > 0 }, Then: func(cx *core.Scope) core.Node { return s.uploadPreviews(cx) }}, body}
	var card core.View
	if centered {
		card = startComposerCard(cx, "composer-card", cardContent...)
	} else {
		card = core.View{TestID: "composer-card", Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(860), Padding: choose(compact, core.Symmetric(3, 5), core.All(12)), CornerRadius: choose(compact, core.Points(25), 18), BorderWidth: 1, Gap: choose(compact, core.Points(4), 10)}, StyleFunc: func() core.Style {
			c := palette(cx)
			return core.Style{Background: c.elevated, BorderColor: c.border, Color: c.foreground, Shadows: []core.BoxShadow{{Offset: core.Point{Y: 5}, Blur: 20, Color: core.RGB(0x000000).Faded(choose(cx.Dark(), float32(.18), float32(.07)))}}}
		}, Children: cardContent}
	}
	return core.View{TestID: entryID, Style: container, Children: []core.Node{core.Show{When: s.errorAtComposer, Then: func(cx *core.Scope) core.Node { return s.errorOverlay(cx, true) }}, s.messageQueueView(cx), core.Show{When: func() bool { s.read(); return s.draftSaveFailed }, Then: func(cx *core.Scope) core.Node {
		return button(cx, "retry-save-draft", "重试保存草稿", lucide.RotateCcw, "ghost", func() { s.draftSaveFailed = false; s.draftWriter.retry(); s.changed() })
	}}, core.Show{When: func() bool { s.read(); return s.draftLoads[s.key()] == "failed" }, Then: func(cx *core.Scope) core.Node {
		return button(cx, "retry-draft", "重试恢复草稿", lucide.RotateCcw, "ghost", func() { s.loadDraft(); s.changed() })
	}}, card}}
}

func (s *State) composerActionButton(cx *core.Scope, running func() bool) core.Node {
	stop := core.NewMemo(cx, func() bool { return s.canInterrupt() && !s.hasDraftContent() })
	busy := func() bool { return s.pendingSend() != "" }
	disabled := func() bool { return !stop.Get() && !s.canSend() }
	iconColor := func() core.Color {
		c := palette(cx)
		if conversationGlass(cx) {
			return c.foreground
		}
		return c.background
	}
	label := func() string {
		switch s.pendingSend() {
		case "interrupt":
			return "正在停止生成"
		case "":
			return choose(stop.Get(), "停止生成", "发送消息")
		default:
			return "正在发送"
		}
	}
	reason := func() string {
		if disabled() && !busy() && s.hasDraftContent() {
			return s.sendBlockedReason(cx)
		}
		return ""
	}
	return core.View{TestID: "send-message", Role: core.RoleButton, LabelFunc: label, AccessibilityDescriptionFunc: reason,
		Tooltip: tooltipCard(cx, dynamicText(cx, func() string {
			if text := reason(); text != "" {
				return text
			}
			return label()
		}, 12, false)), Busy: busy, Disabled: disabled,
		OnPress: func(core.PressEvent) {
			if stop.Get() {
				s.send("interrupt")
				return
			}
			s.send(choose(running(), "steer", "send"))
		},
		Style: core.Style{Width: core.Pt(36), Height: core.Pt(36), CornerRadius: 18, FlexShrink: core.Shrink(0), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
		StyleFunc: func() core.Style {
			if conversationGlass(cx) {
				st := pressStyle(cx)
				st.GlassEffect, st.Color = core.GlassRegular, iconColor()
				st.GlassInteractive = !disabled() && !busy()
				if !busy() && disabled() {
					st.Color = palette(cx).mutedText.Faded(.65)
				}
				return st
			}
			st := filledButtonStyle(cx)
			if !busy() && disabled() {
				st.Opacity = core.Alpha(.35)
			}
			return st
		},
		Children: []core.Node{core.Show{When: busy, Then: func(cx *core.Scope) core.Node {
			return ui.Spinner{TestID: "send-loading", LabelFunc: label, Variant: ui.SpinnerSpokes, Size: 18, Tint: iconColor}
		}, Else: func(cx *core.Scope) core.Node {
			return core.Show{When: stop.Get, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: core.Style{Width: core.Pt(11), Height: core.Pt(11), CornerRadius: 2}, StyleFunc: func() core.Style { return core.Style{Background: iconColor()} }}
			}, Else: func(cx *core.Scope) core.Node {
				return core.Icon{SVG: lucide.ArrowUp(), Style: core.Style{Width: core.Pt(16), Height: core.Pt(16)}}
			}}
		}}},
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
	if flag(params, "input") {
		value := core.NewSignal(cx, str(params, "value"))
		buttons = append(buttons, editorInput{TestID: "approval-input-" + str(a, "id"), Label: "Agent 请求的内容", Value: value.Get, OnChange: value.Set, Multiline: true, Style: core.Style{MinHeight: core.Pt(72), MaxHeight: core.Pt(180)}, StyleFunc: func() core.Style { return textInputStyle(cx) }}, button(cx, "approval-submit-"+str(a, "id"), "提交", nil, "primary", func() { s.answerApproval(a, value.Get()) }))
	}
	if len(buttons) == 0 {
		buttons = []core.Node{button(cx, "approve-"+str(a, "id"), "允许", nil, "primary", func() { s.decision(a, "accept") }), button(cx, "deny-"+str(a, "id"), "拒绝", nil, "outline", func() { s.decision(a, "decline") })}
	}
	for i, node := range buttons {
		if v, ok := node.(core.View); ok {
			v.Disabled = func() bool { return !s.canWriteSession() || s.actionPending(s.approvalKey(a)) }
			buttons[i] = v
		}
	}
	buttons = append(buttons, core.Show{When: func() bool { return s.actionPending(s.approvalKey(a)) }, Then: func(cx *core.Scope) core.Node {
		return row(actionSpinner(cx, "approval-loading-"+str(a, "id"), "正在提交授权", false, 16), label(cx, "正在提交…", 12, true))
	}})
	title := str(params, "title")
	if title == "" {
		title = str(a, "method")
	}
	return s.messageInset(cx, card(cx, label(cx, "Agent 请求授权", 14, false), label(cx, title, 12, true), core.View{Style: core.Style{Gap: 8}, Children: buttons}))
}

func (s *State) workspaceSurface(cx *core.Scope) core.Style {
	return core.Style{Background: palette(cx).background}
}
