package hubui

import "github.com/nsgo-dev/nsgo/core"

// The end-aligned List owns anchoring during layout and content measurement. Track
// user intent only: issuing another ScrollTo from its callbacks competes with
// its pending relative correction and can visibly oscillate during resizing.
type messageScrollAnchor struct {
	highlight       *core.Signal[string]
	list            core.Ref
	questionEditor  *core.Signal[focusedQuestion]
	atBottom        *core.Signal[bool]
	pendingRow      *core.ListPosition
	lastVisible     string
	forwardPage     bool
	size            core.Size
	content         core.Size
	reportedSize    core.Size
	offset          core.Points
	rebasing        bool
	following       bool
	restoring       bool
	dragging        bool
	momentum        bool
	boundsCorrected bool
}

func (a *messageScrollAnchor) jumpToLatest() {
	if a == nil {
		return
	}
	a.pendingRow = nil
	a.following, a.restoring = true, true
	a.rebasing = false
	a.boundsCorrected = false
	a.atBottom.Set(true)
	a.list.ScrollToEnd(false)
}

// Inserting a page before the viewport can move its offset past the old end.
// After the list reconciles its keys, restore the same row and inset. A new
// gesture, navigation or submission supersedes the pending restoration.
func (a *messageScrollAnchor) preserveReading(cx *core.Scope, previous []Message, s *State) {
	forward := a.forwardPage
	a.forwardPage = false
	if a.following || a.pendingRow != nil || len(previous) == 0 {
		return
	}
	p, ok := a.list.ListPosition()
	if !ok || p.Index >= len(previous) {
		return
	}
	old := previous[p.Index]
	id := old.ID
	if !forward && p.Index < len(s.messageRows) && s.messageRows[p.Index].ID == id {
		return
	}
	a.pendingRow = &p
	cx.Post(func() {
		if a.pendingRow != &p || s.timeline != a {
			return
		}
		a.pendingRow = nil
		if i := readingRowIndex(s.messageRows, old); i >= 0 {
			a.rebasing = true
			a.list.ScrollToIndexAt(i, 0, -p.Offset, false)
		}
	})
}

// Prepending history can extend an activity or work disclosure on its leading
// side. Its key then changes to the first newly included item.
func readingRowIndex(rows []Message, old Message) int {
	for i, row := range rows {
		if row.ID == old.ID {
			return i
		}
	}
	for i, row := range rows {
		if row.Turn != old.Turn || row.Role != old.Role {
			continue
		}
		switch old.Role {
		case "activity":
			if containsTool(row.Tools, old.Tools) {
				return i
			}
		case "work":
			if len(old.Details) > 0 {
				for _, detail := range row.Details {
					first := old.Details[0]
					if detail.ID == first.ID || containsTool(detail.Tools, first.Tools) {
						return i
					}
				}
			}
		}
	}
	return -1
}
func containsTool(group, previous []Object) bool {
	if len(previous) == 0 {
		return false
	}
	id := str(previous[0], "id")
	for _, tool := range group {
		if id != "" && str(tool, "id") == id {
			return true
		}
	}
	return false
}

// A sliding window can shrink during the final wheel event. The renderer
// then has a valid list position but the scroll surface can still be beyond
// its new end. Reapply the measured row after the gesture has settled.
func (a *messageScrollAnchor) settle(e core.ScrollEvent) {
	if !a.needsBoundsCorrection(e) {
		return
	}
	if a.following {
		a.boundsCorrected = true
		a.list.ScrollToEnd(false)
		return
	}
	if p, ok := a.list.ListPosition(); ok {
		// ScrollToIndexAt can itself produce more offset reports while rows
		// are being measured. One correction suffices for this reading window.
		a.boundsCorrected = true
		a.rebasing = true
		a.list.ScrollToIndexAt(p.Index, 0, -p.Offset, false)
	}
}

func (a *messageScrollAnchor) needsBoundsCorrection(e core.ScrollEvent) bool {
	// A relative adjustment can leave part of the viewport below a shrinking
	// tail even though its last row is still visible.
	pastEnd := e.Offset.Y > max(0, e.ContentSize.Height-e.Size.Height)+1
	return !a.boundsCorrected && (!a.following || pastEnd || e.Offset.Y+e.Size.Height <= 0) && !a.dragging && !a.momentum &&
		a.pendingRow == nil && outsideScrollRange(e)
}

func outsideScrollRange(e core.ScrollEvent) bool {
	return !e.Stale && e.Size.Height > 0 && (e.Offset.Y < -1 || e.Offset.Y > max(0, e.ContentSize.Height-e.Size.Height)+1)
}

func (a *messageScrollAnchor) layout(size core.Size) {
	if size.Height <= 0 {
		return
	}
	previous := a.size
	a.size = size
	if size == previous {
		return
	}
	a.boundsCorrected = false
	if a.following && !a.dragging {
		a.restoring = true
	}
}

// scroll returns the direction of input-driven travel, for history paging.
func (a *messageScrollAnchor) scroll(e core.ScrollEvent) int {
	// Native page transitions can publish offsets before a usable viewport.
	// They cannot establish whether the user is reading history.
	if e.Size.Height <= 0 || e.Stale || a.pendingRow != nil {
		return 0
	}
	// Some platforms deliver the resized scroll event before OnLayout.
	a.layout(e.Size)
	if outsideScrollRange(e) {
		return 0
	}
	stable := a.reportedSize == e.Size && a.content == e.ContentSize
	a.reportedSize = e.Size
	// Initial history, streaming prefixes and image/Markdown measurements can
	// report an old offset against new content before native anchoring lands.
	// Preserve intent until the List applies its correction or the user
	// scrolls in the new geometry.
	if a.content != e.ContentSize {
		a.content = e.ContentSize
		if a.following && !a.dragging {
			a.restoring = true
		}
	}
	end := max(0, e.ContentSize.Height-e.Size.Height)
	previous := a.offset
	a.offset = min(max(0, e.Offset.Y), end)
	distance := end - a.offset
	if a.following && distance <= 1 {
		a.boundsCorrected = false
	}
	// The first applied report from a row jump sets a new reference point.
	// It must not reverse an in-flight history read.
	rebasing := a.rebasing
	a.rebasing = false
	// A live drag can straddle a page replacement. Offsets on opposite
	// sides of that geometry change do not describe finger movement.
	moved := !rebasing && stable && a.offset != previous
	if a.restoring {
		if distance <= 1 {
			a.restoring = false
		} else if moved && a.offset < previous {
			// A mouse wheel can move the viewport without a drag-start
			// event. An upward step at the same geometry wins over alignment.
			a.following, a.restoring = false, false
		}
	} else if !rebasing {
		// Match ListAlignEnd's one-point layout rounding tolerance.
		a.following = distance <= 1
	}
	if moved {
		return choose(a.offset > previous, 1, -1)
	}
	return 0
}
