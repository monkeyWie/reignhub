package hubui

import (
	"context"
	"time"

	"github.com/monkeyWie/reignhub/internal/connectivity"

	"github.com/nsgo-dev/nsgo/core"
)

// Directory presence is independent of this controller's peer transports.
// A working data path already proves that its device is online.
func (s *State) refreshDevicePresence() {
	if s.ctx.Err() != nil || s.directoryChecking || len(s.devices) == 0 || time.Since(s.directoryChecked) < s.presenceInterval() {
		return
	}
	ids := []string{}
	for _, d := range s.devices {
		if !flag(d, "local") && !flag(d, "connected") {
			ids = append(ids, str(d, "id"))
		}
	}
	if len(ids) == 0 {
		return
	}
	s.directoryGeneration++
	generation := s.directoryGeneration
	s.directoryChecking = true
	s.directoryChecked = time.Now()
	ctx, cancel := context.WithCancel(s.ctx)
	s.directoryCancel = cancel
	go func() {
		defer cancel()
		v, err := s.api.Call(ctx, "client.presence", Object{"ids": ids}, "", nil)
		s.cx.Post(func() {
			if generation != s.directoryGeneration {
				return
			}
			s.directoryChecking = false
			s.directoryCancel = nil
			if s.ctx.Err() != nil {
				return
			}
			if err == nil {
				statuses := objects(v)
				s.directoryDelay = min(30*time.Minute, 2*max(30*time.Second, s.directoryDelay))
				for _, row := range statuses {
					if flag(row, "online") {
						s.directoryDelay = 30 * time.Second
						break
					}
				}
				s.applyDevicePresence(statuses)
			} else {
				s.directoryDelay = min(5*time.Minute, 2*max(30*time.Second, s.directoryDelay))
				s.autoReconnect()
			}
			s.changed()
		})
	}()
}

func (s *State) syncOnlineWaits() {
	if s.onlineWaits == nil {
		s.onlineWaits = map[string]context.CancelFunc{}
	}
	wanted := map[string]bool{}
	for _, d := range s.devices {
		id := str(d, "id")
		online, known := s.presenceFor(d)["online"].(bool)
		if !known || online || flag(d, "accountMember") || flag(d, "connected") || !flag(d, "autoReconnect") {
			continue
		}
		wanted[id] = true
		if s.onlineWaits[id] != nil {
			continue
		}
		ctx, cancel := context.WithCancel(s.ctx)
		s.onlineWaits[id] = cancel
		go func() {
			backoff := 30 * time.Second
			for ctx.Err() == nil {
				_, err := s.api.Call(ctx, "client.waitOnline", Object{"id": id}, "", nil)
				if err == nil {
					s.cx.Post(func() {
						defer cancel()
						if ctx.Err() != nil {
							return
						}
						delete(s.onlineWaits, id)
						delete(s.devicePresence, id)
						delete(s.retrying, id)
						s.autoReconnect()
						s.changed()
					})
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(connectivity.RetryJitter(backoff)):
				}
				backoff = min(10*time.Minute, 2*backoff)
			}
		}()
	}
	for id, cancel := range s.onlineWaits {
		if !wanted[id] {
			cancel()
			delete(s.onlineWaits, id)
		}
	}
}

func (s *State) presenceInterval() time.Duration {
	if s.dialog.GetUntracked() == "devices" {
		return 30 * time.Second
	}
	return max(30*time.Second, s.directoryDelay)
}

// A wake is scoped to the authenticated directory and schedules a fresh peer
// attempt, including hosts this controller has never connected to.
func (s *State) accountHostOnline(origin, host string) {
	for _, d := range s.devices {
		if !flag(d, "accountMember") || flag(d, "connected") || str(d, "service") != origin || str(d, "host") != host {
			continue
		}
		id := str(d, "id")
		delete(s.devicePresence, id)
		delete(s.retrying, id)
		s.autoReconnect()
		return
	}
}

func (s *State) presenceFor(d Object) Object {
	status := s.devicePresence[str(d, "id")]
	valid := 75 * time.Second
	if online, known := status["online"].(bool); known && !online {
		valid = max(valid, s.directoryDelay+15*time.Second)
	}
	if number(status, "checkedAt") < time.Now().Add(-valid).Unix() {
		return nil
	}
	return status
}

// A live data path proves presence even if the service's last observation is
// stale. Absence of a response to a presence query does not prove offline.
func (s *State) deviceOnline(d Object) (online, known bool) {
	if flag(d, "connected") {
		return true, true
	}
	online, known = s.presenceFor(d)["online"].(bool)
	if !online && flag(d, "independentRoutes") {
		return false, false
	}
	return
}

func (s *State) deviceOffline(id string) bool {
	for _, d := range s.devices {
		if str(d, "id") == id {
			online, known := s.deviceOnline(d)
			return known && !online
		}
	}
	return false
}

func (s *State) applyDevicePresence(statuses []Object) {
	for _, status := range statuses {
		id := str(status, "id")
		previous, known := s.devicePresence[id]["online"].(bool)
		wasOffline := known && !previous
		if s.devicePresence == nil {
			s.devicePresence = map[string]Object{}
		}
		s.devicePresence[id] = status
		h := s.connection(id)
		if s.deviceOffline(id) {
			if h.reconnecting && h.attempt != nil && h.attempt.active {
				l := s.messages()
				s.cancelDeviceAttempt(id, l.ConnStepPresenceOfflineCancel())
				h.waitingOnline = true
				s.logConnection(id, "presence", l.ConnStepPresenceOfflineWait(), l.ConnStepPresenceOfflineHint(), "info")
			}
		} else if online, known := s.presenceFor(status)["online"].(bool); known && online && wasOffline {
			delete(s.retrying, id)
		}
	}
	s.autoReconnect()
}

func (s *State) deviceListStatus(d Object) string {
	s.read()
	if online, known := s.deviceOnline(d); known {
		l := s.messages()
		if online {
			return l.NetworkOnline()
		}
		return l.NetworkOffline()
	}
	// Keep an unknown presence neutral instead of inventing an offline state.
	return ""
}

func (s *State) devicePresenceIndicator(cx *core.Scope, d func() Object) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		s.read()
		device := d()
		color := palette(cx).mutedText.Faded(.5)
		if online, known := s.deviceOnline(device); known && online {
			color = core.RGB(0x22a060)
		}
		return core.View{TestID: "device-presence-" + str(device, "id"), Label: s.deviceListStatus(device), Style: core.Style{Width: core.Pt(18), Height: core.Pt(18), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, Children: []core.Node{core.View{Style: core.Style{Width: core.Pt(7), Height: core.Pt(7), CornerRadius: 4, Background: color}}}}
	})
}

// Navigation is local. Connection setup runs behind the status indicator and
// must never gate reading cached sessions or messages.
func (s *State) openDevice(id string) {
	s.selectDevice(id)
	s.connectSavedDevice(id)
}

func (s *State) connectSavedDevice(id string) {
	for _, d := range s.devices {
		if str(d, "id") != id {
			continue
		}
		if flag(d, "connected") || s.connection(id).reconnecting {
			return
		}
		if s.deviceOffline(id) {
			s.connection(id).waitingOnline = true
			s.changed()
			return
		}
		s.connection(id).established = false
		s.connectDevice(id, false, !flag(d, "autoReconnect"))
		return
	}
}
