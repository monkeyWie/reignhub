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
	return core.Icon{SVG: icon(), Style: core.Style{Width: core.Pt(size), Height: core.Pt(size), FlexShrink: 0}, StyleFunc: func() core.Style {
		return core.Style{Color: palette(cx).mutedText}
	}}
}

func attachmentFileSheet(cx *core.Scope, card core.View, name func() string, get func() Object, download func()) core.Node {
	open := core.NewSignal(cx, false)
	card.Role, card.LabelFunc = core.RoleButton, name
	card.Expanded, card.ShowsExpanded = open.Get, true
	card.OnPress = func(core.PressEvent) { open.Set(true) }
	return core.Group{card, base.Sheet{
		TestID: "attachment-sheet", LabelFunc: name, Open: open.Get, CloseOnSwipe: true,
		OnOpenChange:  func(show bool, _ base.Reason) { open.Set(show) },
		BackdropStyle: core.Style{Background: core.RGB(0x111116).Faded(.28)},
		PopupStyle:    core.Style{CornerRadii: core.Corners{TopLeft: 24, TopRight: 24}, PaddingEnv: core.EnvEdges{Left: core.EnvSafeArea, Right: core.EnvSafeArea}},
		PopupStyleFunc: func() core.Style {
			return core.Style{Background: palette(cx).elevated, Padding: core.Edges{Bottom: max(8, core.Insets(cx).Bottom)}}
		},
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			file := get()
			ext := strings.ToUpper(strings.TrimPrefix(path.Ext(name()), "."))
			mark := core.View{Style: core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, FlexShrink: 0, Width: core.Pt(40), Height: core.Pt(40), CornerRadius: 11}, StyleFunc: func() core.Style {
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
				core.Scroll{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, StyleFunc: func() core.Style {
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
			handle := core.View{Style: core.Style{AlignSelf: core.AlignCenter, Width: core.Pt(32), Height: core.Pt(4), CornerRadius: 2}, StyleFunc: func() core.Style {
				return core.Style{Background: palette(cx).mutedText.Faded(.35)}
			}}
			return core.View{Style: core.Style{Padding: core.Edges{Left: 16, Right: 16, Top: 8}, Gap: 12}, Children: []core.Node{handle, header, action}}
		})},
	}}
}

func attachmentFileDetail(ext string, file Object) string {
	var parts []string
	if ext != "" && len(ext) <= 8 {
		parts = append(parts, ext)
	}
	n := number(file, "size")
	if n > 0 || n == 0 && file["size"] != nil && str(file, "state") == "ready" {
		var size string
		switch {
		case n >= 1_000_000:
			size = fmt.Sprintf("%.1f MB", float64(n)/1_000_000)
		case n >= 1_000:
			size = fmt.Sprintf("%.0f KB", float64(n)/1_000)
		default:
			size = fmt.Sprintf("%d B", n)
		}
		parts = append(parts, size)
	}
	return strings.Join(parts, " · ")
}
