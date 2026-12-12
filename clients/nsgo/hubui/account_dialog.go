package hubui

import (
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func (s *State) accountDialog(cx *core.Scope) core.Node {
	msg := locales.For(cx)
	prefix, origin := s.accountEndpoint()
	service := core.NewSignal(cx, origin)
	linked := core.NewMemo(cx, func() bool { s.read(); return flag(s.accountStatus, "linked") })
	mounted := true
	cx.Cleanup(func() { mounted = false })
	close := func() {
		if mounted {
			s.closeDialog()
		}
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		title := msg.SignInTitle()
		var content core.Node
		if linked.Get() {
			title = msg.AccountTitle()
			content = core.View{Style: core.Style{Gap: 16}, Children: []core.Node{
				row(s.accountAvatar(cx, 40), core.View{Style: core.Style{FlexShrink: core.Shrink(1)}, Children: []core.Node{
					singleLine(cx, s.accountName, 16, false),
					singleLine(cx, func() string { s.read(); return str(s.accountStatus, "plan") }, 12, true),
				}}),
				busyButton(cx, "account-refresh", msg.RefreshAccountDevices(), lucide.RefreshCw, "ghost", func() bool { s.read(); return s.accountStatusLoading }, s.refreshAccountStatus),
				s.actionButton(cx, "account-logout", msg.SignOut(), lucide.LogOut, "outline", func() { s.signOut(close) }),
			}}
		} else if isWeb() {
			approval := core.NewSignalFunc(cx, s.accountLogin, nil)
			showService := core.NewSignal(cx, false)
			content = core.Dynamic(func(cx *core.Scope) core.Node {
				if login := approval.Get(); login != nil {
					return s.browserApproval(cx, str(login, "service"), prefix, login, close, func() { s.accountLogin = nil; approval.Set(nil) })
				}
				return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
					ui.Collapsible{Text: msg.LoginService(), Open: showService.Get, OnOpenChange: showService.Set, Content: formInput{TestID: "account-service", Label: msg.LoginService(), Value: service.Get, OnChange: service.Set, Disabled: func() bool { return s.actionPending("account-start") }}},
					s.actionButton(cx, "account-start", msg.ConfirmLogin(), nil, "primary", func() {
						origin := service.GetUntracked()
						s.call("account-start", prefix+"start", Object{"service": origin, "name": s.clientName}, func(v any) {
							login := object(v)
							if str(login, "state") == "approved" {
								s.didSignIn(origin, "")
								close()
								return
							}
							login["service"] = origin
							s.accountLogin = login
							if mounted {
								approval.Set(login)
							}
						})
					}),
				}}
			})
		} else {
			content = s.emailSignIn(cx, service, prefix, close)
		}
		d := ui.Dialog{TestID: "dialog-account", Title: title, Open: func() bool { return true }, OnOpenChange: func(v bool, _ base.Reason) {
			if !v {
				close()
			}
		}, Style: core.Style{Width: core.Pt(380), MaxWidth: core.Pct(96)}, Children: []core.Node{content,
			core.Show{When: func() bool { s.read(); return s.error != "" }, Then: func(cx *core.Scope) core.Node {
				return dynamicText(cx, func() string { s.read(); return s.error }, 13, false)
			}},
		}}
		return modalDialog(cx, d, close)
	})
}
