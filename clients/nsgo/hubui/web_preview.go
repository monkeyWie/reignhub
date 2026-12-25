package hubui

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/webpreview"
	"github.com/monkeyWie/reignhub/pkg/filelink"
	"github.com/nsgo-dev/nsgo/base"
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
					s.showNotice(s.messages().PreviewClearFailed())
				}
			})
		})
	}
}

type servicePreview struct {
	device  string
	visual  *visualizationPreview
	setup   *mobilePreviewSetup
	source  *url.URL
	mapping *webpreview.Mapping
}

func previewTitle(u *url.URL) string {
	if u.Scheme == "file" {
		return path.Base(u.Path)
	}
	return u.Host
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
			s.showNotice(s.messages().OpenRemoteDesktopFailed())
		}
	})
}

func (p servicePreview) samePage(other servicePreview) bool {
	if p.visual != nil || other.visual != nil {
		return p.visual == other.visual
	}
	return p.setup == other.setup && p.device == other.device && p.mapping == other.mapping && p.source.String() == other.source.String()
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
		title := s.messages().WebPreview()
		if p.visual != nil {
			title = p.visual.title
		} else {
			title = previewTitle(p.source)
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
	s.startPortForward(target, u, localPort, source, true, nil)
}

func (s *State) forwardService(target string, u *url.URL, localPort, source string, done func(error)) {
	s.startPortForward(target, u, localPort, source, false, done)
}

func (s *State) startPortForward(target string, u *url.URL, localPort, source string, openPreview bool, done func(error)) {
	fail := func(message string) {
		if done != nil {
			done(errors.New(message))
		} else {
			s.showNotice(message)
		}
	}
	if target == control.LocalTarget {
		if openPreview {
			s.displayPreview(servicePreview{device: target, source: u})
		}
		if done != nil {
			done(nil)
		}
		return
	}
	if isWeb() {
		fail(s.messages().PreviewNativeOnly())
		return
	}
	if target == "" {
		fail(s.messages().SelectServiceDevice())
		return
	}
	if d := s.device(); str(d, "id") == target {
		if !flag(d, "connected") {
			fail(s.messages().ConnectServiceDevice())
			return
		}
		if !flag(d, "webPreview") {
			fail(s.messages().UpdatePreviewHost())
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
				fail(s.messages().StopBeforePortChange())
				return
			}
			if openPreview {
				open(m.mapping)
			}
			if done != nil {
				done(nil)
			}
			return
		}
	}
	key := "port:" + target + "/" + origin
	if s.actionPending(key) {
		if done != nil {
			done(nil)
		}
		return
	}
	if len(s.portMappings)+len(s.pendingPorts) >= 32 {
		fail(s.messages().StopIdlePorts())
		return
	}
	setup, cancel := context.WithCancel(s.ctx)
	var preview *mobilePreviewSetup
	if openPreview && isMobile(s.cx) {
		preview = &mobilePreviewSetup{cancel: cancel, failed: core.NewSignal(s.cx, false), retry: func() { s.openService(target, u, localPort, source) }}
		s.displayPreview(servicePreview{device: target, source: u, setup: preview})
	}
	storageScope := ""
	if s.cx.Env().OS() == core.OSAndroid {
		storageScope = target
	}
	pending := &portMapping{device: target, origin: origin, source: source}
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
		current := s.mobilePreview.GetUntracked()
		if setup.Err() != nil || preview != nil && (current == nil || current.setup != preview) {
			if m, ok := v.(*webpreview.Mapping); ok && m != nil {
				m.Close()
			}
			if done != nil {
				done(setup.Err())
			}
			return
		}
		visible := s.target == target && s.sessionGeneration == generation
		if preview != nil && !visible {
			s.mobilePreview.Set(nil)
			s.previewFraction.Set(0)
		}
		if err != nil {
			if done != nil {
				done(errors.New(s.messages().ForwardingFailed() + err.Error()))
			} else if visible && preview != nil {
				preview.failed.Set(true)
			} else if visible {
				s.showNotice(s.messages().ForwardingFailed() + err.Error())
			}
			return
		}
		pending.mapping = v.(*webpreview.Mapping)
		s.portMappings = append(s.portMappings, *pending)
		if openPreview {
			if visible && preview != nil {
				// Keep the divider position, including a preview hidden during setup.
				s.mobilePreview.Set(&servicePreview{device: target, source: u, mapping: pending.mapping})
			} else if visible {
				open(pending.mapping)
			}
		}
		if done != nil {
			done(nil)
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

// Independent windows use their platform close control.
func previewToolbar(cx *core.Scope, heading core.Node, closePreview func(), actions ...core.Node) core.Node {
	msg := locales.For(cx)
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
		Children: []core.Node{center, controls}}
}

func previewFailure(cx *core.Scope, message string, retry func()) core.Node {
	title := label(cx, message, 14, true)
	title.TestID, title.Role = "web-preview-error", core.RoleStatus
	title.Style.TextAlign, title.Style.MaxWidth = core.TextAlignCenter, core.Pct(100)
	action := button(cx, "web-preview-retry", locales.For(cx).PreviewRetry(), lucide.RotateCcw, "outline", retry).(core.View)
	if ui.Touch(cx) {
		action.Style.MinHeight = core.Pt(44)
	}
	return core.View{Style: fill.Merge(core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 12, Padding: core.Symmetric(4, 16)}),
		Children: []core.Node{title, action}}
}

func (s *State) previewContent(cx *core.Scope, p servicePreview, closePreview, hide func()) []core.Node {
	msg := locales.For(cx)
	if v := p.visual; v != nil {
		browser := visualAction(cx, "web-preview-browser", msg.OpenPreviewInBrowser(), lucide.Globe, func() {
			address, err := webpreview.OpenDocument(s.ctx, v.browserDocument())
			if err != nil {
				s.showNotice(msg.WebLoadFailed() + err.Error())
				return
			}
			s.openPreviewBrowser(address)
		})
		ref := &core.Ref{}
		title := func() string { return v.title }
		loading, failed := core.NewSignal(cx, true), core.NewSignal(cx, false)
		reload := func() {
			if loading.GetUntracked() {
				return
			}
			failed.Set(false)
			loading.Set(true)
			ref.Load(core.WebHTML(v.page, ""))
		}
		view := v.webView(cx, ref, true, func() { loading.Set(false) }, func(error) { loading.Set(false); failed.Set(true) })
		snapshot := s.previewSnapshotButton(cx, "web-preview-snapshot", ref, true, func() bool { return loading.Get() || failed.Get() })
		failure := core.Dynamic(func(cx *core.Scope) core.Node {
			if !failed.Get() {
				return nil
			}
			return previewFailure(cx, msg.VisualizationUnavailable(), reload)
		})
		page := core.View{Style: fill, StyleFunc: func() core.Style {
			return core.Style{Display: choose(failed.Get(), core.DisplayNone, core.DisplayFlex)}
		}, Children: []core.Node{view}}
		if hide != nil {
			bar := mobilePreviewToolbar(cx, title, closePreview, hide, reload, loading.Get, browser, snapshot)
			return []core.Node{mobilePreviewViewport(cx, page, loading.Get, failure), bar}
		}
		bar := previewToolbar(cx, singleLine(cx, title, 14, false), closePreview, v.layoutControl(cx, "switch-expanded-visualization-layout"), snapshot, browser)
		return []core.Node{bar, page, failure}
	}
	current := p.source
	if p.mapping != nil {
		current = p.mapping.URL(current)
	}
	title := core.NewSignal(cx, previewTitle(choose(hide != nil, p.source, current)))
	loading := core.NewSignal(cx, true)
	loadError := core.NewSignal(cx, "")
	var ref core.Ref
	browserButton := visualAction(cx, "web-preview-browser", msg.OpenPreviewInBrowser(), lucide.Globe, func() {
		if current.Scheme == "file" {
			file := filelink.Resolve("file://"+current.EscapedPath(), "")
			if !localHTMLFile(file) {
				s.showNotice(msg.OpenRemoteDesktopFailed())
				return
			}
			cx.OpenFile(core.SharedFile{Path: file}, func(ok bool, err error) {
				if !ok || err != nil {
					s.showNotice(msg.OpenRemoteDesktopFailed())
				}
			})
			return
		}
		s.openPreviewBrowser(current.String())
	})
	retry := func() {
		if loading.GetUntracked() {
			return
		}
		loading.Set(true)
		if loadError.GetUntracked() != "" {
			loadError.Set("")
			ref.Load(core.WebSrc(current.String()))
		} else {
			ref.Reload()
		}
	}
	heading := core.Group{core.Dynamic(func(cx *core.Scope) core.Node {
		if !loading.Get() {
			return nil
		}
		return actionSpinner(cx, "web-preview-loading", msg.ConnectingWebService(), false, 14)
	}), singleLine(cx, title.Get, 14, false)}
	snapshot := s.previewSnapshotButton(cx, "web-preview-snapshot", &ref, false, func() bool { return loading.Get() || loadError.Get() != "" })
	failure := core.Dynamic(func(cx *core.Scope) core.Node {
		if loadError.Get() == "" {
			return nil
		}
		return previewFailure(cx, loadError.Get(), retry)
	})
	store := devicePreviewStore(cx, p.device)
	localFile := p.source.Scheme == "file"
	if localFile {
		store = ""
	}
	view := core.WebView{TestID: "service-webview", Label: msg.WebPreview(), Style: fill, Ref: &ref,
		// Keep the same native page and profile for retry, but give its
		// entire viewport to the error state while the load has failed.
		StyleFunc: func() core.Style {
			return core.Style{Display: choose(loadError.Get() != "", core.DisplayNone, core.DisplayFlex)}
		},
		Source: core.WebSrc(current.String()), PinchZoom: true, DataStore: store, Incognito: store == "" && cx.Env().OS() != core.OSAndroid,
		OnLoadStart: func(core.WebNavigation) { loadError.Set(""); loading.Set(true) },
		OnLoad:      func(core.WebNavigation) { loading.Set(false) },
		OnNavigationStateChange: func(nav core.WebNavigation) {
			u, err := url.Parse(nav.URL)
			if err != nil || u.User != nil {
				return
			}
			web := u.Host != "" && (u.Scheme == "http" || u.Scheme == "https")
			file := localFile && u.Scheme == "file" && u.Host == "" && filelink.IsHTML(u.Path)
			if !web && !file {
				return
			}
			current = u
			if hide != nil && p.mapping != nil && u.Host == p.mapping.URL(p.source).Host {
				title.Set(previewTitle(p.source))
			} else if hide == nil && nav.Title != "" {
				title.Set(nav.Title)
			} else {
				title.Set(previewTitle(current))
			}
		},
		OnError: func(error) {
			loading.Set(false)
			switch {
			case current.Scheme == "file":
				loadError.Set(msg.WebFileUnavailable())
			case p.mapping != nil && current.Host == p.mapping.URL(p.source).Host:
				loadError.Set(msg.WebServiceUnavailable())
			default:
				if _, err := webpreview.Parse(current.String()); err == nil {
					loadError.Set(msg.LocalWebServiceUnavailable())
				} else {
					loadError.Set(msg.WebPageUnavailable())
				}
			}
		},
	}
	if hide != nil {
		bar := mobilePreviewToolbar(cx, title.Get, closePreview, hide, retry, loading.Get, browserButton, snapshot)
		return []core.Node{mobilePreviewViewport(cx, view, loading.Get, failure), bar}
	}
	bar := previewToolbar(cx, heading, closePreview, snapshot, browserButton)
	return []core.Node{bar, failure, view}
}

func portInput(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New(locales.Current().EnterServicePortOrURL())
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
	v := contextualIconButton(cx, "ports", s.messages().Ports(), lucide.Cable, func() { s.dialog.Set("ports") })
	v.Desktop.WindowDrag = core.WindowDragOff
	return v
}
