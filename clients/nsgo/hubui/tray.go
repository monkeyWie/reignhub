package hubui

import (
	_ "embed"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

// Both icons use the silver cat mark. macOS uses an alpha
// template so the system keeps it legible on light and dark menu bars.
//
//go:embed assets/tray.png
var trayIcon []byte

//go:embed assets/tray-template.png
var trayTemplateIcon []byte

func (s *State) installDesktopTray(cx *core.Scope) {
	if !customWindow(cx) {
		return
	}
	win := desktop.CurrentWindow(cx)
	if win == nil {
		return
	}
	icon := trayIcon
	template := cx.Env().OS() == core.OSMacOS
	if template {
		icon = trayTemplateIcon
	}
	show := func() { showWorkspaceWindow(cx, win) }
	s.guardDelegationQuit(cx, show)
	tray := desktop.NewTray(cx, desktop.TrayOptions{
		Icon: icon, Template: template, Tooltip: locales.For(cx).TrayRunning(),
		OnClick: show,
		Menu:    func() []desktop.MenuItem { return s.trayMenu(show) },
	})
	if tray == nil {
		return
	}
	desktop.SetShutdownMode(cx, desktop.ShutdownOnExplicit)
	desktop.OnReopen(cx, show)
	win.OnClosing(cx, func(c *desktop.WindowClosing) {
		c.Cancel()
		if s.closeBehavior == "quit" {
			s.cx.RequestQuit()
			return
		}
		win.Hide()
	})
}

func (s *State) guardDelegationQuit(cx *core.Scope, show func()) {
	controller, ok := s.api.(interface{ PrepareDelegationQuit() bool })
	if !ok {
		return
	}
	desktop.OnQuitRequest(cx, func(q *desktop.QuitRequest) {
		if q.Forced() {
			return
		}
		answer := q.Defer()
		go func() {
			if controller.PrepareDelegationQuit() {
				answer(true)
				return
			}
			cx.Post(func() {
				show()
				l := locales.For(cx)
				quit := l.DelegationQuitAnyway()
				base.ShowAlertDialog(cx, base.AlertDialog{
					Title: l.DelegationQuitTitle(), Description: l.DelegationQuitHint(),
					Actions: []core.AlertAction{
						{Label: l.DelegationKeepRunning(), Role: core.AlertCancel},
						{Label: quit, Role: core.AlertDestructive},
					},
					CloseOnEscape: core.ToggleOn,
				}, func(choice string) { answer(choice == quit) })
			})
		}()
	})
}

func (s *State) trayMenu(show func()) []desktop.MenuItem {
	l := s.messages()
	open := func(action func()) func() {
		return func() { show(); action() }
	}
	return []desktop.MenuItem{
		{Label: l.TrayShow(), OnSelect: show},
		{Separator: true},
		{Label: l.TrayConnectDevice(), OnSelect: open(func() { s.scanned = nil; s.dialog.Set("connect") })},
		{Label: l.TrayAgentManagement(), OnSelect: open(func() { s.openSettings("agents") })},
		{Label: l.TraySettings(), OnSelect: open(func() { s.openSettings("general") })},
		{Separator: true},
		{Label: l.TrayQuit(), OnSelect: s.cx.RequestQuit},
	}
}
