package hubui

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"slices"
	"strings"
	"time"

	"github.com/liyue201/goqr"
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/pkg/appdb"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/camera"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	qrcode "github.com/skip2/go-qrcode"
)

func (s *State) dialogView(cx *core.Scope, kind string) core.Node {
	if kind == "quota-send" {
		return s.quotaSendDialog(cx)
	}
	if kind == "profile-create" {
		return s.profileCreationDialog(cx)
	}
	if kind == "account" {
		return s.accountDialog(cx)
	}
	if kind == "ports" {
		return s.portsDialog(cx)
	}
	if kind == "web-preview" {
		return s.previewDialog(cx)
	}
	if strings.HasPrefix(kind, "agent-help:") {
		return s.agentHelp(cx, strings.TrimPrefix(kind, "agent-help:"))
	}
	if id, ok := strings.CutPrefix(kind, "switch-agent:"); ok {
		return s.switchAgentDialog(cx, id)
	}
	if kind == "rename-session" {
		return s.renameSessionDialog(cx)
	}
	if kind == "remove-session" {
		return s.removeSessionDialog(cx)
	}
	if kind == "settings" || strings.HasPrefix(kind, "settings:") {
		return s.preferences(cx, strings.TrimPrefix(kind, "settings:"))
	}
	if kind == "connection-status" {
		mode := core.NewMemo(cx, func() string {
			s.read()
			id := s.connectionDetailTarget
			a := s.connection(id).attempt
			active := a != nil && a.active
			return fmt.Sprintf("%s|%p|%t", id, a, active)
		})
		return core.Dynamic(func(cx *core.Scope) core.Node {
			_ = mode.Get()
			id := s.connectionDetailTarget
			return s.connectionPanel(cx, id, s.connection(id).attempt, false)
		})
	}
	if kind == "connecting" {
		mode := core.NewMemo(cx, func() string {
			s.read()
			if s.connectAttempt == nil {
				return ""
			}
			return fmt.Sprintf("%p|%t", s.connectAttempt, s.connectAttempt.active)
		})
		return core.Dynamic(func(cx *core.Scope) core.Node { _ = mode.Get(); return s.connectAttemptView(cx) })
	}
	if kind == "" {
		return nil
	}
	mounted := true
	dialogTarget := s.target
	cacheDevice, deviceCache := strings.CutPrefix(kind, "clear-cache:")
	if deviceCache {
		if cacheDevice == "" {
			return nil
		}
		dialogTarget = cacheDevice
	} else if kind == "clear-cache-all" {
		dialogTarget = ""
	}
	retired := kind == "forget-retired"
	if (kind == "device" || kind == "forget" || retired) && s.deviceMenuTarget != "" {
		dialogTarget = s.deviceMenuTarget
	}
	cx.Cleanup(func() { mounted = false })
	close := func() {
		if !mounted {
			return
		}
		if deviceCache {
			s.deviceMenuTarget = cacheDevice
			s.dialog.Set(choose(cacheDevice == control.LocalTarget, "local", "device"))
			return
		}
		s.closeDialog()
	}
	if kind == "code-changes" {
		return s.codeChangesDialog(cx, close)
	}
	pending := func() bool {
		key := ""
		switch {
		case kind == "agent-config" || strings.HasPrefix(kind, "agent-config:"):
			key = "save-agent"
		case kind == "password" || kind == "service-settings":
			key = "dialog-save"
		case deviceCache || kind == "clear-cache-all":
			key = "confirm-clear-cache:" + dialogTarget
		case kind == "forget" || retired:
			key = "confirm-forget:" + dialogTarget
		}
		return key != "" && s.actionPending(key)
	}
	l := locales.For(cx)
	title := ""
	children := []core.Node{}
	cancelButton := button(cx, "dialog-cancel", l.DialogCancel(), nil, "outline", close).(core.View)
	cancelButton.Label = ""
	cancelButton.LabelFunc = func() string {
		if retired {
			return choose(pending(), l.CloseDialog(), l.CancelRemoval())
		}
		return choose(pending(), l.DialogClose(), l.DialogCancel())
	}
	cancelButton.Children = []core.Node{dynamicText(cx, cancelButton.LabelFunc, 13, false)}
	footer := []core.Node{cancelButton}
	field := func(id, placeholder string, value *core.Signal[string], masked bool) core.Node {
		return formInput{TestID: id, Placeholder: placeholder, Label: placeholder, Value: value.Get, OnChange: value.Set, Disabled: pending, Masked: masked, Style: core.Style{MinHeight: core.Pt(40), FontSize: 13}}
	}
	d := ui.Dialog{TestID: "dialog-" + strings.Split(kind, ":")[0], Open: func() bool { return true }, OnOpenChange: func(v bool, _ base.Reason) {
		if !v {
			close()
		}
	}, Style: core.Style{Width: core.Pt(448), MaxWidth: core.Pct(96)}}
	switch {
	case kind == "agent-config" || strings.HasPrefix(kind, "agent-config:"):
		l := locales.For(cx)
		title = l.SettingsAddAgent()
		idValue := ""
		if strings.HasPrefix(kind, "agent-config:") {
			idValue = strings.TrimPrefix(kind, "agent-config:")
			title = l.SettingsAgentConfig()
		}
		def := object(s.agentDefinitions[idValue])
		if idValue == "" {
			def = Object{"name": "My ACP Agent", "protocol": "acp", "command": "", "args": []string{}, "env": Object{}}
		}
		initial, _ := json.MarshalIndent(def, "", "  ")
		id := core.NewSignal(cx, idValue)
		settings := core.NewSignal(cx, string(initial))
		validation := core.NewSignal(cx, "")
		editor := editorInput{TestID: "agent-settings", Disabled: pending, Label: l.SettingsAgentJSON(), Value: settings.Get, OnChange: func(v string) { settings.Set(v); validation.Set("") }, Multiline: true, NoAutoCorrect: true,
			Style: core.Style{FontSize: 13, FontFamily: codeFont(cx), Padding: core.All(12), BorderWidth: 1, CornerRadius: 10},
			StyleFunc: func() core.Style {
				c := palette(cx)
				return textInputStyle(cx).Merge(core.Style{Height: core.Pt(min(240, max(100, cx.Env().Window().Height-340))), Background: c.canvas, BorderColor: c.border, Focus: &core.Style{BorderColor: c.focus}})
			}}
		children = append(children,
			formField(cx, "Agent ID", field("agent-id", "my-agent", id, false)),
			formField(cx, l.SettingsAgentJSON(), editor), dynamicText(cx, func() string {
				if err := validation.Get(); err != "" {
					return err
				}
				return l.SettingsAgentHint()
			}, 12, true))
		footer = append(footer, s.actionButton(cx, "save-agent", l.SettingsAgentSave(), nil, "primary", func() {
			var value Object
			if err := json.Unmarshal([]byte(settings.Get()), &value); err != nil {
				validation.Set(l.AgentConfigInvalidJSON(err.Error()))
				return
			}
			s.call("save-agent", "host.agent.save", Object{"id": id.Get(), "agent": value}, func(any) { close(); s.showNotice(l.AgentConfigSaved()) })
		}))
	case kind == "session-access-help":
		help := sessionAccessHelp(l, s.error, s.failure)
		if help.Title == "" {
			return nil
		}
		title = l.CodexConnectGuideTitle()
		for i, step := range help.Steps {
			children = append(children, label(cx, fmt.Sprintf("%d. %s", i+1, step), 13, false))
		}
		children = append(children, label(cx, l.CodexConnectGuideHint(), 12, true))
		footer = []core.Node{button(cx, "session-help-done", l.DialogGotIt(), nil, "primary", close)}
	case kind == "connect":
		title = l.ConnectDeviceTitle()
		_, origin := s.accountEndpoint()
		service := core.NewSignal(cx, origin)
		code := core.NewSignal(cx, "")
		password := core.NewSignal(cx, "")
		relay := core.NewSignal(cx, false)
		if s.scanned != nil {
			service.Set(str(s.scanned, "service"))
			relay.Set(flag(s.scanned, "relayOnly"))
			initialCode := str(s.scanned, "connectionId")
			if initialCode == "" {
				initialCode = str(s.scanned, "code")
			}
			code.Set(strings.NewReplacer(" ", "", "-", "").Replace(initialCode))
		}
		if !isWeb() {
			children = append(children, field("connection-service", l.ServiceAddressHTTP(), service, false))
		}
		children = append(children, codeField(cx, "connection-code", l.PairingDeviceID(), code, nil, nil, nil), field("connection-password", l.AccessPasswordOptional(), password, true), ui.Checkbox{TestID: "relay-only", Text: l.NetworkRelayOnly(), Checked: relay.Get, OnChange: confirmRouteMode(cx, relay.Get, relay.Set)}, label(cx, l.TrustedDeviceCacheHint(), 12, true))
		submit := button(cx, "connect-submit", l.ConnectDevice(), nil, "primary", func() {
			p := Object{"service": strings.TrimRight(strings.TrimSpace(service.Get()), "/"), "code": code.Get(), "password": password.Get(), "relayOnly": relay.Get(), "name": s.clientName}
			if s.scanned != nil {
				p["public"] = s.scanned["public"]
			}
			s.scanned = nil
			s.connect(p)
		}).(core.View)
		submit.Disabled = func() bool { return !completeCode(code.Get()) }
		footer = append(footer, submit)
	case kind == "service-settings" && !s.api.CanHost():
		title = l.ConfigureService()
		_, origin := s.accountEndpoint()
		value := core.NewSignal(cx, origin)
		normalized := func() string { return controllerServiceURL(value.Get()) }
		children = append(children, formField(cx, l.LoginService(), loginField(formInput{
			TestID: "server-url", Label: l.LoginService(), Placeholder: serviceOrigin(),
			Value: value.Get, OnChange: value.Set, NoAutoCorrect: true,
		})), core.Show{When: func() bool { return normalized() == "" }, Then: func(cx *core.Scope) core.Node {
			return label(cx, l.ServiceURLInvalid(), 13, true)
		}})
		save := button(cx, "dialog-save", l.DialogSave(), nil, "primary", func() {
			if s.saveControllerService(normalized()) {
				close()
			}
		}).(core.View)
		save.Disabled = func() bool { return normalized() == "" || s.loginPending() || s.actionPending("account-logout") }
		footer = append(footer, save)
	case kind == "service-settings" || kind == "password":
		url := str(s.host, "serviceUrl")
		if url == "" {
			url = serviceOrigin()
		}
		service := core.NewSignal(cx, url)
		name := core.NewSignal(cx, str(s.host, "name"))
		password := core.NewSignal(cx, "")
		if kind == "password" {
			title = l.SetPasswordTitle()
			children = append(children, field("access-password", l.AccessPasswordLength(), password, true))
		} else {
			title = l.LocalServiceSettingsTitle()
			children = append(children, button(cx, "account-settings", l.AccountAndSync(), nil, "outline", func() { s.dialog.Set("account") }))
			children = append(children, field("server-url", l.ServiceURLField(), service, false), field("device-name", l.DeviceNameField(), name, false), label(cx, l.P2pAndRelayHint(), 12, true))
		}
		saveError := core.NewSignal(cx, "")
		children = append(children, core.Show{When: func() bool { return saveError.Get() != "" }, Then: func(cx *core.Scope) core.Node { return dynamicText(cx, saveError.Get, 12, false) }})
		footer = append(footer, s.actionButton(cx, "dialog-save", l.DialogSave(), nil, "primary", func() {
			method, params := "host.configure", Object{"serviceUrl": strings.TrimSpace(service.Get()), "name": strings.TrimSpace(name.Get())}
			if kind == "password" {
				method, params = "host.password", Object{"password": password.Get()}
			}
			saveError.Set("")
			s.runActionResult(s.ctx, "dialog-save", false, func(ctx context.Context) (any, error) { return s.api.Call(ctx, method, params, "", nil) }, func(_ any, err error) {
				if err != nil {
					if mounted {
						saveError.Set(err.Error())
					} else {
						s.showNotice(err.Error())
					}
					return
				}
				close()
				s.poll()
			})
		}))
	case kind == "qr":
		title = l.ScanToConnectTitle()
		code := s.pairingPayload(cx)
		children = append(children, pairingQRImage(cx, code, 250), label(cx, l.ScanApprovalHint(), 12, true), s.copyButton(cx, "copy-pairing", l.CopyPairingInfo(), "outline", code, s.deviceQRUnavailable))
		footer = []core.Node{button(cx, "dialog-done", l.DialogDone(), nil, "primary", close)}
	case kind == "local-access":
		title = locales.For(cx).AccessManagement()
		children = append(children, s.localAccess(cx))
		footer = nil
	case kind == "local":
		title = s.messages().LocalManagement()
		d.Style.Width = core.Pt(740)
		children = append(children, core.View{Style: core.Style{MinHeight: core.Pt(0)}, StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(min(600, max(160, cx.Env().Window().Height-160)))}
		}, Children: []core.Node{s.local(cx)}})
		footer = nil
	case kind == "draft-device" || kind == "draft-folder":
		return core.Untracked(cx, func() core.Node { return s.destinationDialog(cx, d, kind, close) })
	case kind == "devices":
		return s.devicesDialog(cx, d, close)
	case kind == "device":
		return s.deviceDialog(cx, dialogTarget, d, close)
	case kind == "edit-project":
		return core.Untracked(cx, func() core.Node { return s.editProjectDialog(cx, d, close) })
	case kind == "create" || kind == "create:home":
		return core.Untracked(cx, func() core.Node { return s.creationDialog(cx, d, close) })
	case kind == "fork-agent":
		return s.forkAgentPicker(cx, d, close)
	case kind == "commands":
		return s.commandPalette(cx, d, close)

	case deviceCache || kind == "clear-cache-all":
		msgs := locales.For(cx)
		title = msgs.ClearAllDeviceCaches()
		if deviceCache {
			title = msgs.ClearDeviceCache(s.environmentName(cacheDevice))
		}
		children = append(children, label(cx, msgs.CacheContents(), 13, true))
		target := dialogTarget
		footer = append(footer, busyButton(cx, "confirm-clear-cache", msgs.ClearCache(), nil, "primary", pending, func() {
			s.runAction("confirm-clear-cache:"+dialogTarget, func(ctx context.Context) (any, error) {
				s.cacheWriteMu.Lock()
				defer s.cacheWriteMu.Unlock()
				s.cacheGeneration.Add(1)
				return s.api.Call(ctx, "client.assetCache.clear", Object{}, target, nil)
			}, func(any) {
				close()
				if target == "" || target == s.target {
					s.resetImages()
				}
				s.cacheStatsVersion.Update(func(n int) int { return n + 1 })
				s.showNotice(msgs.CacheCleared())
			})
		}))
	case kind == "text-preview":
		return s.textFileDialog(cx, s.textPreview, close)
	case kind == "forget" || retired:
		l := locales.For(cx)
		id := dialogTarget
		changed := func() bool {
			s.read()
			return retired && s.retiredDevice(id) == nil
		}
		confirm := l.DialogRemove()
		if retired {
			record := s.retiredDevice(id)
			title, confirm = l.ClearRetiredDevice(deviceName(record)), l.ClearDeviceRecord()
			children = append(children, label(cx, l.RetiredCode(str(record, "connectionId")), 13, true),
				label(cx, l.RetiredDeviceData(), 13, false),
				core.Show{When: changed, Then: func(cx *core.Scope) core.Node {
					return label(cx, l.DeviceRecordChanged(), 13, false)
				}})
		} else {
			title = l.RemoveDeviceTitle()
			children = append(children, label(cx, l.RemoveDeviceHint(), 13, false))
		}
		remove := busyButton(cx, "confirm-forget", confirm, nil, "primary", pending, func() {
			if changed() {
				return
			}
			s.persistDraft()
			if s.draftWriter != nil {
				s.draftWriter.block(id, true)
			}
			s.runAction("confirm-forget:"+dialogTarget, func(ctx context.Context) (any, error) {
				if s.draftWriter != nil {
					_ = s.draftWriter.flush(ctx)
				}
				s.cacheWriteMu.Lock()
				defer s.cacheWriteMu.Unlock()
				s.cacheGeneration.Add(1)
				_, err := s.api.Call(ctx, "client.forget", Object{"id": id, "disconnectedOnly": retired}, "", nil)
				return removalResult{err}, nil
			}, func(v any) {
				if err := v.(removalResult).err; err != nil {
					if s.draftWriter != nil {
						s.draftWriter.block(id, false)
					}
					s.error = err.Error()
					return
				}
				close()
				s.cx.Storage().RemoveItem("pending-relay-only:" + id)
				s.forgetRoutes(id, "", "")
				s.forgetUsage(id, "")
				s.cx.Storage().RemoveItem(profileCacheKey(id))
				if s.target == id {
					s.selectDevice("")
				}
				s.forgetDeviceTerminals(id)
				for _, task := range s.downloads.tasks.GetUntracked() {
					if task.target == id && task.run != nil {
						s.removeDownload(task)
					}
				}
				s.forgetPreviews(id)
				s.forgetDevicePermissions(id)
				s.draftModels.forgetStored(id)
				for key, phase := range s.pendingSends {
					if phase == "prepare" && strings.HasPrefix(key, id+"|") {
						delete(s.pendingSends, key)
					}
				}
				for key, d := range s.projectDrafts {
					if d.Target == id {
						delete(s.projectDrafts, key)
					}
				}
				s.saveProjectDrafts()
				for key, d := range s.drafts {
					if strings.HasPrefix(key, id+"|") {
						for _, u := range d.Uploads {
							u.stop()
						}
						delete(s.drafts, key)
						delete(s.draftLoads, key)
					}
				}
				for key := range s.draftLoads {
					if strings.HasPrefix(key, id+"|") {
						delete(s.draftLoads, key)
					}
				}
				s.clearLastSession(id, "", "")
				if s.preferredHost == id {
					s.setPreferredHost("")
				}
				if s.homeChoice.host == id {
					s.homeChoice = composerDestination{}
				}
				if s.draftWriter != nil {
					s.draftWriter.block(id, false)
				}
				if retired {
					s.presenceGeneration++
					s.presencePolling = false
					s.savedDevices = slices.DeleteFunc(slices.Clone(s.savedDevices), func(d Object) bool { return str(d, "id") == id })
					s.mergeDevices()

				}
				s.poll()
			})
		}).(core.View)
		remove.Disabled = func() bool { return pending() || changed() }
		footer = append(footer, remove)
	case kind == "downloads":
		if ui.Touch(cx) {
			return s.downloadSheet(cx, close)
		}
		title, footer = locales.For(cx).Downloads(), nil
		children = []core.Node{s.downloadList(cx, func() core.Length { return core.Pct(100) })}
	case kind == "scan":
		return s.scanView(cx, close)
	case kind == "preview":
		return s.imagePreview(cx, close)
	default:
		return nil
	}
	d.Title = title
	children = append(children, core.Show{When: pending, Then: func(cx *core.Scope) core.Node {
		return label(cx, l.RequestPendingCloseHint(), 12, true)
	}})
	d.Children = children
	d.Footer = footer
	return modalDialog(cx, d, close)
}

// Only rebuild the image when the host publishes a different pairing payload.
func (s *State) pairingPayload(cx *core.Scope) func() string {
	return core.NewMemo(cx, func() string {
		if s.deviceQRUnavailable() {
			return ""
		}
		return pairingCode(object(s.host["qr"]))
	}).Get
}

func pairingQRImage(cx *core.Scope, payload func() string, size core.Points) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		code := payload()
		if code != "" {
			png, err := qrcode.Encode(code, qrcode.Medium, -5)
			if err == nil {
				return core.Image{TestID: "pairing-qr", Label: locales.For(cx).DeviceQRCode(), Source: core.ImageSource{Data: png}, ResizeMode: core.Contain, Sampling: core.ImageSamplingNearest,
					Style: core.Style{Width: core.Pt(size), Height: core.Pt(size), AlignSelf: core.AlignCenter, FlexShrink: core.Shrink(0), Background: core.RGB(0xffffff)}}
			}
		}
		return label(cx, locales.For(cx).PairingQRUnavailable(), 12, true)
	})
}

// Desktop dialogs keep dismissal in the header. Touch sheets use native gestures.
func modalDialog(cx *core.Scope, d ui.Dialog, close func()) core.Node {
	if d.Label == "" {
		d.Label = d.Title
	}
	return modalWithHeader(cx, d, dialogHeader(cx, d.TestID+"-close", d.Title, close))
}

func modalWithHeader(cx *core.Scope, d ui.Dialog, header core.Node) core.Node {
	children := []core.Node{header}
	if d.Description != "" {
		children = append(children, label(cx, d.Description, 13, true))
	}
	d.Title, d.Description = "", ""
	if ui.Touch(cx) {
		// The sheet's max height alone clips a long form's footer. Let only
		// its body shrink/scroll, keeping the header and decision actions visible.
		body := new(core.Ref)
		if cx.Env().OS() == core.OSAndroid {
			// Android can reveal the focused field before the sheet moves above
			// the IME. Drop any extra offset left beyond the actual form.
			cx.WatchScroll(func() *core.Ref { return body }, func(e core.ScrollEvent) {
				end := max(0, e.ContentSize.Height-e.Size.Height)
				if e.Size.Height > 0 && e.Offset.Y > end+1 {
					body.ScrollTo(core.Point{Y: end}, false)
				}
			})
		}
		d.Children = []core.Node{header, core.Scroll{Ref: body, TestID: d.TestID + "-body", Behavior: core.ScrollBehavior{KeyboardShouldPersistTaps: core.KeyboardTapsHandled}, Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
			core.View{Style: core.Style{Gap: 12}, Children: append(children[1:], d.Children...)},
		}}}
		for i, node := range d.Footer {
			if action, ok := node.(core.View); ok {
				action.Style.MinHeight = core.Pt(44)
				d.Footer[i] = action
			}
		}
		if len(d.Footer) > 0 {
			d.Children = append(d.Children, core.View{Style: core.Style{Direction: core.ColumnReverse, Gap: 8, FlexShrink: core.Shrink(0)}, Children: d.Footer})
		}
		return bottomSheet(cx, base.Sheet{TestID: d.TestID, Label: d.Label, LabelFunc: d.LabelFunc, Role: d.Role,
			Open: d.Open, OnOpenChange: d.OnOpenChange, OnClose: d.OnClose, OnConfirm: d.OnConfirm,
			NoCloseOnBackdropPress: d.NoCloseOnBackdropPress, NoCloseOnEscape: d.NoCloseOnEscape, Children: d.Children})
	} else {
		d.Children = append(children, d.Children...)
	}
	return d
}

func dialogHeader(cx *core.Scope, id, title string, close func(), actions ...core.Node) core.Node {
	t := core.Text{Content: title, Role: core.RoleHeader, Style: ui.TypeTitle.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}
	header := core.View{TestID: id + "-header", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12, FlexShrink: core.Shrink(0)}, Children: append([]core.Node{t}, actions...)}
	if ui.Touch(cx) {
		t.Style.FontSize, t.Style.LineHeight, t.Style.FontWeight = 17, 23, core.FontWeightSemibold
		header.Children[0] = t
	} else {
		header.Style.Margin = core.Edges{Top: -8, Right: -8}
		header.Children = append(header.Children, dialogCloseButton(cx, id, close))
	}
	return header
}

func dialogCloseButton(cx *core.Scope, id string, close func()) core.View {
	x := labelledIconButton(cx, id, locales.For(cx).CloseDialog(), lucide.X, close).(core.View)
	x.Style.Width, x.Style.Height = core.Pt(36), core.Pt(36)
	x.Style.Padding = core.All(8)
	if ui.Touch(cx) {
		x.Style.Width, x.Style.Height = core.Pt(44), core.Pt(44)
	}
	return x
}

// Authorization has its own modal so the underlying dialog keeps its state.
func (s *State) hostAuthorizationLayer() core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		id := s.hostAuthorization.Get()
		if id == "" {
			return nil
		}
		return s.hostAuthorizationDialog(cx, id, func() {
			if s.hostAuthorization.GetUntracked() == id {
				s.hostAuthorization.Set("")
				s.promptHost()
			}
		})
	})
}

func (s *State) hostAuthorizationDialog(cx *core.Scope, id string, close func()) core.Node {
	mounted := true
	cx.Cleanup(func() { mounted = false })
	find := func() Object {
		s.read()
		for _, p := range objects(s.host["pending"]) {
			if str(p, "id") == id {
				return p
			}
		}
		return nil
	}
	request := core.Untracked(cx, find)
	expired := core.NewSignal(cx, request == nil)
	if deadline := number(request, "expires"); deadline > 0 {
		remaining := time.Until(time.Unix(deadline, 0))
		if remaining <= 0 {
			expired.Set(true)
		} else {
			cx.AfterFunc(remaining, func() { expired.Set(true) })
		}
	}
	ended := core.NewMemo(cx, func() bool { return expired.Get() || find() == nil })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		l := locales.For(cx)
		terminal := ended.Get()
		title := choose(terminal, l.HostRequestExpiredTitle(), l.HostRequestAllowTitle())
		children := []core.Node{controllerIdentity(cx, func() Object { return request })}
		var footer []core.Node
		if terminal {
			children = append(children, label(cx, l.HostRequestExpiredHint(), 13, true))
		} else {
			access := dynamicText(cx, func() string {
				s.read()
				l := locales.For(cx)
				switch {
				case flag(s.host, "deviceLinkEnabled"):
					return l.PairingDeviceLink()
				case flag(s.host, "remoteTerminalEnabled"):
					return l.PairingTerminal()
				default:
					return l.PairingAgent()
				}
			}, 13, false)
			children = append(children, access, label(cx, l.DeviceFingerprint(str(request, "fingerprint")), 11, true), label(cx, l.HostGrantContinuousHint(), 12, true))
			pending := func() bool { return s.actionPending("host-respond:" + id) }
			respond := func(allow bool) {
				s.runAction("host-respond:"+id, func(ctx context.Context) (any, error) {
					v, err := s.api.Call(ctx, "host.respond", Object{"id": id, "allow": allow}, "", nil)
					// The host can reject a stale local snapshot before its next poll.
					if err != nil && (strings.Contains(err.Error(), "授权请求已过期") || strings.Contains(strings.ToLower(err.Error()), "expired")) {
						return false, nil
					}
					return v, err
				}, func(v any) {
					if valid, ok := v.(bool); ok && !valid {
						if mounted {
							expired.Set(true)
						}
						return
					}
					close()
					s.pollLocal()
				})
			}
			footer = append(footer, busyButton(cx, "deny-host-request", l.DialogDeny(), nil, "outline", pending, func() { respond(false) }), busyButton(cx, "approve-host-request", l.DialogAllowConnect(), nil, "primary", pending, func() { respond(true) }))
		}
		return modalDialog(cx, ui.Dialog{TestID: "dialog-authorize", Title: title, Open: func() bool { return true }, OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				close()
			}
		}, Style: core.Style{Width: core.Pt(448), MaxWidth: core.Pct(96)}, Children: children, Footer: footer}, close)
	})
}
func (s *State) imagePreview(cx *core.Scope, close func()) core.Node {
	count := len(s.preview)
	index := core.NewMemo(cx, func() int { return s.previewIndex.Get() })
	move := func(delta int) {
		s.previewIndex.Set((index.Get() + delta + count) % count)
	}
	full := core.NewSignal(cx, false)
	touch := s.mobileClient || cx.Env().Idiom() == core.IdiomPhone || cx.Env().Idiom() == core.IdiomTablet
	edgeToEdge := func() bool { return touch && full.Get() }
	toolsShown := core.NewSignal(cx, false)
	showTools := func() bool { return !edgeToEdge() || toolsShown.Get() }
	toggleTools := func() { toolsShown.Set(!toolsShown.GetUntracked()) }
	var currentCamera *camera.State
	toggleFull := func() {
		if currentCamera != nil {
			currentCamera.Fit()
		}
		// The gallery owns its layout, never the enclosing window or browser.
		toolsShown.Set(false)
		full.Set(!full.GetUntracked())
	}
	tool := func(cx *core.Scope, id, title string, icon func() *core.SVG, action func()) core.View {
		v := contextualIconButton(cx, id, title, icon, action)
		v.StyleFunc = func() core.Style {
			if edgeToEdge() {
				return core.Style{Color: core.RGB(0xffffff), Width: core.Pt(40), Height: core.Pt(44)}
			}
			return contextualIconStyle(cx)
		}
		return v
	}
	l := locales.For(cx)
	screenButton := core.Dynamic(func(cx *core.Scope) core.Node {
		if full.Get() {
			return tool(cx, "preview-fullscreen", l.GalleryRestore(), lucide.Minimize, toggleFull)
		}
		return tool(cx, "preview-fullscreen", l.PreviewFullscreen(), lucide.Maximize, toggleFull)
	})
	pixels := core.NewSignal(cx, core.Size{})
	toolbarHeight := core.NewSignal(cx, core.Points(36))
	ref := new(core.Ref)
	download := tool(cx, "preview-download", l.PreviewDownloadImage(), lucide.Download, func() {
		if len(s.preview) > 0 {
			s.download(s.preview[index.Get()], downloadOrigin(ref))
		}
	})
	download.Ref = ref
	owner := s.key()
	canReveal := func() bool {
		return owner == s.key() && index.Get() < len(s.preview) && s.canRevealAttachment(cx, s.preview[index.Get()])
	}
	reveal := core.Show{When: canReveal, Then: func(cx *core.Scope) core.Node {
		return tool(cx, "preview-reveal", openInFileManagerLabel(cx), lucide.FolderOpen, func() {
			if canReveal() {
				s.revealAttachment(s.preview[index.Get()])
			}
		})
	}}
	actionWidth := core.NewSignal(cx, core.Points(0))
	closeButton := tool(cx, "preview-close", l.PreviewCloseImage(), lucide.X, close)
	photoFocus := new(core.Ref)
	actions := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexShrink: core.Shrink(0)},
		OnLayout: func(b core.Bounds) { actionWidth.Set(b.Size.Width) },
		Children: []core.Node{reveal, download, screenButton, closeButton}}
	leading := core.View{StyleFunc: func() core.Style {
		width := actionWidth.Get()
		if edgeToEdge() {
			width = min(width, max(0, cx.Env().Window().Width-width-162))
		}
		return core.Style{MinWidth: core.Pt(width)}
	}}
	if count > 1 {
		page := dynamicText(cx, func() string { return fmt.Sprintf("%d / %d", index.Get()+1, count) }, 12, true)
		page.StyleFunc = func() core.Style {
			return core.Style{Color: choose(edgeToEdge(), core.RGB(0xffffff), palette(cx).mutedText)}
		}
		leading.Children = []core.Node{page}
	}
	filename := dynamicText(cx, func() string {
		if len(s.preview) == 0 {
			return ""
		}
		return str(s.preview[index.Get()], "name")
	}, 13, false)
	filename.TestID = "preview-filename"
	filename.StyleFunc = func() core.Style {
		return core.Style{Color: choose(edgeToEdge(), core.RGB(0xffffff), palette(cx).foreground)}
	}
	filename.Style.WhiteSpace, filename.Style.TextAlign = core.WhiteSpaceNormal, core.TextAlignCenter
	filename.Style.Width = core.Pct(100)
	nameArea := core.Scroll{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(0), MinWidth: core.Pt(0)},
		StyleFunc: func() core.Style { return core.Style{MaxHeight: core.Pt(cx.Env().Window().Height * .2)} }, Children: []core.Node{filename}}
	toolbar := row(leading, nameArea, actions).(core.View)
	toolbar.TestID = "preview-toolbar"
	toolbar.StyleFunc = func() core.Style {
		if !edgeToEdge() {
			return core.Style{}
		}
		inset := cx.Env().SafeArea()
		return core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0), Top: core.Pt(0), ZIndex: 2,
			Padding:   core.Edges{Top: inset.Top + 2, Left: inset.Left + 6, Right: inset.Right + 6, Bottom: 10},
			Gradients: []core.Gradient{core.LinearGradient(180, core.RGB(0x000000).Faded(.72), core.RGB(0x000000).Faded(0))}}
	}
	toolbar.OnLayout = func(b core.Bounds) { toolbarHeight.Set(b.Size.Height) }
	content := core.Dynamic(func(cx *core.Scope) core.Node {
		if len(s.preview) == 0 {
			return nil
		}
		a := s.preview[index.Get()]
		originalKey := s.imageKey(a, false)
		thumbnailKey := s.imageKey(a, true)
		data, _ := a["localData"].([]byte)
		if len(data) == 0 {
			data = s.images[originalKey]
		}
		dimensions := core.Size{Width: core.Points(number(a, "width")), Height: core.Points(number(a, "height"))}
		if len(data) > 0 {
			if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
				dimensions = core.Size{Width: core.Points(cfg.Width), Height: core.Points(cfg.Height)}
			}
		}
		pixels.Set(dimensions)
		original := core.NewSignalFunc(cx, data, nil)
		failure := core.NewSignal(cx, "")
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		target, p, session := s.target, str(s.selected, "providerId"), str(s.selected, "id")
		load := func() {
			failure.Set("")
			go func() {
				b, err := s.attachmentBytes(ctx, target, p, session, a, false)
				cfg, _, _ := image.DecodeConfig(bytes.NewReader(b))
				cx.Post(func() {
					if ctx.Err() != nil {
						return
					}
					if err != nil {
						failure.Set(err.Error())
						return
					}
					if cfg.Width > 0 && cfg.Height > 0 {
						pixels.Set(core.Size{Width: core.Points(cfg.Width), Height: core.Points(cfg.Height)})
					}
					original.Set(b)
					s.cacheImage(originalKey, b)
				})
			}()
		}
		if len(data) == 0 {
			load()
		}
		// The camera fits its content at up to 1:1. Give a small original a
		// larger, proportional frame when the user asks to fit the screen.
		viewport := core.NewSignal(cx, core.Size{})
		displayScale := core.NewMemo(cx, func() core.Points {
			size, area := pixels.Get(), viewport.Get()
			if !full.Get() || size.Width <= 0 || size.Height <= 0 {
				return 1
			}
			return max(1, min((area.Width-2)/size.Width, (area.Height-2)/size.Height))
		})
		img := core.Image{TestID: "preview-image", Label: str(a, "name"), SourceFunc: func() core.ImageSource {
			if b := original.Get(); len(b) > 0 {
				return core.ImageSource{Data: b}
			}
			s.read()
			return core.ImageSource{Data: s.images[thumbnailKey]}
		}, ResizeMode: core.Contain,
			OnLoad: func(size core.Size) {
				if size.Width > 0 && size.Height > 0 && (len(original.GetUntracked()) > 0 || dimensions.Width <= 0 || dimensions.Height <= 0) {
					pixels.Set(size)
				}
			},
			OnError: func(err error) {
				if len(original.GetUntracked()) > 0 {
					failure.Set(err.Error())
				}
			},
			StyleFunc: func() core.Style {
				size := pixels.Get()
				scale := displayScale.Get()
				return core.Style{Width: core.Pt(max(1, size.Width*scale)), Height: core.Pt(max(1, size.Height*scale)), FlexShrink: core.Shrink(0)}
			},
		}
		status := core.Dynamic(func(cx *core.Scope) core.Node {
			if !showTools() {
				s.read()
				if len(s.images[thumbnailKey]) > 0 {
					return nil
				}
			}
			if msg := failure.Get(); msg != "" {
				return core.View{StyleFunc: func() core.Style {
					return core.Style{Position: core.Absolute, Bottom: core.Pt(cx.Env().SafeArea().Bottom + 12), AlignSelf: core.AlignCenter, MaxWidth: core.Pct(92), Padding: core.All(8), Gap: 6, AlignItems: core.AlignCenter, Background: palette(cx).background, CornerRadius: 10}
				}, Children: []core.Node{label(cx, msg, 12, true), button(cx, "preview-retry", locales.For(cx).PreviewRetry(), lucide.RotateCcw, "outline", load)}}
			}
			if len(original.Get()) > 0 {
				return nil
			}
			visible := core.NewSignal(cx, false)
			stop := cx.AfterFunc(200*time.Millisecond, func() { visible.Set(true) })
			cx.Cleanup(func() { stop() })
			return core.Show{When: visible.Get, Then: func(cx *core.Scope) core.Node {
				return core.View{PointerEvents: core.PointerEventsNone, Style: core.Style{
					Position: core.Absolute, Top: core.Pt(0), Bottom: core.Pt(0), Left: core.Pt(0), Right: core.Pt(0), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter,
				}, Children: []core.Node{
					core.View{Style: core.Style{Width: core.Pt(38), Height: core.Pt(38), CornerRadius: 19, Background: core.RGB(0).Faded(.55), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, Children: []core.Node{
						ui.Spinner{TestID: "preview-loading", Label: locales.For(cx).PreviewLoading(), Size: 20, LineWidth: 2, Tint: func() core.Color { return core.RGB(0xffffff) }},
					}},
				}}
			}}
		})
		imageStyle := fill.Merge(core.Style{AlignSelf: core.AlignStretch})
		var imageView core.Node
		if touch {
			imageView = touchPhotoView(cx, img, pixels.Get, full.Get, toggleTools)
		} else {
			zoom := &camera.State{}
			currentCamera = zoom
			plane := camera.View{TestID: "preview-zoom", State: zoom, LabelFunc: func() string {
				return fmt.Sprintf("%s · %.0f%%", str(a, "name"), 100*zoom.Zoom()*float64(displayScale.Get()))
			}, Content: galleryPhoto(cx, img), MinZoom: .0001, MaxZoom: 16, FitMargin: 1, Style: imageStyle}
			surface := core.View{Style: imageStyle, OnLayout: func(b core.Bounds) { viewport.Set(b.Size) }, Children: []core.Node{plane}}
			imageView = surface
			if cx.Env().Desktop() && !s.mobileClient {
				copyError := core.NewSignal(cx, "")
				copyItem := copyImageMenuItem(func() { s.copyImage(a, original.GetUntracked(), copyError) })
				items := attachmentMenuActions(copyItem, canReveal, func() { s.revealAttachment(a) }, func() { s.download(a, downloadOrigin(ref)) })
				imageView = ui.ContextMenu{TestID: "preview-image-menu", Style: imageStyle,
					Trigger: core.View{Style: imageStyle, Children: []core.Node{surface, imageCopyErrorIndicator(cx, copyError)}}, Children: items}
			}
		}
		return core.View{Style: imageStyle, Children: []core.Node{imageView, status}}
	})
	var gallery core.Node = content
	if count > 1 {
		arrow := func(cx *core.Scope, delta int, overlay bool) core.Node {
			id, title, icon := "preview-next", l.PreviewNextImage(), lucide.ChevronRight
			if delta < 0 {
				id, title, icon = "preview-previous", l.PreviewPreviousImage(), lucide.ChevronLeft
			}
			v := button(cx, id, "", icon, "ghost", func() { move(delta) }).(core.View)
			v.Label = title
			if overlay {
				v.StyleFunc = nil
				v.Style = v.Style.Merge(core.Style{Width: core.Pt(44), Height: core.Pt(44), Color: core.RGB(0xffffff), Background: core.RGB(0x000000).Faded(.46), CornerRadius: 22})
			}
			return v
		}
		inlineArrow := func(delta int) core.Node {
			return core.Show{When: func() bool { return !edgeToEdge() }, Then: func(cx *core.Scope) core.Node { return arrow(cx, delta, false) }}
		}
		navigation := core.Show{When: func() bool { return edgeToEdge() && toolsShown.Get() }, Then: func(cx *core.Scope) core.Node {
			return core.View{PointerEvents: core.PointerEventsBoxNone, StyleFunc: func() core.Style {
				inset := cx.Env().SafeArea()
				return core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0), Top: core.Pt(0), Bottom: core.Pt(0), ZIndex: 1,
					Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Padding: core.Edges{Left: inset.Left + 6, Right: inset.Right + 6}}
			}, Children: []core.Node{arrow(cx, -1, true), arrow(cx, 1, true)}}
		}}
		gallery = core.View{Style: fill.Merge(core.Style{Direction: core.Row, AlignItems: core.AlignCenter}),
			Children: []core.Node{inlineArrow(-1), content, inlineArrow(1), navigation}}
	}
	var hint core.Node
	if !touch {
		s.loadGalleryPreferences()
		hint = s.galleryHint(cx, full.Get, count > 1)
		// Bind inside the modal so an editor behind it cannot consume these keys.
		view := gallery
		gallery = core.Func(func(cx *core.Scope) core.Node {
			cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() {
				s.learnGalleryShortcut(appdb.GalleryEscape)
				if full.GetUntracked() {
					toggleFull()
				} else {
					close()
				}
			})
			if count > 1 {
				switchImage := func(delta int) {
					move(delta)
					s.learnGalleryShortcut(appdb.GalleryArrows)
				}
				s.bindShortcut(cx, keyImageLeft, func() { switchImage(-1) })
				s.bindShortcut(cx, keyImageRight, func() { switchImage(1) })
			}
			return core.View{Ref: photoFocus, Focusable: func() bool { return true }, Label: l.ImagePreviewTitle(), Style: fill, Children: []core.Node{view}}
		})
	}
	return base.Dialog{TestID: "image-preview", NoCloseOnEscape: !touch, Android: core.AndroidModalProps{StatusBarTranslucent: true}, StatusBarFunc: func() core.StatusBarSetting {
		if edgeToEdge() {
			return core.StatusBarSetting{Hidden: core.ToggleOn, Immersive: core.ToggleOn}
		}
		return core.StatusBarSetting{}
	}, Label: l.ImagePreviewTitle(), Open: func() bool { return true }, OnOpen: func() {
		if !touch {
			photoFocus.Focus()
		}
	}, OnOpenChange: func(open bool, _ base.Reason) {
		if !open {
			close()
		}
	}, BackdropStyle: core.Style{Background: core.RGB(0x000000).Faded(0.7)}, PopupStyleFunc: func() core.Style {
		window := cx.Env().Window()
		p := palette(cx)
		if edgeToEdge() {
			return core.Style{Width: core.Pct(100), Height: core.Pct(100), Background: core.RGB(0x000000), Overflow: core.Hidden}
		}
		if full.Get() {
			insets := cx.Env().SafeArea()
			return core.Style{Width: core.Pct(100), Height: core.Pct(100), Padding: core.Edges{Left: max(8, insets.Left), Right: max(8, insets.Right), Top: max(8, insets.Top), Bottom: max(8, insets.Bottom)}, Background: p.background, Overflow: core.Hidden}
		}
		const padding core.Points = 12
		maxW, maxH := max(1, window.Width-16), max(1, window.Height-24)
		side := 2 * padding
		if count > 1 {
			side += 88
		}
		top := 2*padding + toolbarHeight.Get() + 6
		size := pixels.Get()
		width, height := maxW, maxH
		if size.Width > 0 && size.Height > 0 {
			scale := min(core.Points(1), max(1, maxW-side)/size.Width, max(1, maxH-top)/size.Height)
			width = min(maxW, max(400, size.Width*scale+side))
			height = min(maxH, max(top+40, size.Height*scale+top))
		}
		return core.Style{Width: core.Pt(width), Height: core.Pt(height), Padding: core.All(padding), Gap: 6, Background: p.background, BorderColor: p.border, BorderWidth: 1, CornerRadius: 14, Overflow: core.Hidden}
	}, Children: []core.Node{core.Show{When: showTools, Then: func(*core.Scope) core.Node { return toolbar }}, gallery, hint}}
}

func (s *State) scanPhoto(cx *core.Scope, done func(string)) {
	l := locales.For(cx)
	accept := func(files []core.PickedFile) {
		if len(files) == 0 {
			done("")
			return
		}
		data := files[0].Data
		go func() {
			img, _, e := image.Decode(bytes.NewReader(data))
			if e != nil {
				cx.Post(func() { done(l.ScanImageUnreadable()) })
				return
			}
			codes, e := goqr.Recognize(img)
			cx.Post(func() {
				if e != nil || len(codes) == 0 {
					done(l.ScanNoCode())
					return
				}
				for _, c := range codes {
					if s.acceptQR(string(c.Payload)) {
						return
					}
				}
				done(l.ScanWrongCode())
			})
		}()
	}
	cx.PickImages(core.PickOptions{Limit: 1}, accept)
}
func (s *State) acceptQR(code string) bool {
	if !strings.HasPrefix(code, "agenthub2:") {
		return false
	}
	b, e := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, "agenthub2:"))
	if e != nil {
		return false
	}
	v := Object{}
	if json.Unmarshal(b, &v) != nil || str(v, "service") == "" || str(v, "connectionId") == "" || str(v, "public") == "" {
		return false
	}
	s.scanned = v
	s.dialog.Set("connect")
	return true
}
