package hubui

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"html"
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/pkg/messagecontent"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

// Keep each native visual mounted while a later paragraph streams.
func (s *State) visualMessageBody(cx *core.Scope, get func() Message, source func() string, body ui.TextView, document func(string) textview.Document) core.Node {
	type segment struct {
		key, text, path, title string
		wide                   bool
	}
	parts := core.NewMemoFunc(cx, func() []segment {
		raw := source()
		refs := messagecontent.Visualizations(raw)
		if len(refs) == 0 {
			return nil
		}
		var segments []segment
		pos := 0
		for i, ref := range refs {
			if before := raw[pos:ref.Start]; strings.TrimSpace(before) != "" {
				segments = append(segments, segment{key: fmt.Sprint("text-", i), text: before})
			}
			segments = append(segments, segment{key: fmt.Sprintf("visual-%d-%s", i, ref.Path), path: ref.Path, title: ref.Title, wide: ref.Wide})
			pos = ref.End
		}
		if after := raw[pos:]; strings.TrimSpace(after) != "" {
			segments = append(segments, segment{key: "tail", text: after})
		}
		return segments
	}, slices.Equal)
	return core.Show{When: func() bool { return len(parts.Get()) > 0 }, Else: func(*core.Scope) core.Node { return body }, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{MinWidth: core.Pt(0), Gap: 10}, Children: []core.Node{core.Each(parts.Get, func(p segment) string { return p.key }, func(cx *core.Scope, part func() segment, _ func() int) core.Node {
			p := core.Untracked(cx, part)
			if p.path != "" {
				return s.inlineVisualization(cx, get, p.path, p.title, func() bool { return part().wide })
			}
			v := body
			v.DocumentFunc = func() textview.Document { return document(part().text) }
			return v
		})}}
	}}
}

type visualAccess struct{}

func (visualAccess) Allows(r core.AccessRequest) bool {
	return r.Permission == core.AccessWebView && r.Method == ""
}
func (visualAccess) WebHosts() []string   { return nil }
func (visualAccess) WebSchemes() []string { return []string{"about"} }

//go:embed visualization_frame.html
var visualFrame string

//go:embed visualization_shell.html
var visualShell string

// The outer document owns sizing. The untrusted fragment only runs in a
// sandboxed frame with an opaque origin and cannot call application services.
func visualizationPage(fragment string, dark bool) string {
	frame := strings.Replace(visualFrame, "__COLOR_SCHEME__", choose(dark, "dark", "light"), 1)
	frame = strings.Replace(frame, "<!--fragment-->", fragment, 1)
	return strings.Replace(visualShell, "__FRAME__", html.EscapeString(frame), 1)
}

func (s *State) inlineVisualization(cx *core.Scope, get func() Message, path, title string, wide func() bool) core.Node {
	msg := locales.For(cx)
	if title == "" {
		title = msg.InteractivePreview()
	}
	target, providerID, session := s.target, str(s.selected, "providerId"), str(s.selected, "id")
	// Metadata can arrive after the streamed text. Subscribe to this export
	// alone so unrelated transcript refreshes keep the native page mounted.
	type resource struct {
		id, digest, state string
		size              int64
	}
	meta := core.NewMemo(cx, func() resource {
		for _, a := range get().Attachments {
			if str(a, "kind") == "visualization" && str(a, "source") == path {
				return resource{str(a, "id"), str(a, "sha256"), str(a, "state"), number(a, "size")}
			}
		}
		return resource{}
	})
	return core.View{TestID: "inline-visualization", Style: core.Style{Width: core.Pct(100), MinWidth: core.Pt(0)}, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			a := meta.Get()
			if a.state != "ready" || a.id == "" || a.size <= 0 || a.size > messagecontent.MaxVisualizationBytes {
				return label(cx, msg.VisualizationUnavailable(), 13, true)
			}
			return core.Untracked(cx, func() core.Node {
				ctx, cancel := context.WithCancel(s.ctx)
				cx.Cleanup(cancel)
				preview := core.NewSignal[*visualizationPreview](cx, nil)
				failed := core.NewSignal(cx, false)
				desktop := core.NewSignal(s.cx, !isMobile(cx) && cx.Env().Desktop() && wide())
				load := func() {
					failed.Set(false)
					go func() {
						b, e := s.attachmentBytes(ctx, target, providerID, session, Object{"id": a.id, "sha256": a.digest, "size": a.size, "state": a.state, "kind": "visualization"}, false)
						s.cx.Post(func() {
							if ctx.Err() != nil {
								return
							}
							if e != nil || len(b) == 0 || len(b) > messagecontent.MaxVisualizationBytes {
								failed.Set(true)
								return
							}
							preview.Set(&visualizationPreview{title: title, device: target, page: visualizationPage(string(b), s.cx.Dark()), desktop: desktop, views: make(map[*core.Ref]bool)})
						})
					}()
				}
				load()
				return core.Dynamic(func(cx *core.Scope) core.Node {
					if failed.Get() {
						return row(label(cx, msg.VisualizationUnavailable(), 13, true), button(cx, "retry-visualization", msg.PreviewRetry(), lucide.RotateCcw, "ghost", load))
					}
					v := preview.Get()
					if v == nil {
						return actionSpinner(cx, "visualization-loading", msg.PreviewLoading(), false, 16)
					}
					open := func() { s.displayPreview(servicePreview{visual: v}) }
					ref := &core.Ref{}
					header := row(glyph(cx, lucide.PanelsTopLeft, 14), singleLine(cx, func() string { return title }, 12, true), spacer(),
						v.layoutControl(cx, "switch-visualization-layout"), s.previewSnapshotButton(cx, "snapshot-visualization", ref, true, nil), visualAction(cx, "expand-visualization", msg.ExpandVisualization(), lucide.Maximize2, open))
					return core.View{Style: core.Style{Width: core.Pct(100), MinWidth: core.Pt(0), AlignSelf: core.AlignCenter, Gap: 4}, StyleFunc: func() core.Style {
						if !v.desktop.Get() {
							return core.Style{MaxWidth: core.Pt(360)}
						}
						return core.Style{}
					}, Children: []core.Node{header, v.webView(cx, ref, false, nil, func(error) { failed.Set(true) })}}
				})
			})
		}),
	}}
}

type visualizationPreview struct {
	title, device, page string
	desktop             *core.Signal[bool]
	widgetState         string
	views               map[*core.Ref]bool
}

func visualAction(cx *core.Scope, id, title string, icon func() *core.SVG, action func()) core.View {
	b := contextualIconButton(cx, id, title, icon, action)
	if !cx.Env().Desktop() {
		b.Style.Width, b.Style.Height = core.Pt(44), core.Pt(44)
	}
	return b
}

func (v *visualizationPreview) layoutControl(cx *core.Scope, id string) core.Node {
	if isMobile(cx) || !cx.Env().Desktop() {
		return nil
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		msg := locales.For(cx)
		desktop := v.desktop.Get()
		return visualAction(cx, id, choose(desktop, msg.PhoneLayout(), msg.DesktopLayout()),
			choose(desktop, lucide.Smartphone, lucide.Monitor), func() { v.desktop.Set(!desktop) })
	})
}

func (v *visualizationPreview) webView(cx *core.Scope, ref *core.Ref, expanded bool, onLoad func(), onError func(error)) core.Node {
	return core.Func(func(cx *core.Scope) core.Node {
		cx.ProvideAccess(visualAccess{})
		v.views[ref] = true
		cx.Cleanup(func() { delete(v.views, ref) })
		syncLayout := func() { ref.PostMessage(choose(v.desktop.Get(), "viewport:desktop", "viewport:phone")) }
		cx.Effect(syncLayout)
		return core.WebView{Ref: ref, TestID: choose(expanded, "expanded-visualization-webview", "visualization-webview"), Label: v.title, Incognito: true, Source: core.WebHTML(v.page, ""),
			StyleFunc: func() core.Style {
				if expanded {
					return fill
				}
				return core.Style{Width: core.Pct(100), AspectRatio: choose(v.desktop.Get(), float32(1024.0/640.0), float32(360.0/640.0))}
			},
			OnLoad: func(core.WebNavigation) {
				if onLoad != nil {
					onLoad()
				}
				syncLayout()
				if v.widgetState != "" {
					ref.PostMessage("restore:" + v.widgetState)
				}
			},
			OnMessage: func(message string) {
				state, ok := strings.CutPrefix(message, "widget:")
				if !ok || len(state) > 16<<10 || state == v.widgetState || !json.Valid([]byte(state)) {
					return
				}
				v.widgetState = state
				for other := range v.views {
					if other != ref {
						other.PostMessage("restore:" + state)
					}
				}
			}, OnError: onError,
		}
	})
}

// A system browser has no native toolbar to supply the initial viewport or widget state.
func (v *visualizationPreview) browserDocument() string {
	state, _ := json.Marshal(v.widgetState)
	mode := choose(v.desktop.GetUntracked(), "desktop", "phone")
	return v.page + `<script>frame.addEventListener('load', () => {
        window.dispatchEvent(new MessageEvent('message', {data:'viewport:` + mode + `'}))
        const state = ` + string(state) + `
        if (state) frame.contentWindow.postMessage({restore:state}, '*')
    })</script>`
}
