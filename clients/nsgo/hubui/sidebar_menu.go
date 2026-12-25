package hubui

import (
	"context"
	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/monkeyWie/reignhub/internal/device"
	"net/url"
	"strings"
	"time"

	"github.com/clipperhouse/uax29/v2/graphemes"
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

// All trailing sidebar actions share the title-bar button's center line.
func sidebarIconButton(cx *core.Scope, id, title string, icon func() *core.SVG, action func()) core.View {
	v := labelledIconButton(cx, id, title, icon, action).(core.View)
	v.Style.Width, v.Style.Height, v.Style.MinHeight, v.Style.Padding = core.Pt(sidebarActionWidth), core.Pt(36), core.Pt(36), core.All(8)
	if !cx.Env().Desktop() {
		v.Style.Height, v.Style.MinHeight = core.Pt(44), core.Pt(44)
	}
	return v
}

func (s *State) accountName() string {
	s.read()
	if !flag(s.accountStatus, "linked") {
		return ""
	}
	user := object(s.accountStatus["user"])
	for _, key := range []string{"name", "email"} {
		if value := strings.TrimSpace(str(user, key)); value != "" {
			return value
		}
	}
	return ""
}

func (s *State) accountInitial() string {
	initial := graphemes.FromString(s.accountName())
	if initial.Next() {
		return strings.ToUpper(initial.Value())
	}
	return ""
}

func (s *State) accountAvatar(cx *core.Scope, size core.Points) core.Node {
	return core.View{TestID: "account-avatar", Style: core.Style{Width: core.Pt(size), Height: core.Pt(size), CornerRadius: size / 2, FlexShrink: core.Shrink(0), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
		StyleFunc: func() core.Style { return core.Style{Background: palette(cx).selected} },
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			if initial := s.accountInitial(); initial != "" {
				return label(cx, initial, size/2, false)
			}
			return glyph(cx, lucide.User, size/2)
		})},
	}
}

func (s *State) accountEndpoint() (prefix, origin string) {
	if s.api.CanHost() {
		origin = str(s.host, "serviceUrl")
		if origin == "" {
			origin = serviceOrigin()
		}
		return "host.account.", origin
	}
	origin, _ = s.cx.Storage().GetItem("account-service")
	if origin == "" {
		origin = serviceOrigin()
	}
	return "client.account.", origin
}

func controllerServiceURL(raw string) string {
	origin := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return ""
	}
	return origin
}

func (s *State) saveControllerService(origin string) bool {
	if origin == "" || s.api.CanHost() {
		return false
	}
	if _, current := s.accountEndpoint(); current == origin {
		return true
	}
	if err := s.cx.Storage().SetItem("account-service", origin); err != nil {
		s.error = err.Error()
		s.changed()
		return false
	}
	// Approvals and account directories belong to the service that issued them.
	s.stopAccountWatch()
	s.accountGeneration++
	s.accountLogin, s.accountStatus = nil, Object{"linked": false}
	s.applyAccountDirectory(origin, nil)
	s.changed()
	s.refreshAccountStatus()
	return true
}

func (s *State) didSignIn(origin, email string) {
	s.stopAccountWatch()
	s.accountGeneration++
	s.accountLogin = nil
	s.accountStatus = Object{"linked": true, "user": Object{"email": email}}
	if !s.api.CanHost() {
		if err := s.cx.Storage().SetItem("account-service", strings.TrimRight(strings.TrimSpace(origin), "/")); err != nil {
			s.error = err.Error()
		}
	}
	s.changed()
	s.refreshAccountStatus()
}

func (s *State) signOut(done func()) {
	prefix, origin := s.accountEndpoint()
	s.call("account-logout", prefix+"logout", Object{"service": origin, "name": s.clientName}, func(any) {
		s.stopAccountWatch()
		s.accountGeneration++
		s.accountLogin, s.accountStatus = nil, Object{"linked": false}
		if err := s.cx.Storage().SetItem("account-signed-out:"+origin, "1"); err != nil {
			s.error = err.Error()
		}
		s.applyAccountDirectory(origin, nil)
		done()
	})
}

func (s *State) refreshAccountStatus() {
	if s.accountStatusLoading {
		s.accountRefreshPending = true
		return
	}
	if s.ctx.Err() != nil {
		return
	}
	prefix, origin := s.accountEndpoint()
	// An unlinked controller may have manual pairings. Those credentials
	// don't imply an account, even when the pairing service is the default.
	if !s.api.CanHost() && s.accountLogin == nil && !flag(s.accountStatus, "linked") {
		service, _ := s.cx.Storage().GetItem("account-service")
		_, signedOut := s.cx.Storage().GetItem("account-signed-out:" + origin)
		if service == "" || signedOut {
			s.accountStatus = Object{"linked": false}
			s.accountChecked = time.Now()
			return
		}
	}
	s.accountStatusLoading = true
	s.changed()
	s.accountChecked = time.Now()
	generation := s.accountGeneration
	requestedOrigin := origin
	params := Object{"service": origin, "name": s.clientName}
	go func() {
		v, err := s.api.Call(s.ctx, prefix+"status", params, "", nil)
		var directory []Object
		if err == nil && flag(object(v), "linked") {
			directory = objects(object(v)["devices"])
			if service := str(object(v), "service"); service != "" {
				origin = service
			}
		}
		s.cx.Post(func() {
			s.accountStatusLoading = false
			defer s.changed()
			if s.accountRefreshPending {
				s.accountRefreshPending = false
				defer s.refreshAccountStatus()
			}
			if s.ctx.Err() == nil && generation == s.accountGeneration {
				if _, current := s.accountEndpoint(); current != requestedOrigin {
					return
				}
				if err != nil {
					s.accountReadFailures++
					return
				}
				s.accountReadFailures = 0
				s.accountStatus = object(v)
				if flag(s.accountStatus, "linked") {
					if _, hidden := s.cx.Storage().GetItem("account-signed-out:" + origin); hidden {
						s.cx.Storage().RemoveItem("account-signed-out:" + origin)
					}
					s.accountLogin = nil
				}
				s.applyAccountDirectory(origin, directory)
				s.syncAccountWatch(prefix, origin)
			}
		})
	}()
}

func (s *State) stopAccountWatch() {
	if s.accountWatchCancel != nil {
		s.accountWatchCancel()
		s.accountWatchCancel = nil
	}
	s.accountWatchOrigin = ""
	s.accountWatchReady = false
}

func (s *State) syncAccountWatch(prefix, origin string) {
	if !flag(s.accountStatus, "linked") {
		s.stopAccountWatch()
		return
	}
	if s.accountWatchOrigin == origin {
		return
	}
	s.stopAccountWatch()
	ctx, cancel := context.WithCancel(s.ctx)
	s.accountWatchCancel, s.accountWatchOrigin = cancel, origin
	params := Object{"service": origin, "name": s.clientName}
	go func() {
		delay := time.Second
		for ctx.Err() == nil {
			connected := false
			watch := device.WithAccountChange(ctx, func(event string) {
				connected = true
				s.cx.Post(func() {
					if ctx.Err() == nil {
						s.accountWatchReady = true
						if host, online := strings.CutPrefix(event, "online:"); online {
							s.accountHostOnline(origin, host)
							return
						}
						s.refreshAccountStatus()
					}
				})
			})
			_, _ = s.api.Call(watch, prefix+"watch", params, "", nil)
			if ctx.Err() != nil {
				return
			}
			s.cx.Post(func() {
				if ctx.Err() == nil {
					s.accountWatchReady = false
				}
			})
			if connected {
				delay = time.Second
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(connectivity.RetryJitter(delay)):
			}
			delay = min(5*time.Minute, 2*delay)
		}
	}()
}

func (s *State) accountRefreshInterval() time.Duration {
	if s.accountReadFailures > 0 {
		return min(10*time.Minute, 5*time.Second<<min(s.accountReadFailures-1, 7))
	}
	if s.accountWatchReady {
		return 6 * time.Hour
	}
	return 30 * time.Second
}

func (s *State) sidebarMenu(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	action := func(id, text string, icon func() *core.SVG, f func()) core.Node {
		v := button(cx, id, text, icon, "ghost", func() { open.Set(false); f() }).(core.View)
		v.Style.JustifyContent = core.JustifyStart
		return v
	}
	msg := locales.For(cx)
	refresh := s.refreshSessionsButton(cx).(core.View)
	refresh.Style.JustifyContent = core.JustifyStart
	refresh.Children = append(refresh.Children, label(cx, msg.SidebarRefreshSessions(), 13, false))
	linked := core.NewMemo(cx, func() bool { s.read(); return flag(s.accountStatus, "linked") })
	menuLabel := func() string {
		if name := s.accountName(); name != "" {
			return name + " · " + msg.AccountMenu()
		}
		return msg.AccountMenu()
	}
	return base.Popover{TestID: "sidebar-menu", LabelFunc: menuLabel, Open: open.Get,
		OnOpenChange: func(value bool, _ base.Reason) {
			open.Set(value)
			if value {
				s.refreshAccountStatus()
			}
		},
		Placement: core.PlaceTop, Align: core.AlignStart, Offset: 6, Margin: 8,
		Style:     core.Style{MinHeight: core.Pt(40), MinWidth: core.Pt(40), MaxWidth: core.Pct(75), Padding: core.Symmetric(4, 8), CornerRadius: 8, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
		StyleFunc: func() core.Style { return pressStyle(cx) },
		Tooltip: tooltipCard(cx, dynamicText(cx, func() string {
			if name := s.accountName(); name != "" {
				return name
			}
			return msg.AccountMenu()
		}, 12, false)),
		Trigger: core.Dynamic(func(cx *core.Scope) core.Node {
			if linked.Get() {
				return s.accountAvatar(cx, 28)
			}
			return glyph(cx, lucide.Settings, 16)
		}),
		PopupStyle: core.Style{Padding: core.All(6), Gap: 2, CornerRadius: 12, BorderWidth: 1},
		PopupStyleFunc: func() core.Style {
			c := palette(cx)
			return core.Style{Width: core.Pt(min(250, cx.Env().Window().Width-24)), Background: c.elevated, Color: c.foreground, BorderColor: c.border, Shadows: []core.BoxShadow{{Offset: core.Point{Y: 4}, Blur: 16, Color: core.RGB(0).Faded(.16)}}}
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				return action("account-menu", choose(linked.Get(), msg.AccountTitle(), msg.ConfirmLogin()), lucide.User, func() { s.dialog.Set("account") })
			}),
			core.Show{When: func() bool { return cx.Env().Desktop() || isWeb() }, Then: func(cx *core.Scope) core.Node {
				v := action("open-commands", msg.ShortcutPalette(), lucide.Command, func() { s.dialog.Set("commands") }).(core.View)
				v.Children = append(v.Children, spacer(), dynamicText(cx, func() string { return cx.KeyLabel(s.shortcutKey(keyCommands)) }, 12, true))
				return v
			}},
			action("server-settings", msg.CommandSettings(), lucide.Settings, func() { s.openSettings("general") }),
			action("theme-toggle", msg.SidebarToggleTheme(), lucide.SunMoon, s.toggleTheme),
			refresh,
			action("sidebar-help", msg.SidebarHelp(), lucide.Info, func() { s.openSettings("about") }),
			core.Show{When: linked.Get, Then: func(cx *core.Scope) core.Node {
				return leftButton(s.actionButton(cx, "account-logout", msg.SignOut(), lucide.LogOut, "ghost", func() { s.signOut(func() { open.Set(false) }) }))
			}},
		},
	}
}
