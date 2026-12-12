package hubui

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/webpreview"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

type portMapping struct {
	device, origin, source string
	mapping                *webpreview.Mapping
}

func (s *State) forgetPreviews(device string) {
	if device == "" {
		return
	}
	for pending, cancel := range s.pendingPorts {
		if pending.device == device {
			cancel()
		}
	}
	for win, p := range s.previewWindows {
		if p.owner() == device {
			win.Close()
		}
	}
	if p := s.mobilePreview.GetUntracked(); p != nil && p.owner() == device {
		s.mobilePreview.Set(nil)
		s.previewFraction.Set(0)
	}
	if s.webPreview.owner() == device {
		s.webPreview = servicePreview{}
		if s.dialog.GetUntracked() == "web-preview" {
			s.closeDialog()
		}
	}
	s.portMappings = slices.DeleteFunc(s.portMappings, func(m portMapping) bool {
		if m.device != device {
			return false
		}
		s.releasePreviewMapping(m.mapping)
		m.mapping.Close()
		return true
	})
	if profile := devicePreviewStore(s.cx, device); profile != "" {
		// Allow native child windows to release their profile before deletion.
		s.cx.RequestAnimationFrame(func(time.Time) {
			s.cx.DeleteWebsiteDataStore(profile, func(err error) {
				if err != nil {
					s.showNotice(locales.For(s.cx).PreviewClearFailed())
				}
			})
		})
	}
}

type servicePreview struct {
	device  string
	visual  *visualizationPreview
	source  *url.URL
	mapping *webpreview.Mapping
}

func (p servicePreview) owner() string {
	if p.visual != nil {
		return p.visual.device
	}
	return p.device
}

func previewProfile(device string) string {
	if device == "" {
		return ""
	}
	return "reign-" + hashBytes([]byte(device))[:32]
}

func devicePreviewStore(cx *core.Scope, device string) string {
	env := cx.Env()
	switch env.OS() {
	case core.OSMacOS:
		if !env.OSVersion().AtLeast(14, 0) {
			return ""
		}
	case core.OSIOS:
		if !env.OSVersion().AtLeast(17, 0) {
			return ""
		}
	case core.OSWindows, core.OSLinux:
	default:
		return ""
	}
	return previewProfile(device)
}

func (s *State) openPreviewBrowser(address string) {
	s.cx.OpenURL(address, func(ok bool) {
		if !ok {
			s.showNotice(locales.For(s.cx).OpenRemoteDesktopFailed())
		}
	})
}

func (p servicePreview) samePage(other servicePreview) bool {
	if p.visual != nil || other.visual != nil {
		return p.visual == other.visual
	}
	return p.device == other.device && p.mapping == other.mapping && p.source.String() == other.source.String()
}

func (s *State) displayPreview(p servicePreview) {
	if isMobile(s.cx) {
		s.cx.DismissKeyboard()
		s.dialog.Set("")
		if current := s.mobilePreview.GetUntracked(); current == nil || !p.samePage(*current) {
			s.mobilePreview.Set(&p)
		}
		s.previewFraction.Set(choose(p.visual != nil, float32(1), initialPreviewFraction))
		return
	}
	if !isWeb() && desktop.IsAvailable(s.cx) {
		for win, opened := range s.previewWindows {
			if p.samePage(opened) && !win.Closed() {
				win.Focus()
				return
			}
		}
		title := locales.For(s.cx).WebPreview()
		if p.visual != nil {
			title = p.visual.title
		} else {
			title = p.source.Host
		}
		win := desktop.OpenWindow(s.cx, desktop.WindowOptions{Title: title, Width: 1024, Height: 740}, func(cx *core.Scope) core.Node {
			window := desktop.CurrentWindow(cx)
			cx.Cleanup(func() { delete(s.previewWindows, window) })
			cx.SetTheme(s.cx.Theme())
			return core.View{TestID: "web-preview-window", Style: fill, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: s.previewContent(cx, p, nil, nil)}
		})
		if win != nil {
			if s.previewWindows == nil {
				s.previewWindows = make(map[*core.Window]servicePreview)
			}
			s.previewWindows[win] = p
			return
		}
	}
	s.webPreview = p
	s.dialog.Set("web-preview")
}

func (s *State) openService(target string, u *url.URL, localPort, source string) {
	if target == control.LocalTarget {
		s.displayPreview(servicePreview{device: target, source: u})
		return
	}
	if isWeb() {
		s.showNotice(locales.For(s.cx).PreviewNativeOnly())
		return
	}
	if target == "" {
		s.showNotice(locales.For(s.cx).SelectServiceDevice())
		return
	}
	if d := s.device(); str(d, "id") == target {
		if !flag(d, "connected") {
			s.showNotice(locales.For(s.cx).ConnectServiceDevice())
			return
		}
		if !flag(d, "webPreview") {
			s.showNotice(locales.For(s.cx).UpdatePreviewHost())
			return
		}
	}
	origin := webpreview.Origin(u)
	generation := s.sessionGeneration
	open := func(m *webpreview.Mapping) {
		s.displayPreview(servicePreview{device: target, source: u, mapping: m})
	}
	for _, m := range s.portMappings {
		if m.device == target && m.origin == origin {
			if localPort != "" && m.mapping.Port() != localPort {
				s.showNotice(locales.For(s.cx).StopBeforePortChange())
				return
			}
			open(m.mapping)
			return
		}
	}
	key := "port:" + target + "/" + origin
	if s.actionPending(key) {
		return
	}
	if len(s.portMappings)+len(s.pendingPorts) >= 32 {
		s.showNotice(locales.For(s.cx).StopIdlePorts())
		return
	}
	s.showNotice(locales.For(s.cx).ConnectingWebService())
	storageScope := ""
	if s.cx.Env().OS() == core.OSAndroid {
		storageScope = target
	}
	pending := &portMapping{device: target, origin: origin, source: source}
	setup, cancel := context.WithCancel(s.ctx)
	if s.pendingPorts == nil {
		s.pendingPorts = map[*portMapping]context.CancelFunc{}
	}
	s.pendingPorts[pending] = cancel
	s.runActionResult(setup, key, false, func(ctx context.Context) (any, error) {
		if _, err := rpc(ctx, s.api, target, "", "", "preview.check", Object{"params": Object{"url": origin}}); err != nil {
			return nil, err
		}
		return webpreview.Listen(s.ctx, u, localPort, storageScope, func(ctx context.Context, method string, p webpreview.Request) (webpreview.Response, error) {
			v, err := rpc(ctx, s.api, target, "", "", method, Object{"params": p})
			var response webpreview.Response
			if err != nil {
				return response, err
			}
			b, err := json.Marshal(v)
			if err == nil {
				err = json.Unmarshal(b, &response)
			}
			return response, err
		})
	}, func(v any, err error) {
		delete(s.pendingPorts, pending)
		defer cancel()
		if setup.Err() != nil {
			if m, ok := v.(*webpreview.Mapping); ok {
				m.Close()
			}
			return
		}
		visible := s.target == target && s.sessionGeneration == generation
		if err != nil {
			if visible {
				s.showNotice(locales.For(s.cx).ForwardingFailed() + err.Error())
			}
			return
		}
		pending.mapping = v.(*webpreview.Mapping)
		s.portMappings = append(s.portMappings, *pending)
		if visible {
			s.showNotice("")
			open(pending.mapping)
		}
	})
}
func (s *State) previewDialog(cx *core.Scope) core.Node {
	msg := locales.For(cx)
	preview := s.webPreview
	title := msg.WebPreview()
	if preview.visual != nil {
		title = preview.visual.title
		cx.Cleanup(func() {
			if s.webPreview.visual == preview.visual {
				s.webPreview = servicePreview{}
			}
		})
	}
	return base.Dialog{TestID: "web-preview", Label: title, Open: func() bool { return true },
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				s.closeDialog()
			}
		},
		PopupStyle:     core.Style{Width: core.Pct(100), Height: core.Pct(100)},
		PopupStyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} },
		Children:       s.previewContent(cx, s.webPreview, s.closeDialog, nil),
	}
}

// Independent windows use their platform close control. Embedded previews
// supply close and, on mobile, hide actions of their own.
func previewToolbar(cx *core.Scope, heading core.Node, closePreview, hide func(), actions ...core.Node) core.Node {
	msg := locales.For(cx)
	var leading core.Node
	if hide != nil {
		leading = visualAction(cx, "hide-web-preview", msg.HideWebPreview(), lucide.ChevronDown, hide)
	}
	if closePreview != nil {
		actions = append(actions, visualAction(cx, "close-web-preview", msg.CloseWebPreview(), lucide.X, closePreview))
	}
	controls := core.View{Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOff},
		Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, FlexShrink: core.Shrink(0), Padding: core.Edges{Right: 4}}, Children: actions}
	center := core.View{Style: fill.Merge(core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 6}), Children: []core.Node{heading}}
	if closePreview == nil {
		return windowTitleBar(cx, "web-preview-toolbar", center, controls)
	}
	return core.View{TestID: "web-preview-toolbar", Style: core.Style{Height: core.Pt(48), FlexShrink: core.Shrink(0), Direction: core.Row, AlignItems: core.AlignCenter, Padding: core.Edges{Left: 4}},
		Children: []core.Node{leading, center, controls}}
}

func (s *State) previewContent(cx *core.Scope, p servicePreview, closePreview, hide func()) []core.Node {
	msg := locales.For(cx)
	if v := p.visual; v != nil {
		browser := visualAction(cx, "web-preview-browser", msg.OpenPreviewInBrowser(), lucide.ExternalLink, func() {
			address, err := webpreview.OpenDocument(s.ctx, v.browserDocument())
			if err != nil {
				s.showNotice(msg.WebLoadFailed() + err.Error())
				return
			}
			s.openPreviewBrowser(address)
		})
		ref := &core.Ref{}
		bar := previewToolbar(cx, singleLine(cx, func() string { return v.title }, 14, false), closePreview, hide, v.layoutControl(cx, "switch-expanded-visualization-layout"), s.previewSnapshotButton(cx, "web-preview-snapshot", ref, true, nil), browser)
		return []core.Node{bar, v.webView(cx, ref, true, func(err error) { s.showNotice(msg.WebLoadFailed() + err.Error()) })}
	}
	current := p.source
	if p.mapping != nil {
		current = p.mapping.URL(current)
	}
	title := core.NewSignal(cx, current.Host)
	loading := core.NewSignal(cx, true)
	loadError := core.NewSignal(cx, "")
	var ref core.Ref
	browserButton := visualAction(cx, "web-preview-browser", msg.OpenPreviewInBrowser(), lucide.ExternalLink, func() {
		s.openPreviewBrowser(current.String())
	})
	heading := core.Group{core.Dynamic(func(cx *core.Scope) core.Node {
		if !loading.Get() {
			return nil
		}
		return actionSpinner(cx, "web-preview-loading", msg.PreviewLoading(), false, 14)
	}), singleLine(cx, title.Get, 14, false)}
	snapshot := s.previewSnapshotButton(cx, "web-preview-snapshot", &ref, false, func() bool { return loading.Get() || loadError.Get() != "" })
	bar := previewToolbar(cx, heading, closePreview, hide, snapshot, browserButton)
	failure := core.Dynamic(func(cx *core.Scope) core.Node {
		if loadError.Get() == "" {
			return nil
		}
		return row(dynamicText(cx, loadError.Get, 13, true), button(cx, "web-preview-retry", msg.PreviewRetry(), lucide.RotateCcw, "ghost", func() {
			ref.Load(core.WebSrc(current.String()))
		}))
	})
	store := devicePreviewStore(cx, p.device)
	view := core.WebView{TestID: "service-webview", Label: msg.WebPreview(), Style: fill, Ref: &ref,
		Source: core.WebSrc(current.String()), PinchZoom: true, DataStore: store, Incognito: store == "" && cx.Env().OS() != core.OSAndroid,
		OnLoadStart: func(core.WebNavigation) { loadError.Set(""); loading.Set(true) },
		OnLoad:      func(core.WebNavigation) { loading.Set(false) },
		OnNavigationStateChange: func(nav core.WebNavigation) {
			u, err := url.Parse(nav.URL)
			if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
				return
			}
			current = u
			if nav.Title != "" {
				title.Set(nav.Title)
			} else {
				title.Set(p.source.Host)
			}
		},
		OnError: func(err error) {
			loading.Set(false)
			loadError.Set(msg.WebLoadFailed() + err.Error())
		},
	}
	return []core.Node{bar, failure, view}
}

func portInput(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("请输入服务端口或地址")
	}
	if _, err := strconv.Atoi(raw); err == nil {
		raw = "localhost:" + raw
	}
	return webpreview.Parse(raw)
}
func (s *State) forwardedPortCount() int {
	s.read()
	n := 0
	for _, m := range s.portMappings {
		if m.device == s.target {
			n++
		}
	}
	return n
}

func (s *State) portsButton(cx *core.Scope) core.Node {
	if isWeb() {
		return nil
	}
	v := contextualIconButton(cx, "ports", locales.For(s.cx).Ports(), lucide.Cable, func() { s.dialog.Set("ports") })
	v.Desktop.WindowDrag = core.WindowDragOff
	return v
}
func (s *State) portsDialog(cx *core.Scope) core.Node {
	target := s.target
	local := target == control.LocalTarget
	shared := core.NewSignalFunc[[]string](cx, nil, nil)
	// Capture the selected history once when opening the panel. Rendering a
	// streaming message never starts a network request or allocates a mapping.
	var detected []string
	for _, m := range s.messageRows {
		for _, span := range serviceInlines(m.Text) {
			if link, ok := span.(textview.Link); ok {
				u, err := webpreview.Parse(link.URL)
				if err == nil && !slices.Contains(detected, webpreview.Origin(u)) {
					detected = append(detected, webpreview.Origin(u))
				}
			}
			if len(detected) == 32 {
				break
			}
		}
		if len(detected) == 32 {
			break
		}
	}
	loadError := core.NewSignal(cx, "")
	panelCtx, dispose := context.WithCancel(s.ctx)
	cx.Cleanup(dispose)
	refresh := func() {
		go func() {
			if target == "" {
				return
			}
			ctx, cancel := context.WithTimeout(panelCtx, 8*time.Second)
			defer cancel()
			v, err := rpc(ctx, s.api, target, "", "", "preview.list", nil)
			s.cx.Post(func() {
				if panelCtx.Err() != nil {
					return
				}
				if err != nil {
					loadError.Set(locales.For(s.cx).PortListFailed())
					return
				}
				loadError.Set("")
				var origins []string
				if entries, ok := v.([]any); ok {
					for _, entry := range entries {
						if raw, ok := entry.(string); ok {
							origins = append(origins, raw)
						}
					}
				}
				shared.Set(origins)
			})
		}()
	}
	refresh()
	port, localPort := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	add := func() {
		u, err := portInput(port.Get())
		if err != nil {
			s.showNotice(err.Error())
			return
		}
		if local {
			s.call("share-port", "host.preview.share", Object{"url": u.String()}, func(any) { port.Set(""); refresh() })
			return
		}
		s.openService(target, u, strings.TrimSpace(localPort.Get()), locales.For(s.cx).ManualPort())
	}
	entry := func(id, title string, val *core.Signal[string]) core.Node {
		return formInput{TestID: id, Label: title, Placeholder: title, Value: val.Get, OnChange: val.Set, OnSubmit: func(string) { add() }, Style: core.Style{Height: core.Pt(36)}}
	}
	fields := []core.Node{entry("service-port", locales.For(s.cx).PortOfService(), port)}
	if !local {
		fields = append(fields, entry("local-port", locales.For(s.cx).PortOnController(), localPort))
	}
	submit := button(cx, "add-port", choose(local, locales.For(s.cx).SharePort(), locales.For(s.cx).ForwardAndOpen()), lucide.Plus, "outline", add)
	list := core.Dynamic(func(cx *core.Scope) core.Node {
		s.read()
		children := []core.Node{}
		shown := map[string]bool{}
		for _, m := range s.portMappings {
			if m.device != target {
				continue
			}
			shown[m.origin] = true
			u, _ := webpreview.Parse(m.origin)
			stop := func() {
				s.releasePreviewMapping(m.mapping)
				m.mapping.Close()
				s.portMappings = slices.DeleteFunc(s.portMappings, func(it portMapping) bool { return it.mapping == m.mapping })
				s.changed()
			}
			children = append(children, row(core.View{Style: fill, Children: []core.Node{label(cx, m.origin, 13, false), label(cx, m.source+" · "+m.mapping.Origin, 12, true)}},
				contextualIconButton(cx, "copy-port", locales.For(s.cx).CopyPreviewOrigin(), lucide.Copy, func() { s.copy(m.mapping.Origin) }),
				contextualIconButton(cx, "open-port", locales.For(s.cx).OpenWebService(), lucide.ExternalLink, func() { s.openService(target, u, "", m.source) }),
				contextualIconButton(cx, "stop-port", locales.For(s.cx).StopForwarding(), lucide.X, stop)))
		}
		for _, origin := range shared.Get() {
			if shown[origin] {
				continue
			}
			shown[origin] = true
			u, err := webpreview.Parse(origin)
			if err != nil {
				continue
			}
			line := []core.Node{label(cx, origin, 13, false), spacer(), contextualIconButton(cx, "open-shared-port", locales.For(s.cx).OpenWebService(), lucide.ExternalLink, func() { s.openService(target, u, "", locales.For(s.cx).PortFromDevice()) })}
			if local {
				line = append(line, contextualIconButton(cx, "unshare-port", locales.For(s.cx).UnsharePort(), lucide.X, func() { s.call("unshare-port", "host.preview.unshare", Object{"url": origin}, func(any) { refresh() }) }))
			}
			children = append(children, row(line...))
		}
		for _, origin := range detected {
			if !shown[origin] {
				u, _ := webpreview.Parse(origin)
				children = append(children, row(label(cx, origin, 13, false), spacer(), contextualIconButton(cx, "open-detected-port", locales.For(s.cx).OpenMessageService(), lucide.ExternalLink, func() { s.openService(target, u, "", locales.For(s.cx).PortFromMessage()) })))
			}
		}
		if warning := loadError.Get(); warning != "" {
			children = append(children, label(cx, warning, 13, true))
		} else if len(children) == 0 {
			children = append(children, label(cx, choose(target == "", locales.For(s.cx).SelectServiceDevice(), locales.For(s.cx).NoPorts()), 13, true))
		}
		return core.View{Style: core.Style{Gap: 6}, Children: children}
	})
	title := locales.For(cx).PortsLabel() + " · " + choose(local, locales.For(cx).LocalDevice(), deviceName(s.device()))
	if ui.Touch(cx) {
		return modalDialog(cx, ui.Dialog{TestID: "ports-panel", Title: title, Open: func() bool { return true },
			OnOpenChange: func(open bool, _ base.Reason) {
				if !open {
					s.closeDialog()
				}
			}, Children: append([]core.Node{list}, fields...), Footer: []core.Node{submit}}, s.closeDialog)
	}
	portList := core.Scroll{Style: core.Style{MaxHeight: core.Pt(240)}, Children: []core.Node{list}}
	fields = append(fields, submit)
	return base.Dialog{TestID: "ports-panel", Label: locales.For(s.cx).Ports(), Open: func() bool { return true }, OnOpenChange: func(open bool, _ base.Reason) {
		if !open {
			s.closeDialog()
		}
	},
		PopupStyle:     core.Style{Width: core.Pt(390), MaxWidth: core.Pct(96), MaxHeight: core.Pct(90), Padding: core.All(14), Gap: 8, CornerRadius: 12},
		PopupStyleFunc: func() core.Style { return core.Style{Background: palette(cx).elevated} },
		Children:       append([]core.Node{row(label(cx, title, 14, false), spacer(), contextualIconButton(cx, "close-ports", locales.For(s.cx).ClosePorts(), lucide.X, s.closeDialog)), portList}, fields...)}
}
