//go:build !windows

package hubui

import (
	_ "embed"

	"github.com/nsgo-dev/nsgo/core"
)

//go:embed assets/sidebar-mark.png
var sidebarMark []byte

//go:embed assets/sidebar-mark-light.png
var sidebarLightMark []byte

func sidebarBrandMark(cx *core.Scope, size core.Points) core.Node {
	return core.Image{
		SourceFunc: func() core.ImageSource {
			return core.ImageSource{Data: choose(cx.Dark(), sidebarMark, sidebarLightMark)}
		},
		ResizeMode: core.Contain,
		Style:      core.Style{Width: core.Pt(size), Height: core.Pt(size)},
	}
}
