package hubui

import (
	"context"
	"regexp"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

const codeLength = 6

var loginEmailPattern = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

func completeCode(value string) bool {
	return len(value) == codeLength && strings.Trim(value, "0123456789") == ""
}

func formField(cx *core.Scope, title string, input core.Node) core.Node {
	return core.View{Style: core.Style{Gap: 6}, Children: []core.Node{label(cx, title, 13, false), input}}
}

func codeField(cx *core.Scope, id, title string, code *core.Signal[string], disabled func() bool, ref *base.OtpInputRef, complete func(string)) core.Node {
	return formField(cx, title, codeCells(id, title, code.Get, code.Set, disabled, ref, complete))
}

func codeCells(id, title string, value func() string, change func(string), disabled func() bool, ref *base.OtpInputRef, complete func(string)) core.Node {
	input := ui.OtpInput{TestID: id, Label: title, Length: codeLength, Size: 48,
		Value: value, OnChange: change, OnComplete: complete, Ref: ref, Disabled: disabled,
		Style: core.Style{AlignSelf: core.AlignStretch}}
	return core.Func(func(cx *core.Scope) core.Node {
		useEditorTheme(cx)
		// Keep the themed cells and native editor, but share the form width evenly.
		field := input.Render(cx).(base.OtpInput)
		field.GroupStyle.Width = core.Pct(100)
		field.GroupStyle.Gap = 8
		field.CellStyle.Width = core.Pt(0)
		field.CellStyle.FlexGrow = 1
		field.CellStyle.FontSize = 18
		return field
	})
}

func (s *State) loginPending() bool {
	return s.actionPending("account-start") || s.actionPending("account-verify") || s.actionPending("account-social-github") || s.actionPending("account-social-google")
}

func (s *State) emailSignIn(cx *core.Scope, service, prefix string, close func(), challenge *core.Signal[int], approval *core.Signal[Object]) core.Node {
	msg := locales.For(cx)
	email, code := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	failure := core.NewSignal(cx, "")
	methods := loginServiceMethods(s, cx, service, prefix)
	passwordMode := core.NewSignal(cx, false)
	passwordOnly := core.NewMemo(cx, func() bool { opts := methods.Get(); return opts["password"] && !opts["email"] })
	errorMessage := core.Show{When: func() bool { return failure.Get() != "" }, Then: func(cx *core.Scope) core.Node {
		detail := dynamicText(cx, failure.Get, 13, false)
		detail.StyleFunc = func() core.Style { return core.Style{Color: ui.ColorsOf(cx).Now().Danger} }
		detail.Role = core.RoleStatus
		return detail
	}}
	ref := new(base.OtpInputRef)
	open := true
	cx.Cleanup(func() { open = false })
	// Keep authentication failures on this form. Global errors also create
	// a workspace notification, which would repeat the message over the sheet.
	call := func(key, method string, params Object, done func(any)) {
		failure.Set("")
		s.runActionResult(s.ctx, key, false, func(ctx context.Context) (any, error) {
			return s.api.Call(ctx, prefix+method, params, "", nil)
		}, func(v any, err error) {
			if err != nil {
				if open {
					failure.Set(err.Error())
				}
				return
			}
			done(v)
			s.poll()
		})
	}
	change := func(field *core.Signal[string]) func(string) {
		return func(value string) {
			failure.Set("")
			field.Set(value)
		}
	}
	pending := s.loginPending
	address := func() string { return strings.TrimSpace(email.Get()) }
	canSend := func() bool {
		return !pending() && len(address()) <= 254 && loginEmailPattern.MatchString(address()) && strings.TrimSpace(service) != ""
	}
	showCode := func() {
		if open {
			failure.Set("")
			challenge.Set(challenge.GetUntracked() + 1)
			cx.Post(func() {
				if open {
					ref.Focus()
				}
			})
		}
	}
	send := func() {
		if !canSend() {
			return
		}
		params := Object{"service": service, "name": s.clientName, "email": address()}
		call("account-start", "send", params, func(any) {
			if open {
				code.Set("")
				showCode()
			}
		})
	}
	finish := func(v any) {
		s.didSignIn(service, address())
		close()
		if flag(object(v), "hostLimit") {
			s.showNotice(msg.SignedInHostLimit())
		}
	}
	verify := func(value string) {
		if !canSend() || !completeCode(value) {
			return
		}
		call("account-verify", "verify", Object{"service": service, "name": s.clientName, "email": address(), "otp": value}, finish)
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if login := approval.Get(); login != nil {
			return s.browserApproval(cx, service, prefix, login, close, func() { approval.Set(nil) })
		}
		if challenge.Get() != 0 {
			edit := button(cx, "account-edit-email", msg.EditLoginEmail(), nil, "ghost", func() {
				code.Set("")
				failure.Set("")
				challenge.Set(0)
			}).(core.View)
			edit.Style.MinHeight = core.Pt(46)
			edit.Style.Margin.Right = -10
			edit.Disabled = pending
			recipient := singleLine(cx, address, 14, true)
			recipient.Style.FlexGrow = 1
			actions := core.Dynamic(func(cx *core.Scope) core.Node {
				if s.actionPending("account-verify") {
					return core.View{Role: core.RoleStatus, TestID: "account-verifying", Label: msg.VerifyingCode(), Style: core.Style{Height: core.Pt(46), JustifyContent: core.JustifyCenter, AlignItems: core.AlignCenter}, Children: []core.Node{
						actionSpinner(cx, "account-verify-loading", msg.VerifyingCode(), false, 18),
					}}
				}
				resend := s.actionButton(cx, "account-start", msg.ResendLoginCode(), lucide.Send, "ghost", send).(core.View)
				resend.Style.MinHeight = core.Pt(46)
				resend.Disabled = func() bool { return !canSend() }
				resend.Style.FlexGrow = 1
				if !completeCode(code.Get()) || failure.Get() == "" {
					return resend
				}
				retry := s.actionButton(cx, "account-verify", msg.PreviewRetry(), lucide.RotateCw, "outline", func() { verify(code.Get()) }).(core.View)
				retry.Style.MinHeight = core.Pt(46)
				retry.Disabled = func() bool { return !canSend() }
				retry.Style.FlexGrow = 1
				return row(resend, retry)
			})
			return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
				row(recipient, edit),
				codeCells("account-otp", msg.LoginEmailCode(), code.Get, change(code), pending, ref, verify),
				errorMessage, actions,
			}}
		}
		password := core.NewSignal(cx, "")
		usePassword := passwordOnly.Get() || (passwordMode.Get() && methods.Get()["password"])
		submit := func() {
			if usePassword {
				if canSend() && password.Get() != "" {
					call("account-verify", "password", Object{"service": service, "name": s.clientName, "email": address(), "password": password.Get()}, finish)
				}
			} else {
				send()
			}
		}
		emailLabel := label(cx, msg.LoginEmail(), 13, true)
		emailLabel.Style.FlexGrow = 1
		var existing core.Node
		if !usePassword {
			b := button(cx, "account-have-code", msg.HaveLoginCode(), nil, "ghost", showCode).(core.View)
			b.Style.MinHeight = core.Pt(46)
			b.Style.Margin.Right = -10
			b.Disabled = func() bool { return !canSend() }
			existing = b
		}
		children := []core.Node{core.View{Children: []core.Node{
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, MinHeight: core.Pt(46)}, Children: []core.Node{emailLabel, existing}},
			loginEmailField(cx, email.Get, change(email), msg.LoginEmail(), pending, submit),
		}}}
		if usePassword {
			children = append(children, loginField(formInput{TestID: "account-password", Label: msg.LoginPassword(), Placeholder: msg.LoginPassword(), Masked: true, AutoComplete: core.AutoCompletePassword, Value: password.Get, OnChange: change(password), Disabled: pending, OnSubmit: func(string) { submit() }}))
		}
		start := s.actionButton(cx, choose(usePassword, "account-verify", "account-start"), choose(usePassword, msg.ConfirmLogin(), msg.SendLoginCode()), nil, "primary", submit).(core.View)
		start.Style.MinHeight = core.Pt(46)
		start.Style.CornerRadius = 11
		start.Disabled = func() bool { return !canSend() || (usePassword && password.Get() == "") }
		children = append(children, errorMessage, start)
		children = append(children, core.Dynamic(func(cx *core.Scope) core.Node {
			opts := methods.Get()
			var alternatives []core.Node
			if opts["password"] && opts["email"] {
				toggle := button(cx, "account-password-toggle", choose(usePassword, msg.UseEmailCode(), msg.UsePassword()), choose(usePassword, lucide.Mail, lucide.KeyRound), "outline", func() { failure.Set(""); passwordMode.Set(!usePassword) }).(core.View)
				toggle.Disabled = pending
				alternatives = append(alternatives, toggle)
			}
			for _, p := range []string{"github", "google"} {
				if !opts[p] {
					continue
				}
				btn := s.actionButton(cx, "account-social-"+p, choose(p == "github", "GitHub", "Google"), func() *core.SVG { return brandLogos[p] }, "outline", func() {
					args := Object{"service": service, "name": s.clientName, "provider": p}
					call("account-social-"+p, "start", args, func(result any) {
						if open {
							approval.Set(object(result))
						}
					})
				}).(core.View)
				btn.Disabled = pending
				alternatives = append(alternatives, btn)
			}
			if len(alternatives) == 0 {
				return nil
			}
			for i, action := range alternatives {
				v := action.(core.View)
				v.Style.FlexGrow, v.Style.FlexBasis = 1, core.Pt(0)
				v.Style.MinHeight, v.Style.Padding = core.Pt(46), core.Symmetric(8, 6)
				alternatives[i] = v
			}
			return core.View{Style: core.Style{Direction: core.Row, Gap: 8}, Children: alternatives}
		}))
		return core.View{Style: core.Style{Gap: 12}, Children: children}
	})
}
