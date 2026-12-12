package hubui

import (
	"bytes"
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base/diff"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	uidiff "github.com/nsgo-dev/nsgo/ui/diff"
)

// NSGo puts the selectable code column beside the gutter. Attach copy to
// that column so file headers, hunk headers and line numbers stay out of it.
type selectableDiff struct{ uidiff.View }

func (d selectableDiff) Render(cx *core.Scope) core.Node {
	view := d.View.Render(cx).(diff.DiffView)
	return bindDiffSelection(cx, view.Render(cx))
}

func bindDiffSelection(cx *core.Scope, n core.Node) core.Node {
	switch v := n.(type) {
	case core.View:
		if v.Selectable {
			bindSelectionCopy(cx, &v, core.KeyAlways)
		} else {
			for i, child := range v.Children {
				v.Children[i] = bindDiffSelection(cx, child)
			}
		}
		return v
	case core.Show:
		bind := func(render func(*core.Scope) core.Node) func(*core.Scope) core.Node {
			if render == nil {
				return nil
			}
			return func(branch *core.Scope) core.Node { return bindDiffSelection(branch, render(branch)) }
		}
		v.Then, v.Else = bind(v.Then), bind(v.Else)
		return v
	case core.Group:
		for i, child := range v {
			v[i] = bindDiffSelection(cx, child)
		}
		return v
	case core.Scroll:
		for i, child := range v.Children {
			v.Children[i] = bindDiffSelection(cx, child)
		}
		return v
	}
	return n
}

type sourceExcerpt struct {
	header, code string
}

// Keep each contiguous excerpt in one native text node. Visual wrapping has
// no effect on the underlying selection offsets or clipboard text.
func diffExcerpts(hunks string, after bool) []sourceExcerpt {
	var out []sourceExcerpt
	var header string
	var code bytes.Buffer
	flush := func() {
		if code.Len() != 0 {
			out = append(out, sourceExcerpt{header, code.String()})
		}
		code.Reset()
	}
	var lastIncluded bool
	for raw := range strings.SplitAfterSeq(hunks, "\n") {
		switch {
		case strings.HasPrefix(raw, "@@ "):
			flush()
			header = strings.TrimSuffix(raw, "\n")
			lastIncluded = false
		case strings.HasPrefix(raw, "\\ "):
			if lastIncluded {
				if b := code.Bytes(); len(b) > 0 && b[len(b)-1] == '\n' {
					code.Truncate(len(b) - 1)
				}
			}
		case len(raw) > 0 && header != "":
			lastIncluded = raw[0] == ' ' || (after && raw[0] == '+') || (!after && raw[0] == '-')
			if lastIncluded {
				code.WriteString(raw[1:])
			}
		}
	}
	flush()
	return out
}

func diffSourceView(cx *core.Scope, path string, hunks func() string, back func()) core.Node {
	body := core.NewMemo(cx, hunks)
	oldCode := core.NewMemoFunc(cx, func() []sourceExcerpt { return diffExcerpts(body.Get(), false) }, slices.Equal)
	newCode := core.NewMemoFunc(cx, func() []sourceExcerpt { return diffExcerpts(body.Get(), true) }, slices.Equal)
	after := core.NewSignal(cx, len(newCode.Get()) > 0)
	showAfter := func() bool { return len(oldCode.Get()) == 0 || after.Get() && len(newCode.Get()) > 0 }
	msgs := locales.For(cx)
	version := func(value bool, title string) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			b := button(cx, choose(value, "diff-after", "diff-before"), title, nil, choose(showAfter() == value, "outline", "ghost"), func() { after.Set(value) }).(core.View)
			b.Disabled = func() bool {
				if value {
					return len(newCode.Get()) == 0
				}
				return len(oldCode.Get()) == 0
			}
			return b
		})
	}
	file := singleLine(cx, func() string { return path }, 13, false)
	file.Style.FlexShrink = core.Shrink(1)
	return core.View{TestID: "diff-source", Style: fill, Children: []core.Node{
		row(labelledIconButton(cx, "diff-back", msgs.BackToDiff(), lucide.ArrowLeft, back), file, spacer(), version(false, msgs.BeforeChange()), version(true, msgs.AfterChange())),
		core.Dynamic(func(cx *core.Scope) core.Node {
			var blocks []core.Node
			excerpts := oldCode.Get()
			if showAfter() {
				excerpts = newCode.Get()
			}
			for _, h := range excerpts {
				code := core.Text{Content: h.code, Style: core.Style{FontFamily: core.FontMonospace, FontSize: 13}, StyleFunc: func() core.Style { return core.Style{Color: palette(cx).foreground} }}
				area := core.View{TestID: "diff-source-code", Selectable: true, Children: []core.Node{code}}
				bindSelectionCopy(cx, &area, core.KeyAlways)
				blocks = append(blocks, singleLine(cx, func() string { return h.header }, 11, true), area)
			}
			return core.Scroll{Style: fill, Children: []core.Node{core.View{Style: core.Style{Padding: core.All(12), Gap: 6}, Children: blocks}}}
		}),
	}}
}
