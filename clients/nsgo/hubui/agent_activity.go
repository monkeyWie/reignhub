package hubui

import (
	"cmp"
	"context"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
)

type activitySource struct {
	history           string
	cancel            context.CancelFunc
	links, operations []Object
}

// Keep a single watch per connected host. Disabling outgoing Agent Swarm or
// incoming Device Link does not disable this host's outgoing file transfers.
func (s *State) observeAgentActivity() {
	if s.activitySources == nil {
		s.activitySources = make(map[string]*activitySource)
	}
	for target, source := range s.activitySources {
		if !s.connectionReady(target) {
			source.cancel()
			source.history = ""
			s.changed()
			s.setActivitySource(source, nil, nil)
			delete(s.activitySources, target)
		}
	}
	for _, d := range s.devices {
		id := str(d, "id")
		if id == "" || id == control.LocalTarget && !s.api.CanHost() || !s.connectionReady(id) || s.activitySources[id] != nil {
			continue
		}
		ctx, cancel := context.WithCancel(s.ctx)
		source := &activitySource{cancel: cancel}
		s.activitySources[id] = source
		go s.watchAgentActivity(ctx, id, source)
	}
}

func (s *State) watchAgentActivity(ctx context.Context, target string, source *activitySource) {
	revision := ""
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		var v any
		var err error
		if target == control.LocalTarget {
			v, err = s.api.Call(ctx, control.AgentActivityWatch, Object{"id": revision}, "", nil)
		} else {
			v, err = s.api.Call(ctx, "client.call", nil, target, Object{"method": control.AgentActivityWatch, "revision": revision})
		}
		batch := object(v)
		next := str(batch, "revision")
		if err == nil && flag(batch, "heartbeat") && next == revision && next != "" {
			backoff = 2 * time.Second
			continue
		}
		if err != nil || next == "" || next == revision || flag(batch, "heartbeat") {
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = 2 * time.Second
		links := activityRows(batch["links"], target, "created")
		operations := activityRows(batch["operations"], target, "order")
		revision = next
		s.cx.Post(func() {
			if ctx.Err() == nil && s.activitySources[target] == source {
				if history := str(batch, "history"); history != source.history {
					// Keep the last progress visible until the completed page arrives.
					if target == s.target && source.history != "" {
						for _, op := range source.operations {
							if str(op, "parentAgent") == str(s.selected, "providerId") && str(op, "parentSession") == str(s.selected, "id") && !slices.ContainsFunc(operations, func(next Object) bool { return str(next, "id") == str(op, "id") }) {
								s.operationHistory = append(s.operationHistory, op)
							}
						}
						slices.SortFunc(s.operationHistory, func(a, b Object) int { return cmp.Compare(number(a, "order"), number(b, "order")) })
					}
					source.history = history
					s.changed()
				}
				s.setActivitySource(source, links, operations)
			}
		})
	}
}

// The transport, never a field supplied by a peer, identifies the parent.
func activityRows(v any, target, orderBy string) []Object {
	var rows []Object
	for _, raw := range objects(v) {
		row := copyObject(raw)
		row["parentTarget"] = target
		if target != control.LocalTarget {
			delete(row, "path")
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b Object) int {
		return cmp.Or(cmp.Compare(number(a, orderBy), number(b, orderBy)), strings.Compare(str(a, "id"), str(b, "id")))
	})
	return rows
}

func (s *State) setActivitySource(source *activitySource, links, operations []Object) {
	linksChanged := !reflect.DeepEqual(source.links, links)
	operationsChanged := !reflect.DeepEqual(source.operations, operations)
	if !linksChanged && !operationsChanged {
		return
	}
	previous := s.activityTurns()
	source.links, source.operations = links, operations
	if linksChanged {
		var merged []Object
		for _, id := range slices.Sorted(maps.Keys(s.activitySources)) {
			merged = append(merged, s.activitySources[id].links...)
		}
		s.setDelegationLinks(merged)
		s.catalogueVersion++
	}
	if operationsChanged {
		s.updateDeviceCards()
	}
	// Progress and status changes update existing controls in place. Only
	// membership changes require projecting the transcript rows again.
	if !maps.Equal(previous, s.activityTurns()) {
		s.rebuildMessages()
	}
	s.changed()
}
