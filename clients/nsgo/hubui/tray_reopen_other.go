//go:build !darwin || ios

package hubui

import "github.com/nsgo-dev/nsgo/core"

func showWorkspaceWindow(_ *core.Scope, win *core.Window) { win.Focus() }
