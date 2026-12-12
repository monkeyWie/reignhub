package hubui

import (
	_ "embed"

	"github.com/nsgo-dev/nsgo/core"
)

//go:embed assets/sidebar-mark-windows.png
var sidebarSilverMark []byte

func sidebarBrandMark(*core.Scope) []byte { return sidebarSilverMark }
