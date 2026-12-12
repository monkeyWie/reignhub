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

func sidebarBrandMark(cx *core.Scope) []byte {
	return choose(cx.Dark(), sidebarMark, sidebarLightMark)
}
