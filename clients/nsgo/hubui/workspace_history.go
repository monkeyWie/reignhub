package hubui

// Positions also identify entries in the browser's history. Keep those positions
// stable when a session is removed or the oldest in-memory entry expires.
const workspaceHistoryLimit = 40

type workspaceRoute struct {
	session Object // nil is the workspace home
	removed bool
}

type workspaceHistory struct {
	routes         []workspaceRoute
	first, current int
	pushBrowser    func(int)
	moveBrowser    func(int)
}

func sameDestination(a, b Object) bool {
	return str(a, "deviceId") == str(b, "deviceId") && str(a, "providerId") == str(b, "providerId") && str(a, "id") == str(b, "id")
}

func (h *workspaceHistory) record(session Object) {
	if len(h.routes) == 0 {
		h.routes = []workspaceRoute{{}}
	}
	i := h.current - h.first
	if sameDestination(h.routes[i].session, session) {
		return
	}
	clear(h.routes[i+1:])
	h.routes = append(h.routes[:i+1], workspaceRoute{session: session})
	h.current++
	if len(h.routes) > workspaceHistoryLimit {
		h.routes[0] = workspaceRoute{}
		h.routes = h.routes[1:]
		h.first++
	}
	if h.pushBrowser != nil {
		h.pushBrowser(h.current)
	}
}

// Skip obsolete entries and duplicates left by a deletion. A browser may
// request several steps at once from its Back/Forward menu.
func (h *workspaceHistory) destination(position int) int {
	step := 1
	if position < h.current {
		step = -1
	}
	for i := position - h.first; i >= 0 && i < len(h.routes); i += step {
		r := h.routes[i]
		if !r.removed && !sameDestination(r.session, h.routes[h.current-h.first].session) {
			return h.first + i
		}
	}
	return h.current
}

func (s *State) moveWorkspace(step int) bool {
	h := &s.navigation
	dest := h.destination(h.current + step)
	if dest == h.current {
		return false
	}
	if h.moveBrowser != nil {
		h.moveBrowser(dest)
	} else {
		s.visitHistory(dest)
	}
	return true
}

func (s *State) visitHistory(position int) {
	h := &s.navigation
	h.current = position
	ss := h.routes[position-h.first].session
	if ss == nil {
		s.showHome()
		return
	}
	for _, row := range s.sessions {
		if sameDestination(row, ss) {
			ss = row
			break
		}
	}
	s.enterSession(ss)
	s.changed()
}

func (s *State) forgetRoutes(target, agent, id string) {
	h := &s.navigation
	for i, route := range h.routes {
		ss := route.session
		if ss == nil || str(ss, "deviceId") != target {
			continue
		}
		if id != "" && (str(ss, "id") != id || agentFamily(str(ss, "providerId")) != agentFamily(agent)) {
			continue
		}
		current := h.first+i == h.current
		h.routes[i] = workspaceRoute{removed: !current}
		if current {
			s.showHome()
		}
	}
}
