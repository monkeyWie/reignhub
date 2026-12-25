package hubui

import (
	"errors"
	"slices"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/pkg/persistence"
)

func historyRowIDs(a []Object) map[string]bool {
	ids := make(map[string]bool, len(a))
	for _, t := range a {
		if id := str(t, "id"); id != "" {
			ids[id] = true
		}
	}
	return ids
}

// A shared item anchors two fragments of a partially loaded turn.
func needsEarlierSnapshotPage(prior, page Object) bool {
	turnID := str(page, "partialTurn")
	cached := objects(prior["turns"])
	if len(cached) == 0 {
		return false
	}
	turns := objects(page["turns"])
	ids := historyRowIDs(turns)
	if turnID == "" {
		return len(turns) > 0 && str(page, "nextCursor") != "" && !slices.ContainsFunc(cached, func(t Object) bool { return ids[str(t, "id")] })
	}
	first := firstHistoryRow(page)
	if first.turn != turnID || first.item == "" || str(prior, "streamEpoch") != str(page, "streamEpoch") {
		return true
	}
	for _, turn := range cached {
		if str(turn, "id") == turnID {
			items := objects(turn["items"])
			return historyItemIndex(items, first.item) < 0
		}
	}
	return true
}

// Walk exclusive provider cursors only until the gap is covered. Preserve the
// latest page's event boundary and queue. Watch events after that boundary
// keep accumulating in the same snapshot journal during these reads.
func (w *sessionStream) bridgeSnapshot(prior, latest Object) (Object, error) {
	pages := []Object{latest}
	page := latest
	seen := map[string]bool{}
	// Whole-turn pages are exclusive; adjacent pages may share only the
	// explicitly split turn. Reject a repeated turn before assigning ordinals.
	turnIDs := historyRowIDs(objects(latest["turns"]))
	for {
		cursor := str(page, "nextCursor")
		if cursor == "" || seen[cursor] {
			return nil, errors.New(locales.Current().HistoryPageNotUpdated())
		}
		seen[cursor] = true
		v, err := rpc(w.ctx, w.s.api, w.target, w.provider, w.session, "transcript", Object{"cursor": cursor, "historyItems": persistence.PageSize, "fresh": true})
		if err != nil {
			return nil, err
		}
		older := object(v)
		turns := objects(older["turns"])
		split := str(page, "partialTurn")
		if len(turns) == 0 || str(older, "streamEpoch") != str(latest, "streamEpoch") ||
			(split != "" && str(turns[len(turns)-1], "id") != split) || str(older, "nextCursor") == cursor {
			return nil, errors.New(locales.Current().HistoryBoundaryChanged())
		}
		for i, turn := range turns {
			id := str(turn, "id")
			if id == "" || turnIDs[id] && !(id == split && i == len(turns)-1) {
				return nil, errors.New(locales.Current().HistoryBoundaryChanged())
			}
			turnIDs[id] = true
		}
		pages = append(pages, older)
		page = older
		if !needsEarlierSnapshotPage(prior, page) {
			break
		}
	}

	// Copy every item slice once in source order. At an in-turn boundary
	// the newer fragment owns the turn's final status and timing.
	var turns []Object
	for _, p := range slices.Backward(pages) {
		for _, turn := range objects(p["turns"]) {
			items := objects(turn["items"])
			if n := len(turns); n > 0 && str(turns[n-1], "id") == str(turn, "id") {
				items = append(objects(turns[n-1]["items"]), items...)
				turns = turns[:n-1]
			} else {
				items = slices.Clone(items)
			}
			joined := copyObject(turn)
			joined["items"] = items
			turns = append(turns, joined)
		}
	}
	result := copyObject(latest)
	result["turns"], result["nextCursor"] = turns, page["nextCursor"]
	result["partialTurn"] = page["partialTurn"]
	return result, nil
}
