package hubui

import (
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestMessageMermaidDiagrams(t *testing.T) {
	const sequence = "sequenceDiagram\n  accTitle: 同步时序\n  手机->>电脑: 请求会话\n  电脑-->>手机: 返回消息"
	const flow = "flowchart LR\n  accTitle: 发送流程\n  A[输入消息] --> B[选择设备] --> C[发送消息] --> D[确认送达]"
	const fence = "```mermaid\n"
	var live *core.Signal[bool]
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, newDemoAPI())
		s.applyColors()
		live = core.NewSignal(cx, true)
		return core.Scroll{Style: fill.Merge(core.Style{AlignItems: core.AlignCenter, PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea}}), StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(360), Padding: core.Symmetric(4, 8)}, Children: []core.Node{
				s.message(cx, func() Message {
					return Message{ID: "diagram", Role: "assistant", Live: live.Get(), Text: "设备同步\n\n" + fence + sequence + "\n```"}
				}),
				s.message(cx, func() Message { return Message{ID: "flow", Role: "user", Text: fence + flow + "\n```"} }),
			}}}}
	}, nsgotest.Size(360, 800))
	if app.Exists("label:同步时序") {
		t.Fatal("the live reply laid out a partial diagram")
	}
	app.Post(func() { live.Set(false) })
	app.Settle()
	for _, title := range []string{"同步时序", "发送流程"} {
		canvas := app.FindMounted("label:" + title)
		if canvas.Kind != nsgotest.KindCanvas || len(canvas.Ops) == 0 {
			t.Fatalf("%s did not paint a diagram", title)
		}
		scroll := canvas.Parent
		for scroll != nil && scroll.Kind != nsgotest.KindScroll {
			scroll = scroll.Parent
		}
		if scroll == nil || !scroll.Scroll.Horizontal || scroll.Bounds().Size.Width > 360 || scroll.Bounds().Size.Width < 100 {
			t.Fatalf("%s is missing a bounded horizontal viewport", title)
		}
	}
	app.Screenshot("message-mermaid-diagrams")
}

func TestMessageDiagramSourceFallback(t *testing.T) {
	const source = "futureChart\n  A -> B"
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := newState(cx, newDemoAPI())
		return s.message(cx, func() Message {
			return Message{ID: "fallback", Role: "assistant", Text: "```mermaid\n" + source + "\n```\n\n```go\nx := 1\n```"}
		})
	})
	body := app.FindMounted("text:futureChart")
	if !strings.Contains(body.Text, source) {
		t.Fatal("unrecognized diagram lost its source")
	}
	app.FindMounted("id:code-copy-icon")
}
