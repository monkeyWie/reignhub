package hubui

import (
	"cmp"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/nsgo-dev/nsgo/core"
)

// A task stores the initiating controller's route. Resolve it on the UI
// thread when reading the link: host.info and the paired device directory
// can arrive after the initial watch snapshot, without another task event.
func (s *State) delegationTarget(link Object) string {
	source, target := str(link, "parentTarget"), str(link, "target")
	if source == "" || source == control.LocalTarget {
		return target
	}
	if target == control.LocalTarget {
		return source
	}
	// Pairing revisions are local to each controller. Match the entire
	// service and host identity, never a display name or connection code.
	service, peer, ok := strings.Cut(target, "|")
	host, _, _ := strings.Cut(peer, "|")
	if ok && service != "" && host != "" {
		if service == strings.TrimRight(str(s.host, "serviceUrl"), "/") && host == str(s.host, "deviceId") {
			return control.LocalTarget
		}
		for _, d := range s.devices {
			if service == str(d, "service") && host == str(d, "host") {
				return str(d, "id")
			}
		}
	}
	return target
}

func (s *State) delegationDeviceName(target string) string {
	if target == control.LocalTarget {
		return s.localDeviceName(s.cx)
	}
	if d := s.networkDevice(target); d != nil {
		return deviceName(d)
	}
	return s.messages().DeviceDisconnected()
}

func (s *State) linkedSession(l Object, parent bool) Object {
	if parent {
		device := str(l, "parentTarget")
		if device == "" {
			device = control.LocalTarget
		}
		return Object{"deviceId": device, "providerId": str(l, "parentAgent"), "id": str(l, "parentSession")}
	}
	return Object{"deviceId": s.delegationTarget(l), "providerId": str(l, "agent"), "id": str(l, "session")}
}

// Replace the complete snapshot so one finished child never clears an
// active sibling. Local events take precedence over cached directory data.
func (s *State) setDelegationLinks(links []Object) {
	s.delegationLinks = links
	parents := make(map[string]bool)
	for _, l := range links {
		if flag(l, "active") && str(l, "parentSession") != "" {
			parents[sessionIdentity(s.linkedSession(l, true))] = true
		}
	}
	s.delegationParents = parents
	// List rows can be recycled while reading history or visiting a child.
	// Retain the disclosure only while the workflow still belongs to this host.
	if len(s.workflowOpen) > 0 {
		stillOpen := make(map[string]bool)
		for _, l := range links {
			if id := str(l, "workflow"); id != "" {
				key := sessionIdentity(s.linkedSession(l, true)) + "\x00" + id
				if s.workflowOpen[key] {
					stillOpen[key] = true
				}
			}
		}
		s.workflowOpen = stillOpen
	}
}

// A generated ZCode scratch directory has no verified parent. Keep it
// searchable, but do not promote the directory's random ID to a project.
var zcodeScratchPath = regexp.MustCompile(`(?i)/\.zcode/workspace/[0-9]{13}-[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}/?$`)

func zcodeScratchSession(ss Object) bool {
	return str(ss, "providerId") == "zcode" && !flag(ss, "projectAssigned") && str(object(ss["project"]), "id") == "" &&
		zcodeScratchPath.MatchString(strings.ReplaceAll(str(ss, "cwd"), "\\", "/"))
}

func (s *State) delegatedChildren() map[string]bool {
	if strings.TrimSpace(s.sessionSearch) != "" || s.filters.count() != 0 {
		return nil
	}
	// A link identifies the child even if the host page is stale or the
	// original task stopped following its turn after additional input.
	children := make(map[string]bool)
	for _, l := range s.delegationLinks {
		if str(l, "parentSession") != "" && str(l, "session") != "" {
			children[sessionIdentity(s.linkedSession(l, false))] = true
		}
	}
	return children
}

func taskCaption(cx *core.Scope, state string) string {
	m := locales.For(cx)
	switch state {
	case "unknown":
		return ""
	case "queued":
		return m.WorkflowWaiting()
	case "preparing":
		return m.WorkflowStarting()
	case "blocked":
		return m.WorkflowBlocked()
	case "unsent":
		return m.WorkflowUnsent()
	case "stopping":
		return m.WorkflowStopping()
	case "needsApproval":
		return m.DelegateApproval()
	case "failed":
		return m.DelegateFailed()
	case "interrupted", "cancelled":
		return m.DelegateStopped()
	case "unconfirmed":
		return m.DelegateUnknown()
	case "reconnecting":
		return m.DelegateReconnecting()
	case "completed":
		return m.DelegateComplete()
	}
	return m.DelegateWorking()
}

type delegationCard struct {
	workflowNode
	id, target, agent, session, name, device, status, state, model, effort, profile string
	parent                                                                          bool
}

func (s *State) activityTurns() map[string]bool {
	if s.selected == nil {
		return nil
	}
	selected := sessionIdentity(s.selected)
	turns := map[string]bool{}
	for key := range s.deviceCards {
		if key.session == selected {
			turns[key.turn] = true
		}
	}
	for _, l := range s.delegationLinks {
		if state := str(l, "state"); str(l, "workflow") == "" && (state == "preparing" || state == "unsent") {
			continue
		}
		if turn := str(l, "parentTurn"); turn != "" && selected == sessionIdentity(s.linkedSession(l, true)) {
			turns[turn] = true
		}
	}
	return turns
}

// Project only onto the initiating turn, never onto a later page of history.
func (s *State) insertActivityRows() {
	turns := s.activityTurns()
	if len(turns) == 0 {
		return
	}
	rows := make([]Message, 0, len(s.messageRows)+len(turns))
	for i, m := range s.messageRows {
		rows = append(rows, m)
		if turns[m.Turn] && (i+1 == len(s.messageRows) || s.messageRows[i+1].Turn != m.Turn) {
			rows = append(rows, Message{ID: "delegation:" + m.Turn, Role: "delegation", Turn: m.Turn})
			delete(turns, m.Turn)
		}
	}
	s.messageRows = rows
}

func (s *State) delegationCards(cx *core.Scope, turn string) []delegationCard {
	s.read()
	if len(s.delegationLinks) == 0 || s.selected == nil {
		return nil
	}
	var cards []delegationCard
	selected := sessionIdentity(s.selected)
	for _, link := range s.delegationLinks {
		// A workflow advertises all stages before any child session exists.
		state := str(link, "state")
		if str(link, "parentSession") == "" || str(link, "workflow") == "" && (state == "preparing" || state == "unsent") {
			continue
		}
		parent := str(link, "session") != "" && selected == sessionIdentity(s.linkedSession(link, false))
		if parent != (turn == "") || !parent && (str(link, "parentTurn") != turn || selected != sessionIdentity(s.linkedSession(link, true))) {
			continue
		}
		ref := s.linkedSession(link, parent)
		target, agent := str(ref, "deviceId"), str(ref, "providerId")
		// After a follow-up the link stops tracking the original turn.
		// Use the child's directory activity for presentation only.
		if !parent && state == "changed" {
			activity := s.sessionActivity[sessionIdentity(ref)]
			if activity == "" {
				// A cold directory can have a final summary before the live
				// activity index is populated. Never revive cached running work.
				for _, ss := range s.sessions {
					if str(ss, "id") == str(ref, "id") && str(ss, "deviceId") == target && str(ss, "providerId") == agent {
						if !sessionRunning(ss) {
							activity = strings.ToLower(str(ss, "status"))
						}
						break
					}
				}
			}
			switch activity {
			case "idle", "completed":
				state = "completed"
			case "failed", "systemerror":
				state = "failed"
			case "interrupted":
				state = "interrupted"
			case "running":
				state = "running"
			default:
				state = "unknown"
			}
		}
		caption := taskCaption(cx, state)
		if parent {
			caption = locales.For(cx).DelegateParent()
		}
		card := delegationCard{id: str(link, "id"), target: target, agent: agent, session: str(ref, "id"), name: s.providerName(target, agent), device: s.delegationDeviceName(target), status: caption, state: state, parent: parent}
		if !parent {
			card.workflowNode = workflowMetadata(link)
			card.profile = str(link, "profileName")
			card.model = (provider.Model{ID: str(link, "model"), Name: str(link, "modelName")}).DisplayName()
			if level := str(link, "effort"); level != "" {
				card.effort = effortLabel(locales.For(cx), level, level, level)
			}
		}
		cards = append(cards, card)
	}
	return cards
}

func (s *State) openDelegation(card delegationCard) {
	if card.session == "" {
		return
	}
	if s.networkDevice(card.target) == nil {
		// Another controller's route cannot open a session on this device.
		s.dialog.Set("devices")
		return
	}
	for _, ss := range s.sessions {
		if str(ss, "deviceId") == card.target && str(ss, "providerId") == card.agent && str(ss, "id") == card.session {
			s.selectSession(ss)
			return
		}
	}
	// Creation and the first lifecycle event can precede directory sync.
	s.selectSession(Object{"id": card.session, "deviceId": card.target, "providerId": card.agent, "title": card.name})
}

func (s *State) activityBar(cx *core.Scope, turn string) core.Node {
	cards := core.NewMemoFunc(cx, func() []delegationCard { return s.delegationCards(cx, turn) }, slices.Equal[[]delegationCard])
	devices := core.NewMemoFunc(cx, func() []deviceLinkCard {
		s.read()
		if turn == "" || s.selected == nil {
			return nil
		}
		return s.deviceCards[activityTurn{sessionIdentity(s.selected), turn}]
	}, func(a, b []deviceLinkCard) bool { return reflect.DeepEqual(a, b) })
	visible := core.NewMemo(cx, func() bool { return len(cards.Get()) > 0 || len(devices.Get()) > 0 })
	return core.Show{When: visible.Get, Then: func(cx *core.Scope) core.Node {
		items := core.Each(func() []workflowGroup { return groupDelegations(cards.Get()) }, func(g workflowGroup) string { return g.key }, func(cx *core.Scope, get func() workflowGroup, _ func() int) core.Node {
			standalone := core.NewMemo(cx, func() bool { return len(get().cards) == 1 })
			return core.Show{When: standalone.Get, Then: func(cx *core.Scope) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node { return s.singleDelegation(cx, get().cards[0]) })
			}, Else: func(cx *core.Scope) core.Node { return s.workflowPanel(cx, get) }}
		})
		return core.View{Style: core.Style{AlignItems: core.AlignCenter, FlexShrink: core.NoShrink}, StyleFunc: func() core.Style {
			s.read()
			inset := composerInset(s.narrowLayout() && s.sessionWriteAccess() != writeLocked)
			return core.Style{Padding: core.Symmetric(2, inset)}
		}, Children: []core.Node{
			core.View{TestID: "delegation-bar-" + turn, Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8, AlignItems: core.AlignStart, Padding: core.Symmetric(2, 0), Width: core.Pct(100), MaxWidth: core.Pt(composerMaxWidth)}, Children: []core.Node{items,
				core.Each(devices.Get, func(c deviceLinkCard) deviceCardKey { return c.key }, func(cx *core.Scope, get func() deviceLinkCard, _ func() int) core.Node {
					return s.deviceLinkPanel(cx, get)
				})}},
		}}
	}}
}

// Expandable cards frame their header and details together. Standalone headers
// include the same border in their own height.
const (
	activityCardHeight core.Points = 52
	activityIconSize   core.Points = 20
)

var activityHeader = core.Style{
	Direction: core.Row, AlignItems: core.AlignCenter, Gap: 9, Padding: core.Symmetric(5, 11),
	CornerRadius: 11, MinHeight: core.Pt(activityCardHeight - 2),
}

var activityCard = activityHeader.Merge(core.Style{
	CornerRadius: 12, BorderWidth: 1, MinHeight: core.Pt(activityCardHeight), FlexShrink: core.Shrink(1),
})

func activityPressStyle(cx *core.Scope) core.Style {
	style := pressStyle(cx)
	// Keep the focus ring inside the scroll viewport.
	style.FocusVisible.OutlineOffset = -style.FocusVisible.OutlineWidth
	return style
}

func activityCardStyle(cx *core.Scope) core.Style {
	style := activityPressStyle(cx)
	p := palette(cx)
	style.BorderColor, style.Background = p.border, p.elevated
	return style
}

// Only the header toggles disclosure. Actions in the body keep their own targets.
func activityPanel(cx *core.Scope, id string, width func() core.Length, header core.View, details func(*core.Scope) core.Node) core.View {
	header.Role, header.ShowsExpanded = core.RoleButton, true
	header.Style = activityHeader
	header.StyleFunc = func() core.Style { return activityPressStyle(cx) }
	return core.View{TestID: id, Style: core.Style{MaxWidth: core.Pct(100), AlignSelf: core.AlignStart, CornerRadius: 12, BorderWidth: 1},
		StyleFunc: func() core.Style {
			p := palette(cx)
			return core.Style{Width: width(), BorderColor: p.border, Background: p.elevated}
		}, Children: []core.Node{header, core.Show{When: header.Expanded, Then: func(cx *core.Scope) core.Node {
			return core.View{Children: []core.Node{
				core.View{Style: core.Style{Padding: core.Symmetric(0, 11)}, Children: []core.Node{sectionDivider(cx)}},
				details(cx),
			}}
		}}}}
}

func activityTitle(lines ...core.Node) core.View {
	return core.View{Style: core.Style{Gap: 2, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: lines}
}

func (s *State) activityStatus(cx *core.Scope, card delegationCard, caption func() string) core.View {
	status := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, FlexShrink: core.NoShrink},
		Children: []core.Node{s.delegationBadge(cx, card)}}
	if card.parent || card.state != "completed" {
		status.Children = append(status.Children, singleLine(cx, caption, 12, true))
	}
	return status
}

func (s *State) assignmentName(cx *core.Scope, c delegationCard, compact bool) core.Node {
	icon := s.hostGlyph(cx, c.target, 12)
	icon.StyleFunc = func() core.Style { return core.Style{Color: palette(cx).mutedText} }
	name := singleLine(cx, func() string { return cmp.Or(c.profile, c.device) }, choose[core.Points](compact, 11, 13), compact)
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, MinWidth: core.Pt(0)}, Children: []core.Node{icon, name}}
}

func assignmentModel(cx *core.Scope, c delegationCard) core.Node {
	var items []core.Node
	if c.model != "" {
		items = append(items, singleLine(cx, func() string { return c.model }, 11, true))
	}
	if c.effort != "" {
		if c.model != "" {
			items = append(items, label(cx, "·", 11, true))
		}
		level := singleLine(cx, func() string { return c.effort }, 11, true)
		level.Style.FlexShrink = core.NoShrink
		level.Style.MaxWidth = core.Pct(45)
		items = append(items, level)
	}
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, MinWidth: core.Pt(0)}, Children: items}
}

func (s *State) singleDelegation(cx *core.Scope, card delegationCard) core.Node {
	title := activityTitle(s.assignmentName(cx, card, false))
	description := strings.Join(slices.DeleteFunc([]string{card.profile, card.name, card.device, card.model, card.effort}, func(v string) bool { return v == "" }), " · ")
	if card.model != "" || card.effort != "" {
		title.Children = append(title.Children, assignmentModel(cx, card))
	}
	view := core.View{TestID: "delegation-" + card.id, Tooltip: tooltipCard(cx, label(cx, description, 12, false)), Role: core.RoleButton, Label: description + choose(card.status != "", " · "+card.status, ""),
		OnPress:   func(core.PressEvent) { s.openDelegation(card) },
		Style:     activityCard.Merge(core.Style{MaxWidth: core.Pt(choose[core.Points](card.profile != "", 324, 268))}),
		StyleFunc: func() core.Style { return activityCardStyle(cx) },
		Children:  []core.Node{agentGlyph(cx, card.agent, activityIconSize), title}}
	if card.status != "" {
		view.Children = append(view.Children, s.activityStatus(cx, card, func() string { return card.status }))
	}

	if card.session == "" {
		view.Role = core.RoleGroup
		view.OnPress = nil
		view.StyleFunc = func() core.Style {
			return core.Style{BorderColor: palette(cx).border, Background: palette(cx).elevated}
		}
	}
	return view
}
