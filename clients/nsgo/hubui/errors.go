package hubui

import (
	"context"
	"errors"
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func operationErrorText(l locales.Messages, raw string, failure *sessionOperationError) (title, description string) {
	help := sessionAccessHelp(l, raw, failure)
	if help.Title != "" {
		return help.Title, help.Description
	}
	title, description = l.OperationIncomplete(), raw
	if strings.Contains(strings.ToLower(raw), "deadline exceeded") || failure != nil && errors.Is(failure, context.DeadlineExceeded) {
		description = l.OperationTimeoutHint()
	} else if transportError(errors.New(raw)) {
		description = l.OperationNetworkHint()
	} else if r := []rune(description); len(r) > 120 {
		description = string(r[:120]) + "…"
	}
	return
}

// Keep the failed operation's context: the user can switch sessions while RPC runs.
type sessionOperationError struct {
	cause                                             error
	target, device, provider, session, source, method string
}

func (e *sessionOperationError) Error() string { return e.cause.Error() }
func (e *sessionOperationError) Unwrap() error { return e.cause }

type accessHelp struct {
	Title, Description string
	Steps              []string
}

func sessionAccessHelp(l locales.Messages, raw string, failure *sessionOperationError) accessHelp {
	if failure == nil || failure.Error() != raw || failure.method != "send" && failure.method != "steer" || control.ErrorCode(failure) != provider.WriterConflict {
		return accessHelp{}
	}
	h := accessHelp{Title: l.CodexLockedTitle(), Description: l.CodexLockedDescription()}
	where := l.CodexLockedHostDefault()
	if failure.device != "" {
		where = l.CodexLockedHostNamed(failure.device)
	}
	h.Steps = []string{
		l.CodexLockedStep1(where),
		l.CodexLockedStep2(),
		l.CodexLockedStep3(),
	}
	return h
}

// Hiding a composer (e.g. under a dialog) must not promote its error to a
// workspace notification.
func (s *State) hasSessionError() bool {
	return s.error != "" && s.failure != nil && s.failure.Error() == s.error
}

func (s *State) errorAtComposer() bool {
	s.read()
	if !s.hasSessionError() || s.dialog.Get() != "" || s.hostAuthorization.Get() != "" {
		return false
	}
	f := s.failure
	return s.conversationVisible() && f.target == s.target && f.provider == str(s.selected, "providerId") && f.session == str(s.selected, "id")
}

func (s *State) errorOverlay(cx *core.Scope, composer bool) core.Node {
	if composer {
		style := core.Style{Position: core.Absolute, Left: core.Pt(18), Right: core.Pt(18), Bottom: core.Pct(100), Margin: core.Edges{Bottom: 8}, AlignItems: core.AlignCenter, ZIndex: 50}
		return core.View{TestID: "error-overlay", PointerEvents: core.PointerEventsBoxNone, Style: style, Children: []core.Node{s.errorCard(cx)}}
	}
	style := topFeedbackStyle()
	return core.Overlay{TestID: "error-overlay", Topmost: true, PointerEvents: core.PointerEventsBoxNone, Style: style, Children: []core.Node{s.errorCard(cx)}}
}

func (s *State) errorCard(cx *core.Scope) core.Node {
	message := core.NewMemo(cx, func() string { s.read(); return s.error })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		l := locales.For(cx)
		raw := message.Get()
		help := sessionAccessHelp(l, raw, s.failure)
		title, description := operationErrorText(l, raw, s.failure)
		if f := s.failure; f != nil && f.Error() == raw {
			if code := control.ErrorCode(f); provider.FailureMessage(code) != "" {
				description = turnFailureText(l, code, f.provider)
			}
		}
		expanded := core.NewSignal(cx, false)
		heading := label(cx, title, 13, false)
		heading.Style.FontWeight = core.FontWeightSemibold
		actions := []core.Node{}
		if f := s.failure; f != nil && f.Error() == raw && f.target == s.target && f.session == str(s.selected, "id") && f.provider == str(s.selected, "providerId") {
			if f.target != control.LocalTarget && !s.connected() {
				actions = append(actions, labelledIconButton(cx, "error-reconnect", l.ErrorReconnect(), lucide.Plug, func() { s.reconnectDevice(f.target) }))
			} else if f.method == "send" || f.method == "steer" {
				actions = append(actions, labelledIconButton(cx, "error-sync", l.ErrorResync(), lucide.RefreshCw, func() {
					if f.target == s.target && f.session == str(s.selected, "id") && f.provider == str(s.selected, "providerId") {
						s.error = ""
						s.failure = nil
						if w := s.stream; w != nil && w.current() {
							w.refreshSnapshot()
						} else {
							s.startSessionWatch()
						}
						s.changed()
					}
				}))
			}
		}
		if help.Title != "" {
			actions = append(actions, button(cx, "session-access-help", l.ErrorViewSteps(), nil, "outline", func() { s.dialog.Set("session-access-help") }))
		}
		if description != raw {
			actions = append(actions, button(cx, "session-error-details", l.ErrorDetails(), nil, "ghost", func() { expanded.Set(!expanded.GetUntracked()) }))
		}
		return core.View{TestID: "error-banner", Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(520), Padding: core.All(14), Gap: 8, CornerRadius: 12, BorderWidth: 1, Shadows: []core.BoxShadow{{Offset: core.Point{Y: 6}, Blur: 24, Color: core.RGBA(0x000000, .16)}}}, StyleFunc: func() core.Style {
			p := palette(cx)
			return core.Style{Background: p.background, BorderColor: core.RGBA(0xf59e0b, .45), Color: p.foreground}
		}, Children: []core.Node{
			row(glyph(cx, lucide.CircleAlert, 18), core.View{Style: fill, Children: []core.Node{heading}}, labelledIconButton(cx, "dismiss-error", l.DismissNotice(), lucide.X, func() { s.error = ""; s.failure = nil; s.changed() })),
			label(cx, description, 12, true),
			core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6}, Children: actions},
			core.Show{When: expanded.Get, Then: func(cx *core.Scope) core.Node {
				t := label(cx, raw, 11, true)
				t.TestID = "session-error-raw"
				t.Selectable = core.SelectableOn
				return core.Scroll{Style: core.Style{MaxHeight: core.Pt(120)}, Children: []core.Node{t}}
			}},
		}}
	})
}
