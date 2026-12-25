package hubui

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/nsgo-dev/nsgo/core"
)

type operationQuery struct {
	target, agent, session, revision string
}

func (s *State) observeOperationHistory(cx *core.Scope) {
	query := core.NewMemo(cx, func() operationQuery {
		s.read()
		source := s.activitySources[s.target]
		if source == nil || source.history == "" || str(s.selected, "id") == "" || str(s.selected, "providerId") == "" {
			return operationQuery{}
		}
		return operationQuery{s.target, str(s.selected, "providerId"), str(s.selected, "id"), source.history}
	})
	var previous operationQuery
	var cancel context.CancelFunc
	cx.Cleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	cx.Effect(func() {
		q := query.Get()
		if cancel != nil {
			cancel()
		}
		if previous.target != q.target || previous.agent != q.agent || previous.session != q.session {
			cx.Untrack(func() { s.applyOperationHistory(nil) })
		}
		previous = q
		if q.session == "" {
			return
		}
		ctx, stop := context.WithCancel(s.ctx)
		cancel = stop
		go func() {
			for delay := time.Second; ctx.Err() == nil; delay = min(delay*2, 30*time.Second) {
				rows, ok := readOperationHistory(ctx, s.api, q)
				if ok {
					cx.Post(func() {
						if ctx.Err() == nil && query.GetUntracked() == q {
							s.applyOperationHistory(rows)
						}
					})
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
			}
		}()
	})
}

func readOperationHistory(ctx context.Context, api API, q operationQuery) ([]Object, bool) {
	var rows []Object
	for cursor := ""; ctx.Err() == nil; {
		read, cancel := context.WithTimeout(ctx, 10*time.Second)
		v, err := rpc(read, api, q.target, q.agent, q.session, control.OperationHistory, Object{"fresh": true, "cursor": cursor})
		cancel()
		page := object(v)
		if err != nil || page["operations"] == nil {
			return nil, false
		}
		for _, op := range objects(page["operations"]) {
			if str(op, "parentAgent") == q.agent && str(op, "parentSession") == q.session {
				rows = append(rows, op)
			}
		}
		next := str(page, "next")
		if next == "" {
			return activityRows(rows, q.target, "order"), true
		}
		n, err := strconv.ParseInt(next, 10, 64)
		prev, _ := strconv.ParseInt(cursor, 10, 64)
		if err != nil || n <= 0 || cursor != "" && n >= prev {
			return nil, false
		}
		cursor = next
	}
	return nil, false
}

func (s *State) applyOperationHistory(rows []Object) {
	if len(rows) == 0 && len(s.operationHistory) == 0 {
		return
	}
	before := s.activityTurns()
	s.operationHistory = rows
	s.updateDeviceCards()
	if !maps.Equal(before, s.activityTurns()) {
		s.rebuildMessages()
	}
	s.changed()
}

// Finished rows and the last progress event may overlap during a refresh.
func (s *State) sessionOperations(target string, source *activitySource) []Object {
	if target != s.target || len(s.operationHistory) == 0 {
		return source.operations
	}
	rows := slices.Clone(s.operationHistory)
	for _, op := range source.operations {
		i, found := slices.BinarySearchFunc(rows, number(op, "order"), func(a Object, n int64) int { return cmp.Compare(number(a, "order"), n) })
		if !found {
			rows = slices.Insert(rows, i, op)
		}
	}
	return rows
}
