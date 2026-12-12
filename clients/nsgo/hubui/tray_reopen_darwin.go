//go:build darwin && !ios

package hubui

import (
	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/core"
)

func showWorkspaceWindow(cx *core.Scope, win *core.Window) {
	if !cx.Env().Minimized() {
		win.Focus()
		return
	}
	// NSGo applies window commands in its layout transaction. Restore on
	// AppKit's main queue so the Dock can present the intermediate frames.
	sel := objc.RegisterName
	restore := objc.NewBlock(func(objc.Block) {
		app := objc.ID(objc.GetClass("NSApplication")).Send(sel("sharedApplication"))
		windows := app.Send(sel("windows"))
		id := objc.ID(objc.GetClass("NSString")).Send(sel("stringWithUTF8String:"), workspaceViewID)
		for i := range objc.Send[uint](windows, sel("count")) {
			window := windows.Send(sel("objectAtIndex:"), i)
			if objc.Send[bool](window, sel("isMiniaturized")) && containsWorkspaceView(window.Send(sel("contentView")), id) {
				if !objc.Send[bool](app, sel("isActive")) {
					app.Send(sel("activateIgnoringOtherApps:"), true)
				}
				window.Send(sel("orderFront:"), objc.ID(0))
				window.Send(sel("makeKeyWindow"))
				return
			}
		}
		cx.Post(win.Focus)
	})
	defer restore.Release()
	queue := objc.ID(objc.GetClass("NSOperationQueue")).Send(sel("mainQueue"))
	queue.Send(sel("addOperationWithBlock:"), restore)
}

func containsWorkspaceView(view, id objc.ID) bool {
	sel := objc.RegisterName
	if objc.Send[bool](view.Send(sel("accessibilityIdentifier")), sel("isEqual:"), id) {
		return true
	}
	children := view.Send(sel("subviews"))
	for i := range objc.Send[uint](children, sel("count")) {
		if containsWorkspaceView(children.Send(sel("objectAtIndex:"), i), id) {
			return true
		}
	}
	return false
}
