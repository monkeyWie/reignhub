package hubui

import (
	"context"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

// The host owns delivery. Only the selected session observes its pending
// rows. Neither refreshing this list nor opening history can submit input.
type quotaListState struct {
	key      string
	rows     []Object
	revision uint64
	refresh  func()
}

func (s *State) quotaRows() []Object {
	s.read()
	if s.quotaList.key != s.key() {
		return nil
	}
	return s.quotaList.rows
}

func (s *State) setQuotaRows(rows []Object) {
	s.quotaList.key = s.key()
	s.quotaList.rows = rows
	s.quotaList.revision++
	s.changed()
}

func (s *State) refreshQuotaList() {
	if s.quotaList.key == s.key() && s.quotaList.refresh != nil {
		s.quotaList.refresh()
	}
}

func (s *State) watchQuotaSends(cx *core.Scope) {
	s.watchCachedUsage(cx)
	var stop context.CancelFunc
	var timer *time.Timer
	var route string
	clear := func() {
		if stop != nil {
			stop()
			stop = nil
		}
		if timer != nil {
			timer.Stop()
			timer = nil
		}
		if route != "" && s.quotaList.key == route {
			s.quotaList.refresh = nil
		}
	}
	cx.Cleanup(clear)
	cx.Effect(func() {
		s.read()
		key := ""
		if s.connected() && s.agentCapability("usage") && str(s.selected, "id") != "" {
			key = s.key()
		}
		if route == key {
			return
		}
		clear()
		route = key
		if key == "" {
			return
		}
		target, agent, session := s.target, str(s.selected, "providerId"), str(s.selected, "id")
		if s.quotaList.key != key {
			s.quotaList = quotaListState{key: key}
		}
		var owner context.Context
		owner, stop = context.WithCancel(s.ctx)
		read := func() {
			if owner.Err() != nil || s.key() != key {
				return
			}
			if timer != nil {
				timer.Stop()
			}
			s.quotaList.revision++
			rev := s.quotaList.revision
			go func() {
				ctx, cancel := context.WithTimeout(owner, 10*time.Second)
				defer cancel()
				v, err := rpc(ctx, s.api, target, agent, session, "quota.list", Object{"fresh": true})
				cx.Post(func() {
					if owner.Err() != nil || s.key() != key || s.quotaList.revision != rev {
						return
					}
					if err == nil {
						s.setQuotaRows(objects(v))
					} else if len(s.quotaList.rows) > 0 {
						// Keep the committed rows visible through temporary disconnects.
						s.changed()
					}
				})
			}()
		}
		s.quotaList.refresh = read
		read()
	})
	// Re-read around a due time to pick up a successful send or a retry.
	// A quiet conversation with no reservations has no polling timer.
	var seen uint64
	cx.Effect(func() {
		s.read()
		if s.quotaList.key != route || seen == s.quotaList.revision || route == "" {
			return
		}
		seen = s.quotaList.revision
		if timer != nil {
			timer.Stop()
		}
		var delay time.Duration
		for _, row := range s.quotaList.rows {
			switch str(row, "status") {
			case "waiting", "sending":
				d := min(time.Minute, max(5*time.Second, time.Until(time.Unix(number(row, "resetsAt"), 0))+time.Second))
				if delay == 0 || d < delay {
					delay = d
				}
			}
		}
		if delay > 0 {
			refresh := s.quotaList.refresh
			if refresh != nil {
				timer = time.AfterFunc(delay, func() { cx.Post(refresh) })
			}
		}
	})
}

func (s *State) quotaCancelling(id string) bool {
	return s.actionPending("quota-cancel:" + s.key() + ":" + id)
}

func (s *State) cancelQuotaSend(id string) {
	key, target, agent, session := s.key(), s.target, str(s.selected, "providerId"), str(s.selected, "id")
	s.runActionResult(s.ctx, "quota-cancel:"+key+":"+id, true, func(ctx context.Context) (any, error) {
		return rpc(ctx, s.api, target, agent, session, "quota.cancel", Object{"params": Object{"id": id}})
	}, func(_ any, err error) {
		if s.key() != key {
			return
		}
		if err != nil {
			s.quotaError(s.messages().QuotaCancelFailed())
			s.refreshQuotaList()
			return
		}
		s.setQuotaRows(slices.DeleteFunc(slices.Clone(s.quotaRows()), func(row Object) bool { return str(row, "id") == id }))
	})
}
