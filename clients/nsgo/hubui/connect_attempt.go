package hubui

import (
	"context"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

type connectionStep struct {
	connectivity.Progress
	at time.Time
}

type connectAttempt struct {
	mode                            *connectivity.RouteMode
	probes                          connectivity.ProbeNodes
	addresses                       connectivity.CandidateAddresses
	candidates                      map[string]connectivity.Progress
	directory, availability         connectionStep
	signalObserved, signalAttempted bool
	events                          []connectionStep
	target                          string
	complete                        bool
	savedPairing                    bool
	params                          Object
	cancel                          context.CancelFunc
	step                            connectivity.Progress
	started, finished               time.Time
	active                          bool
	err                             string
}

func (s *State) connect(p Object) {
	if a := s.connectAttempt; a != nil && a.active {
		s.dialog.Set("connecting")
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	ctx, mode := connectivity.WithRouteMode(ctx, flag(p, "relayOnly"))
	a := &connectAttempt{mode: mode, params: copyObject(p), cancel: cancel, active: true, started: time.Now(), step: connectivity.Progress{Stage: "service", Message: "正在连接服务并验证本机身份", Timeout: connectivity.StageTimeout}}
	a.inherit(s.connectAttempt)
	if s.connectAttempt != nil {
		a.record(connectivity.Progress{ID: "retry", Stage: "retry", Message: "手动重试连接", State: "info"})
	}
	a.record(a.step)
	s.connectAttempt = a
	s.error = ""
	s.showNotice("")
	s.dialog.Set("connecting")
	s.changed()
	ctx = connectivity.WithProgress(ctx, func(p connectivity.Progress) {
		s.cx.Post(func() {
			if s.ctx.Err() == nil && a.complete && a.target != "" && s.connection(a.target).attempt != a {
				s.logConnection(a.target, p.Stage, p.Message, p.Detail, p.State)
				s.changed()
				return
			}
			if s.ctx.Err() != nil || (s.connectAttempt != a && (a.target == "" || s.connection(a.target).attempt != a)) || !a.active && !a.complete {
				return
			}
			a.record(p)
			s.changed()
		})
	})
	go func() {
		v, err := s.api.Call(ctx, "client.connect", a.params, "", nil)
		finished := time.Now()
		cancel()
		s.cx.Post(func() {
			if s.ctx.Err() != nil || s.connectAttempt != a || !a.active {
				return
			}
			a.finish(finished, err)
			if err != nil {
				a.err = err.Error()
				s.changed()
				return
			}
			a.complete = true
			s.closeDialog()
			devices := objects(v)
			for _, d := range devices {
				if str(d, "connectionId") == strings.NewReplacer(" ", "", "-", "").Replace(str(p, "code")) && str(d, "service") == str(p, "service") {
					a.target = str(d, "id")
					s.connection(a.target).attempt = a
					s.devicePairingVersion++
					s.acceptConnection(a.target, devices)
					if s.target != a.target {
						s.navigation.record(nil)
						s.restoreSession = nil
					}
					s.selectDevice(a.target)
					s.reconcileRouteMode(a.target, a, d)
					break
				}
			}
			s.changed()
			s.poll()
		})
	}()
}

func (s *State) closeConnectAttempt() {
	if a := s.connectAttempt; a != nil {
		if a.active {
			a.stop("用户取消连接")
		}
	}
	s.connectAttempt = nil
	s.closeDialog()
	s.changed()
}

func connectionFailure(a *connectAttempt) (string, string) {
	raw := strings.ToLower(a.err)
	switch {
	case strings.Contains(raw, "登录并绑定") || strings.Contains(raw, "account_required"):
		return "此服务要求登录", "请先在被控电脑上的 ReignHub 中登录并绑定账号，或改用允许免登录的自建服务。"
	case strings.Contains(raw, "离线") || strings.Contains(raw, "host_offline"):
		return "被控电脑不在线", "请打开电脑上的 ReignHub，确认电脑联网，且两端使用同一个服务地址。"
	case strings.Contains(raw, "找不到") || strings.Contains(raw, "device_not_found"):
		return "找不到这台设备", "请检查设备 ID，并确认手机与电脑使用相同的服务地址。"
	case strings.Contains(raw, "主机拒绝") || strings.Contains(raw, "授权被拒绝") || strings.Contains(raw, "密码错误"):
		return "连接未获授权", "请检查访问密码，或在电脑上的 ReignHub 中允许连接。"
	case a.mode != nil && a.mode.RelayOnly() && len(a.candidates) > 0:
		return "中继连接未建立", "请检查中继节点和中继权限，或关闭强制中继再试。"
	case strings.Contains(raw, "中继权限") || strings.Contains(raw, "不包含中继"):
		return "直连未能建立", "当前网络未能建立直连，且此服务未授予中继权限。可换用同一局域网，或使用支持中继的服务后重试。"
	case a.step.Stage == "approval":
		return "等待授权未完成", "请检查电脑上的 ReignHub 是否收到了连接申请，并点击允许；也可以使用电脑设置的访问密码。"
	case a.directory.Detail == "unreachable":
		return "无法访问中控服务器", "请检查当前网络和两端使用的服务地址。"
	case a.directory.Detail == "denied":
		return "中控服务器拒绝访问", "请检查当前设备在此服务上的授权。"
	case a.directory.Detail == "error":
		return "中控服务响应异常", "可复制日志查看服务返回的错误。"
	case a.signalAttempted && !a.signalObserved:
		return "信令连接未建立", "请检查服务地址，以及网络是否允许 WebSocket 连接。"
	case a.step.Stage == "direct":
		return "连接验证未完成", "请检查电脑是否仍在线，或切换网络后重试。"
	default:
		return "设备连接未完成", "请确认电脑上的 ReignHub 保持运行，再重新连接。"
	}
}

// Retain the preceding failure and node results when the user retries.
func (a *connectAttempt) inherit(previous *connectAttempt) {
	if previous == nil {
		return
	}
	a.events = append(a.events, previous.events...)
	if previous.err != "" {
		a.record(connectivity.Progress{Stage: "retry", Message: "上一轮连接失败", Detail: previous.err, State: "warning"})
	}
}

func (a *connectAttempt) record(p connectivity.Progress) {
	if p.Stage == "address" {
		a.addresses.Observe(p.Address, nil)
		return
	}
	a.events = appendDiagnostic(a.events, p)
	a.probes.Observe(p)
	if p.Timeout > 0 {
		a.step = p
	}
	switch p.Stage {
	case "candidate":
		if a.candidates == nil {
			a.candidates = map[string]connectivity.Progress{}
		}
		a.candidates[p.ID] = p
	case "directory":
		a.directory = connectionStep{p, time.Now()}
	case "directory-device":
		a.availability = connectionStep{p, time.Now()}
	case "signal":
		a.signalAttempted = true
		if p.ID == "signal" && p.State == "success" {
			a.signalObserved = true
		}
	}

}

func (s *State) connectAttemptView(cx *core.Scope) core.Node {
	return s.connectionPanel(cx, "", s.connectAttempt, true)
}

// Pairing, connection status and every retry share this one compact panel.
func (s *State) connectionPanel(cx *core.Scope, id string, a *connectAttempt, initial bool) core.Node {
	close := s.closeDialog
	if initial {
		close = s.closeConnectAttempt
	}
	msgs := locales.For(cx)
	d := ui.Dialog{TestID: choose(initial, "dialog-connecting", "dialog-connection-status"), Label: msgs.NetworkStatus(), Open: func() bool { return true }, NoCloseOnBackdropPress: !ui.Touch(cx) || initial && a != nil && a.active,
		OnOpenChange: func(v bool, _ base.Reason) {
			if !v {
				close()
			}
		}, Style: core.Style{Width: core.Pt(448), MaxWidth: core.Pct(96)}}
	d.Children = []core.Node{s.connectionOverview(cx, id, a)}

	if a != nil && a.active {
		approval := core.NewMemo(cx, func() string {
			s.read()
			if a.step.Stage == "approval" {
				return a.step.Message
			}
			return ""
		})
		d.Children = append(d.Children, core.Dynamic(func(cx *core.Scope) core.Node {
			if tip := approval.Get(); tip != "" {
				return label(cx, tip, 12, true)
			}
			return nil
		}))
	} else if a != nil && a.err != "" && a.err != context.Canceled.Error() {
		summary, hint := connectionFailure(a)
		d.Children = append(d.Children, core.View{Style: core.Style{Gap: 3}, Children: []core.Node{label(cx, summary, 13, false), label(cx, hint, 12, true)}})
	}
	var actions []core.Node
	if initial && a != nil && !a.active && !a.complete {
		actions = append(actions, button(cx, "connect-edit", msgs.NetworkEdit(), nil, "outline", func() { s.scanned = a.retryParams(); s.connectAttempt = nil; s.dialog.Set("connect") }))
	}
	actions = append(actions, spacer())
	if a != nil || id != "" && id != "local" {
		relay := s.routeModeSwitch(cx, id, a)
		actions = append(actions, row(label(cx, relay.Label, 13, false), relay))
	}
	switch {
	case a != nil && a.active:
		actions = append(actions, button(cx, "connect-cancel", msgs.CancelRemoval(), nil, "outline", func() {
			if id != "" {
				s.cancelDeviceAttempt(id, "用户取消连接")
				s.connection(id).established = false
			} else {
				a.stop("用户取消连接")
			}
			close()
			s.changed()
		}))
	case initial && a != nil && !a.complete:
		actions = append(actions, button(cx, "connect-retry", msgs.NetworkRetry(), lucide.RefreshCw, "primary", func() { s.connect(a.retryParams()) }))
	case id != "":
		actions = append(actions, button(cx, "connection-retry", msgs.NetworkRetry(), lucide.RefreshCw, "primary", func() { s.reconnectDevice(id) }))
	}
	if len(actions) > 1 {
		d.Footer = []core.Node{row(actions...)}
	}
	if !ui.Touch(cx) {
		d.Children = []core.Node{core.Scroll{TestID: "connection-body", Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{core.View{Style: core.Style{Gap: 12}, Children: d.Children}}}}
	}
	header := core.View{Style: core.Style{Gap: 10, FlexShrink: core.Shrink(0)}, Children: []core.Node{
		s.connectionHeader(cx, id, a, d.TestID, close),
		core.Show{When: func() bool {
			s.read()
			return id != "" && id != "local" && s.connectionReady(id)
		}, Then: func(cx *core.Scope) core.Node { return s.networkCard(cx, id) }},
	}}
	return modalWithHeader(cx, d, header)
}

func (a *connectAttempt) finish(at time.Time, err error) {
	a.active, a.complete, a.finished = false, err == nil, at
	if err != nil {
		a.err = err.Error()
	}
}

func (a *connectAttempt) stop(reason string) {
	a.finish(time.Now(), context.Canceled)
	a.record(connectivity.Progress{ID: "cancel", Stage: "cancel", Message: reason, State: "info"})
	if a.cancel != nil {
		a.cancel()
	}
}
