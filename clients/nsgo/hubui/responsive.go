package hubui

import "github.com/nsgo-dev/nsgo/core"

// Layout depends only on the available viewport, never the platform or OS.
// Compact uses an overlay drawer; larger viewports keep the unified directory
// next to the conversation. The wide breakpoint only tunes content styling.
const (
	compactBreakpoint core.Points = 650
	wideBreakpoint    core.Points = 1000
)

func (s *State) narrowLayout() bool { return s.width.Get() < compactBreakpoint }
