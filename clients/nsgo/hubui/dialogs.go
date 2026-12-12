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
	"strings"
	"time"

	"github.com/liyue201/goqr"
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/camera"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	qrcode "github.com/skip2/go-qrcode"
)

func (s *State) dialogView(cx *core.Scope, kind string) core.Node {
	if kind == "account" {
		return s.accountDialog(cx)
	}
	if kind == "ports" {
		return s.portsDialog(cx)
	}
	if kind == "web-preview" {
		return s.previewDialog(cx)
	}
	if id, ok := strings.CutPrefix(kind, "restart-agent:"); ok {
		return s.restartAgentDialog(cx, id)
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
	if (kind == "device" || kind == "forget") && s.deviceMenuTarget != "" {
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
		case kind == "forget":
			key = "confirm-forget:" + dialogTarget
		}
		return key != "" && s.actionPending(key)
	}
	title := ""
	children := []core.Node{}
	cancelButton := button(cx, "dialog-cancel", "取消", nil, "outline", close).(core.View)
	cancelButton.Label = ""
	cancelButton.LabelFunc = func() string { return choose(pending(), "关闭", "取消") }
	cancelButton.Children = []core.Node{dynamicText(cx, func() string { return choose(pending(), "关闭", "取消") }, 13, false)}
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
		title = "Agent 接入配置"
		idValue := ""
		if strings.HasPrefix(kind, "agent-config:") {
			idValue = strings.TrimPrefix(kind, "agent-config:")
		}
		def := object(s.agentDefinitions[idValue])
		if def == nil {
			def = Object{"name": "My ACP Agent", "protocol": "acp", "command": "", "args": []string{}, "env": Object{}}
		}
		initial, _ := json.MarshalIndent(def, "", "  ")
		id := core.NewSignal(cx, idValue)
		settings := core.NewSignal(cx, string(initial))
		children = append(children, label(cx, "Agent 在这台电脑上运行。先安装并登录对应 CLI；参数为 JSON 数组，每个元素是一个原样参数。", 13, true), field("agent-id", "Agent ID（如 my-agent）", id, false), editorInput{TestID: "agent-settings", Disabled: pending, Label: "Agent 配置 JSON", Value: settings.Get, OnChange: settings.Set, Multiline: true, Style: core.Style{Height: core.Pt(230), FontSize: 12}, StyleFunc: func() core.Style { return textInputStyle(cx) }}, label(cx, "支持 acp 和 pi。保存后重启 ReignHub 生效。环境变量只保存在本机，不会同步给控制端。", 12, true))
		footer = append(footer, s.actionButton(cx, "save-agent", "保存配置", nil, "primary", func() {
			var value Object
			if err := json.Unmarshal([]byte(settings.Get()), &value); err != nil {
				s.error = "配置 JSON 无效：" + err.Error()
				s.changed()
				return
			}
			s.call("save-agent", "host.agent.save", Object{"id": id.Get(), "agent": value}, func(any) { close(); s.showNotice("Agent 配置已保存，重启 ReignHub 后生效") })
		}))
	case kind == "session-access-help":
		help := sessionAccessHelp(s.error, s.failure)
		if help.Title == "" {
			return nil
		}
		title = "接入 Codex 后继续会话"
		for i, step := range help.Steps {
			children = append(children, label(cx, fmt.Sprintf("%d. %s", i+1, step), 13, false))
		}
		children = append(children, label(cx, "关闭这份指引不会执行重启，也不会自动重发消息。", 12, true))
		footer = []core.Node{button(cx, "session-help-done", "知道了", nil, "primary", close)}
	case kind == "connect":
		title = "连接设备"
		service := core.NewSignal(cx, serviceOrigin())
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
			children = append(children, field("connection-service", "服务地址（HTTP / HTTPS）", service, false))
		}
		children = append(children, codeField(cx, "connection-code", locales.For(cx).PairingDeviceID(), code, nil, nil, nil), field("connection-password", "访问密码（留空则请求主机确认）", password, true), ui.Checkbox{TestID: "relay-only", Text: locales.For(cx).NetworkRelayOnly(), Checked: relay.Get, OnChange: relay.Set}, label(cx, "当前设备会保存配对身份与会话缓存，请仅在可信设备上使用。", 12, true))
		submit := button(cx, "connect-submit", "连接", nil, "primary", func() {
			p := Object{"service": strings.TrimRight(strings.TrimSpace(service.Get()), "/"), "code": code.Get(), "password": password.Get(), "relayOnly": relay.Get(), "name": s.clientName}
			if s.scanned != nil {
				p["public"] = s.scanned["public"]
			}
			s.scanned = nil
			s.connect(p)
		}).(core.View)
		submit.Disabled = func() bool { return !completeCode(code.Get()) }
		footer = append(footer, submit)
	case kind == "service-settings" || kind == "password":
		url := str(s.host, "serviceUrl")
		if url == "" {
			url = serviceOrigin()
		}
		service := core.NewSignal(cx, url)
		name := core.NewSignal(cx, str(s.host, "name"))
		password := core.NewSignal(cx, "")
		if kind == "password" {
			title = "设置访问密码"
			children = append(children, field("access-password", "8–72 字节的访问密码", password, true))
		} else {
			title = "本机服务设置"
			children = append(children, button(cx, "account-settings", "账号与设备同步", nil, "outline", func() { s.dialog.Set("account") }))
			children = append(children, field("server-url", "服务地址", service, false), field("device-name", "设备名称", name, false), label(cx, "优先尝试 P2P 直连；允许中继时自动回退到所选服务的 WSS 中继。", 12, true))
		}
		footer = append(footer, s.actionButton(cx, "dialog-save", "保存", nil, "primary", func() {
			if kind == "password" {
				s.call("dialog-save", "host.password", Object{"password": password.Get()}, func(any) { close() })
			} else {
				s.call("dialog-save", "host.configure", Object{"serviceUrl": strings.TrimSpace(service.Get()), "name": strings.TrimSpace(name.Get())}, func(any) { close() })
			}
		}))
	case kind == "qr":
		title = "扫描连接这台电脑"
		code := s.pairingPayload(cx)
		children = append(children, pairingQRImage(cx, code, 250), label(cx, "扫码后仍需主机确认或密码授权。", 12, true), s.copyButton(cx, "copy-pairing", "复制连接信息", "outline", code, s.deviceQRUnavailable))
		footer = []core.Node{button(cx, "dialog-done", "完成", nil, "primary", close)}
	case kind == "local-access":
		title = locales.For(cx).AccessManagement()
		children = append(children, s.localAccess(cx))
		footer = nil
	case kind == "local":
		title = locales.For(s.cx).LocalManagement()
		d.Style.Width = core.Pt(740)
		children = append(children, core.View{Style: core.Style{MinHeight: core.Pt(0)}, StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(min(600, max(160, cx.Env().Window().Height-160)))}
		}, Children: []core.Node{s.local(cx)}})
		footer = nil
	case kind == "devices":
		return s.devicesDialog(cx, d, close)
	case kind == "device":
		return s.deviceDialog(cx, dialogTarget, d, close)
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
				s.showNotice(msgs.CacheCleared())
			})
		}))
	case kind == "text-preview":
		return s.textFileDialog(cx, s.textPreview, close)
	case kind == "forget":
		title = "移除设备？"
		children = append(children, label(cx, "删除本机保存的配对身份与该设备的消息、附件缓存和未发送草稿。", 13, false))
		id := dialogTarget
		footer = append(footer, busyButton(cx, "confirm-forget", "移除", nil, "primary", pending, func() {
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
				_, err := s.api.Call(ctx, "client.forget", Object{"id": id}, "", nil)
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
				if s.target == id {
					s.selectDevice("")
				}
				s.forgetDeviceTerminals(id)
				s.forgetPreviews(id)
				s.forgetDevicePermissions(id)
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
							u.cancelled.Store(true)
							if u.cancel != nil {
								u.cancel()
							}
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
				if s.draftWriter != nil {
					s.draftWriter.block(id, false)
				}
				s.poll()
			})
		}))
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
		return label(cx, "请求处理中，关闭窗口不会取消已提交的操作。", 12, true)
	}}, core.Show{When: func() bool { s.read(); return s.error != "" }, Then: func(cx *core.Scope) core.Node {
		return dynamicText(cx, func() string { s.read(); return s.error }, 12, false)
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
		terminal := ended.Get()
		title := choose(terminal, "连接请求已失效", "允许远程连接？")
		children := []core.Node{controllerIdentity(cx, func() Object { return request })}
		var footer []core.Node
		if terminal {
			children = append(children, label(cx, "此授权请求已过期或已被撤回。请在控制端重新发起连接。", 13, true))
		} else {
			children = append(children, label(cx, "请求访问这台电脑上的 Agent。", 13, false), label(cx, "设备指纹："+str(request, "fingerprint"), 11, true), label(cx, "允许后，此控制端可持续访问，直到你撤销授权。", 12, true))
			pending := func() bool { return s.actionPending("host-respond:" + id) }
			respond := func(allow bool) {
				s.runAction("host-respond:"+id, func(ctx context.Context) (any, error) {
					v, err := s.api.Call(ctx, "host.respond", Object{"id": id, "allow": allow}, "", nil)
					// The host can reject a stale local snapshot before its next poll.
					if err != nil && strings.Contains(err.Error(), "授权请求已过期") {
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
			footer = append(footer, busyButton(cx, "deny-host-request", "拒绝", nil, "outline", pending, func() { respond(false) }), busyButton(cx, "approve-host-request", "允许连接", nil, "primary", pending, func() { respond(true) }))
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
	if count > 1 {
		cx.OnKey("left", func() { move(-1) })
		cx.OnKey("right", func() { move(1) })
	}
	full := core.NewSignal(cx, false)
	touch := s.mobileClient || cx.Env().Idiom() == core.IdiomPhone || cx.Env().Idiom() == core.IdiomTablet
	edgeToEdge := func() bool { return touch && full.Get() }
	toolsShown := core.NewSignal(cx, false)
	showTools := func() bool { return !edgeToEdge() || toolsShown.Get() }
	toggleTools := func() { toolsShown.Set(!toolsShown.GetUntracked()) }
	ownsWindow := false
	leaveWindow := func() {
		if ownsWindow {
			desktop.SetFullScreen(cx, false)
			ownsWindow = false
		}
	}
	cx.Cleanup(leaveWindow)
	var currentCamera *camera.State
	toggleFull := func() {
		if currentCamera != nil {
			currentCamera.Fit()
		}
		if full.Get() {
			leaveWindow()
			full.Set(false)
			return
		}
		toolsShown.Set(false)
		full.Set(true)
		if (cx.Env().Desktop() || cx.Env().OS() == core.OSWeb) && !desktop.FullScreen(cx) {
			ownsWindow = true
			desktop.SetFullScreen(cx, true)
		}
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
	screenButton := core.Dynamic(func(cx *core.Scope) core.Node {
		if full.Get() {
			return tool(cx, "preview-fullscreen", "退出全屏", lucide.Minimize, toggleFull)
		}
		return tool(cx, "preview-fullscreen", "全屏预览", lucide.Maximize, toggleFull)
	})
	pixels := core.NewSignal(cx, core.Size{})
	toolbarHeight := core.NewSignal(cx, core.Points(36))
	ref := new(core.Ref)
	download := tool(cx, "preview-download", "下载图片", lucide.Download, func() {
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
		return tool(cx, "preview-reveal", "打开所在文件夹", lucide.FolderOpen, func() {
			if canReveal() {
				s.revealAttachment(s.preview[index.Get()])
			}
		})
	}}
	actionWidth := core.NewSignal(cx, core.Points(0))
	closeButton := tool(cx, "preview-close", "关闭图片预览", lucide.X, close)
	closeButton.Ref = new(core.Ref)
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
				if len(original.Get()) > 0 && failure.Get() == "" || len(s.images[thumbnailKey]) > 0 {
					return nil
				}
			}
			if msg := failure.Get(); msg != "" {
				return row(label(cx, msg, 12, true), button(cx, "preview-retry", locales.For(cx).PreviewRetry(), lucide.RotateCcw, "outline", load))
			}
			if len(original.Get()) == 0 {
				return label(cx, locales.For(cx).PreviewLoading(), 12, true)
			}
			return nil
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
			}, Content: img, MinZoom: .0001, MaxZoom: 16, FitMargin: 1, Style: imageStyle}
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
		statusArea := core.View{StyleFunc: func() core.Style {
			if edgeToEdge() {
				return core.Style{Position: core.Absolute, Bottom: core.Pt(cx.Env().SafeArea().Bottom + 8), AlignSelf: core.AlignCenter, Background: palette(cx).background, CornerRadius: 8}
			}
			return core.Style{}
		}, Children: []core.Node{status}}
		return core.View{Style: imageStyle, Children: []core.Node{imageView, statusArea}}
	})
	var gallery core.Node = content
	if count > 1 {
		arrow := func(cx *core.Scope, delta int, overlay bool) core.Node {
			id, title, icon := "preview-next", "下一张", lucide.ChevronRight
			if delta < 0 {
				id, title, icon = "preview-previous", "上一张", lucide.ChevronLeft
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
	return base.Dialog{TestID: "image-preview", Android: core.AndroidModalProps{StatusBarTranslucent: true}, StatusBarFunc: func() core.StatusBarSetting {
		if edgeToEdge() {
			return core.StatusBarSetting{Hidden: core.ToggleOn, Immersive: core.ToggleOn}
		}
		return core.StatusBarSetting{}
	}, Label: "图片预览", Open: func() bool { return true }, OnOpen: func() {
		if !touch {
			closeButton.Ref.Focus()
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
	}, Children: []core.Node{core.Show{When: showTools, Then: func(*core.Scope) core.Node { return toolbar }}, gallery}}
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
