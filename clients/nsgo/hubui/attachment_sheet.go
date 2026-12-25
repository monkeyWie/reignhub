package hubui

import (
	"fmt"
	"path"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func attachmentFileIcon(cx *core.Scope, name string, size core.Points) core.Node {
	icon := lucide.FileText
	switch strings.ToLower(path.Ext(name)) {
	case ".zip", ".rar", ".gz", ".tar", ".7z", ".bz2", ".xz":
		icon = lucide.FileArchive
	}
	return core.Icon{SVG: icon(), Style: core.Style{Width: core.Pt(size), Height: core.Pt(size), FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style {
		return core.Style{Color: palette(cx).mutedText}
	}}
}

func attachmentFileSheet(cx *core.Scope, card core.View, name func() string, get func() Object, download, preview func()) core.Node {
	open := core.NewSignal(cx, false)
	card.Role, card.LabelFunc = core.RoleButton, name
	card.Expanded, card.ShowsExpanded = open.Get, true
	card.OnPress = func(core.PressEvent) { open.Set(true) }
	return core.Group{card, bottomSheet(cx, base.Sheet{
		TestID: "attachment-sheet", LabelFunc: name, Open: open.Get, CloseOnSwipe: true,
		OnOpenChange: func(show bool, _ base.Reason) { open.Set(show) },
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			file := get()
			ext := strings.ToUpper(strings.TrimPrefix(path.Ext(name()), "."))
			mark := core.View{Style: core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, FlexShrink: core.Shrink(0), Width: core.Pt(40), Height: core.Pt(40), CornerRadius: 11}, StyleFunc: func() core.Style {
				return core.Style{Background: palette(cx).muted}
			}, Children: []core.Node{attachmentFileIcon(cx, name(), 22)}}
			title := dynamicText(cx, name, 16, false)
			title.TestID = "attachment-full-name"
			title.Style.FontWeight, title.Style.LineHeight, title.Style.WhiteSpace = core.FontWeightSemibold, 21, core.WhiteSpaceNormal
			description := []core.Node{title}
			if detail := attachmentFileDetail(ext, file); detail != "" {
				description = append(description, label(cx, detail, 12, true))
			}
			header := core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignStart, Gap: 12}, Children: []core.Node{mark,
				core.Scroll{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, StyleFunc: func() core.Style {
					return core.Style{MaxHeight: core.Pt(cx.Env().Window().Height / 3)}
				}, Children: []core.Node{core.View{Style: core.Style{MinHeight: core.Pt(40), JustifyContent: core.JustifyCenter, Gap: 3}, Children: description}}},
			}}
			action := button(cx, "attachment-download-action", locales.For(cx).DownloadFile(), lucide.Download, "primary", func() {
				if open.GetUntracked() {
					open.Set(false)
					download()
				}
			}).(core.View)
			action.Style.MinHeight, action.Style.CornerRadius = core.Pt(48), 14
			children := []core.Node{header}
			if preview != nil {
				children = append(children, button(cx, "attachment-preview-text", locales.For(cx).PreviewTextAction(), lucide.FileText, "outline", func() { open.Set(false); preview() }))
			}
			return core.View{Style: core.Style{Gap: 12}, Children: append(children, action)}
		})},
	})}
}

func attachmentFileDetail(ext string, file Object) string {
	var parts []string
	if ext != "" && len(ext) <= 8 {
		parts = append(parts, ext)
	}
	if n := attachmentFileSize(file); n >= 0 {
		parts = append(parts, formatFileSize(n))
	}
	return strings.Join(parts, " · ")
}

// A ready empty file has a known size. An unresolved attachment may carry
// zero before the host has read its metadata.
func attachmentFileSize(file Object) int64 {
	if data, ok := file["localData"].([]byte); ok {
		return int64(len(data))
	}
	n := number(file, "size")
	if n > 0 || n == 0 && file["size"] != nil && str(file, "state") == "ready" {
		return n
	}
	return -1
}

func formatFileSize(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.1f GB", float64(n)/1_000_000_000)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1f MB", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.0f KB", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d B", n)
	}
}
