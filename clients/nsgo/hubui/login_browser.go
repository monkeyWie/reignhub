package hubui

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func loginServiceMethods(s *State, cx *core.Scope, origin, prefix string) *core.Signal[map[string]bool] {
	methods := core.NewSignalFunc(cx, map[string]bool{"email": true}, nil)
	ctx := cx.Context()
	name := s.clientName
	go func() {
		v, err := s.api.Call(ctx, prefix+"status", Object{"service": origin, "name": name}, "", nil)
		if err != nil {
			return
		}
		providers, ok := object(v)["providers"].([]any)
		if !ok {
			return
		}
		list := map[string]bool{}
		for _, provider := range providers {
			if key, ok := provider.(string); ok {
				list[key] = true
			}
		}
		cx.Post(func() { methods.Set(list) })
	}()
	return methods
}

func browserApprovalURL(origin string, login Object) (string, bool) {
	u, err := url.Parse(str(login, "url"))
	base, baseErr := url.Parse(origin)
	if err != nil || baseErr != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Scheme != base.Scheme || !strings.EqualFold(u.Host, base.Host) || u.Path != "/account" || str(login, "id") == "" || str(login, "code") == "" || u.Query().Get("code") != str(login, "code") {
		return "", false
	}
	return u.String(), true
}

func (s *State) browserApproval(cx *core.Scope, origin, prefix string, login Object, close func(), back func()) core.Node {
	msg := locales.For(cx)
	target, valid := browserApprovalURL(origin, login)
	if !valid {
		return core.View{Children: []core.Node{label(cx, msg.BrowserLoginFailed(), 13, false), button(cx, "account-back", msg.BackToLogin(), nil, "ghost", back)}}
	}
	owner, closeOwner := context.WithCancel(s.ctx)
	cx.Cleanup(closeOwner)
	ctx, cancel := context.WithTimeout(owner, 10*time.Minute)
	params := Object{"service": origin, "name": s.clientName, "id": str(login, "id")}
	status := core.NewSignal(cx, approvalWaiting)
	launch := func() {
		if ctx.Err() != nil {
			return
		}
		status.Set(approvalWaiting)
		cx.OpenURL(target, func(ok bool) {
			if !ok && ctx.Err() == nil {
				status.Set(approvalFailed)
			}
		})
	}
	cx.Post(func() {
		if ctx.Err() == nil {
			launch()
		}
	})
	go func() {
		defer cancel()
		err := s.waitLoginApproval(ctx, prefix, params)
		s.cx.Post(func() {
			if owner.Err() != nil {
				return
			}
			if err != nil {
				status.Set(approvalExpired)
				return
			}
			s.didSignIn(origin, "")
			close()

		})
	}()
	return s.approvalView(cx, str(login, "code"), status.Get, launch, back)
}

type approvalStatus int

const (
	approvalWaiting approvalStatus = iota
	approvalFailed
	approvalExpired
)

func (s *State) approvalView(cx *core.Scope, value string, status func() approvalStatus, launch, back func()) core.Node {
	msg := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		state := status()
		if state == approvalExpired {
			return core.View{Style: core.Style{Gap: 16}, Children: []core.Node{
				label(cx, msg.BrowserLoginExpired(), 14, true),
				button(cx, "account-back", msg.BackToLogin(), nil, "primary", back),
			}}
		}
		code := label(cx, value, 19, false)
		code.Style.FontFamily = core.FontMonospace
		box := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, MinHeight: core.Pt(52), CornerRadius: 11},
			StyleFunc: func() core.Style { return core.Style{Background: palette(cx).muted} }, Children: []core.Node{code}}
		if isWeb() {
			box.Children = append(box.Children, s.copyButton(cx, "copy-login-code", msg.Copy(), "ghost", func() string { return value }))
		}
		return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
			label(cx, choose(state == approvalFailed, msg.BrowserLoginFailed(), msg.BrowserLoginWait()), 14, true), box,
			button(cx, "account-reopen", msg.OpenLoginBrowser(), lucide.ExternalLink, "primary", launch),
			button(cx, "account-back", msg.BackToLogin(), nil, "ghost", back),
		}}
	})
}

func (s *State) waitLoginApproval(ctx context.Context, prefix string, params Object) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
		v, err := s.api.Call(ctx, prefix+"poll", params, "", nil)
		if err == nil && str(object(v), "state") == "approved" {
			return nil
		}
	}
}
