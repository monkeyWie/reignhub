package hubui

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	qroute "github.com/monkeyWie/qent/route"
	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

type networkOverview struct {
	service, signal, device       string
	paths                         Object
	routes, relayNodes, addresses []Object
	probes                        Object
}

// Use fresh directory evidence for reachability and presence. Only the live
// routing table can identify a selected or standby path.
func (s *State) networkOverview(id string, a *connectAttempt) networkOverview {
	n := networkOverview{paths: Object{}}
	if (id == "" || id == "local") && a == nil && s.api.CanHost() {
		host := object(s.host["network"])
		n.service = str(host, "state")
		n.relayNodes = objects(s.host["relayNodes"])
		n.routes = objects(s.host["activeRoutes"])
		for _, r := range n.routes {
			n.addresses = append(n.addresses, objects(r["candidateAddresses"])...)
		}
		for _, peer := range objects(host["peers"]) {
			if path := str(peer, "path"); validNetworkPath(path) {
				n.paths[path] = "active"
			}
		}
		return n
	}
	d := s.networkDevice(id)
	n.relayNodes = objects(d["relayNodes"])
	presence := s.devicePresence[id]
	now := time.Now()
	cutoff := now.Add(-75 * time.Second)
	serviceAt := time.UnixMilli(number(presence, "serviceCheckedAt"))
	if serviceAt.After(cutoff) {
		n.service = str(presence, "serviceState")
	}
	presenceAt := time.Unix(number(presence, "checkedAt"), 0)
	if online, known := s.presenceFor(d)["online"].(bool); known && (online || !flag(d, "independentRoutes")) {
		n.device = choose(online, "online", "offline")
	}
	if a != nil {
		if a.directory.at.After(cutoff) && a.directory.at.After(serviceAt) {
			n.service = a.directory.Detail
		}
		if a.availability.at.After(cutoff) && a.availability.at.After(presenceAt) {
			n.device = a.availability.Detail
		}
		if !a.complete || !flag(d, "connected") && len(object(d["network"])) == 0 {
			n.probes = a.probes.Snapshot()
			var byDial map[string][]Object
			n.addresses, byDial = a.addresses.SnapshotsByDial()
			if a.signalAttempted {
				n.signal = "disconnected"
			}
			if a.active {
				if n.service == "" && (a.step.Stage == "service" || a.step.Stage == "lookup" || a.step.Stage == "resolve") {
					n.service = "connecting"
				}
				if a.signalObserved {
					n.signal = "connected"
					if n.service == "" {
						n.service = "reachable"
					}
				} else if a.signalAttempted {
					n.signal = "connecting"
				}
			}
			for _, dial := range a.candidates {
				if !validNetworkPath(dial.Path) {
					continue
				}
				state := "unavailable"
				if a.active && dial.State != "warning" {
					state = "connecting"
				}
				n.routes = append(n.routes, Object{"path": dial.Path, "state": state, "via": dial.Via, "endpoint": dial.Endpoint, "candidateAddresses": byDial[dial.ID]})
				if a.active && dial.State != "warning" {
					n.paths[dial.Path] = "connecting"
				} else if n.paths[dial.Path] == nil {
					n.paths[dial.Path] = "unavailable"
				}
			}
			return n
		}
	}
	m := object(d["network"])
	n.signal = str(m, "signal")
	n.routes = objects(m["routes"])
	n.probes = object(m["probeNodes"])
	n.addresses = objects(m["candidateAddresses"])
	if n.service == "" && n.signal == "connected" {
		n.service = "reachable"
	}
	for path, state := range object(m["paths"]) {
		if validNetworkPath(path) {
			n.paths[path] = state
		}
	}
	if flag(d, "connected") {
		n.device = "online"
		if path := str(d, "path"); validNetworkPath(path) && len(n.paths) == 0 {
			n.paths[path] = "active"
		}
	}
	return n
}

func validNetworkPath(path string) bool {
	kind, protocol, ok := strings.Cut(path, " · ")
	if !ok || (kind != "P2P" && kind != "Relay") {
		return false
	}
	switch protocol {
	case "WebSocket", "WSS", "TCP", "WebRTC", "QUIC", "UDP":
		return true
	}
	return false
}

func networkStateText(m locales.Messages, state string) string {
	switch state {
	case "assigned":
		return m.NetworkAssigned()
	case "registered":
		return m.NetworkRegistered()
	case "expired":
		return m.NetworkExpired()
	case "probe-selected":
		return m.NetworkMappingSelected()
	case "probe-success":
		return m.NetworkMapped()
	case "probe-warning":
		return m.NetworkProbeFailed()
	case "probe-info":
		return m.NetworkConfigured()
	case "probe-running":
		return m.NetworkProbing()
	case "reachable":
		return m.NetworkReachable()
	case "connected":
		return m.NetworkConnected()
	case "online":
		return m.NetworkOnline()
	case "offline":
		return m.NetworkOffline()
	case "connecting":
		return m.NetworkChecking()
	case "active":
		return m.NetworkActive()
	case "standby":
		return m.NetworkStandby()
	case "unreachable", "unavailable":
		return m.NetworkUnavailable()
	case "disconnected":
		return m.DeviceDisconnected()
	case "denied":
		return m.NetworkDenied()
	case "error":
		return m.NetworkError()
	case "stopped", "disabled":
		return m.NetworkStopped()
	default:
		return m.NetworkUnknown()
	}
}

type networkRow struct {
	key, title, state, detail string
	latencyMs                 int64
}

func (s *State) connectionOverview(cx *core.Scope, id string, a *connectAttempt) core.Node {
	m := locales.For(cx)
	host := (id == "" || id == "local") && a == nil && s.api.CanHost()
	expanded := core.NewSignal(cx, false)
	failures := core.NewSignal(cx, false)
	overview := core.NewMemoFunc(cx, func() networkOverview { s.read(); return s.networkOverview(id, a) }, nil)
	rows := func() []networkRow {
		n := overview.Get()
		server := networkRow{key: "server", title: m.NetworkServer(), state: n.service}
		if n.signal != "" {
			server.detail = m.NetworkDirectory() + " · " + networkStateText(m, n.service) + "     " + m.NetworkSignal() + " · " + networkStateText(m, n.signal)
			server.state = ""
		}
		out := []networkRow{server, {key: "routes", title: m.NetworkRoutes()}}
		paths, attempted := n.transportRows(m, host)
		var failed []networkRow
		for _, r := range paths {
			switch r.state {
			case "unavailable", "failed", "error", "denied", "offline", "unreachable", "expired", "disconnected":
				failed = append(failed, r)
			default:
				out = append(out, r)
			}
		}
		if len(failed) > 0 {
			out = append(out, networkRow{key: "failures", title: fmt.Sprintf("%s · %d", m.FailedRoutes(), len(failed))})
			if failures.Get() {
				out = append(out, failed...)
			}
		}
		if attempted == 0 {
			out = append(out, networkRow{key: "empty", title: choose(host, m.NetworkNoPeers(), m.NetworkEmpty())})
		}
		hasDirect := len(n.addresses) > 0 || len(n.probes) > 0 || slices.ContainsFunc(paths, func(r networkRow) bool { return strings.HasPrefix(r.key, "P2P") })
		if hasDirect {
			out = append(out, networkRow{key: "candidates"})
		}
		if hasDirect && expanded.Get() {
			out = append(out, networkRow{key: "address-columns"})
			if services := n.stunRows(m); len(services) > 0 {
				out = append(out, networkRow{key: "stun", title: m.NetworkSTUNServices()})
				out = append(out, services...)
			}
		}
		return out
	}
	return core.View{TestID: "connection-network", Children: []core.Node{core.Each(rows, func(r networkRow) string { return r.key }, func(cx *core.Scope, item func() networkRow, _ func() int) core.Node {
		r := item()
		if r.key == "failures" {
			v := button(cx, "failed-routes", "", nil, "ghost", func() { failures.Set(!failures.GetUntracked()) }).(core.View)
			v.LabelFunc = func() string { return item().title }
			v.Expanded, v.ShowsExpanded = failures.Get, true
			v.Style.Padding = core.Symmetric(6, 0)
			v.Style.MinHeight = core.Pt(42)
			v.Children = []core.Node{dynamicText(cx, v.LabelFunc, 13, true), spacer(), core.Icon{SVGFunc: func() *core.SVG {
				if failures.Get() {
					return lucide.ChevronDown()
				}
				return lucide.ChevronRight()
			}, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14)}}}
			return v
		}
		if r.key == "candidates" {
			return candidateDisclosure(cx, expanded, m)
		}
		if r.key == "address-columns" {
			return candidateColumns(cx, overview.Get, host, m)
		}
		if r.key == "routes" || r.key == "stun" {
			t := label(cx, r.title, 12, true)
			t.Style.FontWeight = core.FontWeightSemibold
			head := []core.Node{t}
			if r.key == "routes" && a != nil && a.active {
				head = append(head, ui.Spinner{TestID: "connection-loading", Label: m.NetworkChecking(), Variant: ui.SpinnerSpokes, Size: 14})
			}
			return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Margin: core.Edges{Top: 14, Bottom: 4}}, Children: head}
		}
		if r.key == "empty" {
			return label(cx, r.title, 13, true)
		}
		icon := lucide.Cable
		switch r.key {
		case "server":
			icon = lucide.Server
		default:
			if strings.HasPrefix(r.key, "Relay") {
				icon = lucide.Network
			}
		}
		title := singleLine(cx, func() string { return item().title }, 13, false)
		title.Style.FlexGrow = 1
		if strings.HasPrefix(r.key, "stun|") {
			title.MaxLines = 0
			detail := dynamicText(cx, func() string { return item().detail }, 12, true)
			return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Padding: core.Symmetric(5, 0), Gap: 9}, Children: []core.Node{
				glyph(cx, lucide.Server, 15), core.View{Style: fill, Children: []core.Node{title, detail}},
			}}
		}
		state := dynamicText(cx, func() string {
			if item().key == "server" && item().detail != "" {
				return ""
			}
			return networkStateText(m, item().state)
		}, 12, true)
		state.TestID = "network-state-" + strings.ReplaceAll(r.key, " · ", "-")
		state.Style.FlexShrink = core.Shrink(0)
		state.StyleFunc = func() core.Style {
			color := palette(cx).mutedText
			switch item().state {
			case "active", "registered", "connected", "reachable", "online":
				color = core.RGB(0x22734f)
				if cx.Dark() {
					color = core.RGB(0x85c8a4)
				}
			case "error", "denied", "expired", "unreachable", "offline":
				color = ui.ColorsOf(cx).Now().Danger
			}
			return core.Style{Color: color}
		}
		detail := core.Show{When: func() bool { return item().detail != "" }, Then: func(cx *core.Scope) core.Node {
			return dynamicText(cx, func() string { return item().detail }, 11, true)
		}}
		body := core.View{Style: fill, Children: []core.Node{title, detail}}
		latency := dynamicText(cx, func() string { return item().latencyText() }, 12, true)
		style := core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Padding: core.Symmetric(3, 0), MinHeight: core.Pt(34), Gap: 9}
		if r.key == "server" {
			style.Margin.Top = 8
		}
		return core.View{Style: style, Children: []core.Node{glyph(cx, icon, 15), body, latency, state}}
	})}}
}

func (r networkRow) latencyText() string {
	if r.latencyMs > 0 {
		return fmt.Sprintf("%d ms", r.latencyMs)
	}
	return ""
}

func (n networkOverview) transportRows(m locales.Messages, host bool) ([]networkRow, int) {
	routes := n.routes
	if len(routes) == 0 {
		for path, state := range n.paths {
			routes = append(routes, Object{"path": path, "state": state})
		}
	}
	byKey := map[string]networkRow{}
	observedRelays := map[string]bool{}
	for _, d := range routes {
		path := str(d, "path")
		if !validNetworkPath(path) {
			continue
		}
		kind, protocol, _ := strings.Cut(connectivity.PathLabel(path), " · ")
		via, endpoint := str(d, "via"), qroute.NodeAddress(str(d, "endpoint"))
		title := m.NetworkDirect()
		r := networkRow{key: connectivity.PathLabel(path), state: str(d, "state"), latencyMs: number(d, "latencyMs")}
		if kind == "Relay" {
			title = m.NetworkRelay()
			r.detail = endpoint
			observedRelays[protocol+"|"+strings.ToLower(endpoint)] = true
			if via != "" || endpoint != "" {
				r.key += "|" + via + "|" + endpoint
			}
		}
		r.title = title + " · " + protocol
		if peer := str(d, "peer"); host && peer != "" {
			r.key += "|" + peer
		}
		if previous, ok := byKey[r.key]; ok {
			rank, prior := routeStateRank(r.state), routeStateRank(previous.state)
			if rank < prior || rank == prior && previous.latencyMs > 0 && (r.latencyMs <= 0 || r.latencyMs >= previous.latencyMs) {
				continue
			}
		}
		byKey[r.key] = r
	}
	attempted := len(byKey)
	for _, node := range n.relayNodes {
		for _, transport := range []string{"QUIC", "TCP", "WSS"} {
			path := "Relay · " + transport
			_, protocol, _ := strings.Cut(connectivity.PathLabel(path), " · ")
			address := qroute.NodeAddress(str(node, strings.ToLower(protocol)))
			if address == "" || observedRelays[protocol+"|"+strings.ToLower(address)] {
				continue
			}
			key := connectivity.PathLabel(path) + "|node|" + address
			byKey[key] = networkRow{key: key, title: m.NetworkRelay() + " · " + protocol, detail: address, state: str(node, "state")}
		}
	}
	var out []networkRow
	for _, key := range slices.Sorted(maps.Keys(byKey)) {
		out = append(out, byKey[key])
	}
	return out, attempted
}

func (n networkOverview) stunRows(m locales.Messages) []networkRow {
	services := map[string]map[string]string{}
	// Multiple devices and IP families may report the same service and protocol.
	states := []string{"info", "warning", "running", "success", "selected"}
	record := func(address, protocol, state string) {
		address = strings.ToLower(qroute.NodeAddress(address))
		if address == "" || (protocol != "UDP" && protocol != "TCP") || !slices.Contains(states, state) {
			return
		}
		if services[address] == nil {
			services[address] = make(map[string]string)
		}
		if slices.Index(states, state) > slices.Index(states, services[address][protocol]) {
			services[address][protocol] = state
		}
	}
	for key := range n.probes {
		protocol, address, _ := strings.Cut(key, " · ")
		if protocol == "TCP4" || protocol == "TCP6" {
			protocol = "TCP"
		}
		record(address, protocol, str(n.probes, key))
	}
	for _, route := range n.routes {
		state := str(route, "state")
		if state != "active" && state != "standby" {
			continue
		}
		var protocol string
		switch str(route, "path") {
		case "P2P · QUIC", "P2P · UDP", "P2P · Tailcat", "P2P · WebRTC":
			protocol = "UDP"
		case "P2P · TCP":
			protocol = "TCP"
		default:
			continue
		}
		state = choose(state == "active", "selected", "success")
		record(str(route, "localSTUN"), protocol, state)
		record(str(route, "peerSTUN"), protocol, state)
	}
	var out []networkRow
	for _, address := range slices.Sorted(maps.Keys(services)) {
		var lines []string
		for _, protocol := range []string{"UDP", "TCP"} {
			if state := services[address][protocol]; state != "" {
				lines = append(lines, protocol+" · "+networkStateText(m, "probe-"+state))
			}
		}
		out = append(out, networkRow{key: "stun|" + address, title: address, detail: strings.Join(lines, "\n")})
	}
	return out
}

func relayNodeAddresses(node Object) string {
	var addresses []string
	protocols := map[string][]string{}
	for _, protocol := range []string{"udp", "tcp", "wss"} {
		address := str(node, protocol)
		if address == "" {
			continue
		}
		if _, found := protocols[address]; !found {
			addresses = append(addresses, address)
		}
		protocols[address] = append(protocols[address], strings.ToUpper(protocol))
	}
	var lines []string
	for _, address := range addresses {
		lines = append(lines, address+" · "+strings.Join(protocols[address], " / "))
	}
	return strings.Join(lines, "\n")
}

func routeStateRank(state string) int {
	switch state {
	case "active":
		return 4
	case "standby":
		return 3
	case "connecting":
		return 2
	case "stopped":
		return 1
	default:
		return 0
	}
}

func (s *State) connectionHeader(cx *core.Scope, id string, a *connectAttempt, panelID string, close func()) core.Node {
	m := locales.For(cx)
	local := id == "local" || id == "" && a == nil && s.api.CanHost()
	name := dynamicText(cx, func() string {
		s.read()
		if local {
			return s.localDeviceName(cx)
		}
		if d := s.networkDevice(id); d != nil {
			return deviceName(d)
		}
		if a != nil && str(a.params, "code") != "" {
			return m.NetworkDevice() + " · " + str(a.params, "code")
		}
		return m.NetworkStatus()
	}, 18, false)
	name.TestID, name.Role, name.MaxLines = "connection-device-name", core.RoleHeader, 2
	name.Style.FontWeight = core.FontWeightSemibold
	identity := core.View{Style: fill, Children: []core.Node{name}}
	if !local && (id != "" || a != nil) {
		status := dynamicText(cx, func() string { s.read(); return networkStateText(m, s.networkOverview(id, a).device) }, 12, true)
		status.TestID = "network-state-device"
		identity.Children = append(identity.Children, status)
	}
	iconTarget := id
	if local {
		iconTarget = "local"
	}
	icon := core.View{Style: core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Width: core.Pt(36), Height: core.Pt(36), CornerRadius: 10, FlexShrink: core.Shrink(0)}, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).muted} }, Children: []core.Node{s.hostGlyph(cx, iconTarget, 19)}}
	// Live metrics change between frames. Acknowledge the copy operation
	// independently of the next diagnostic snapshot.
	var copied uint64
	copyLog := devicePanelAction(cx, "copy-connection-log", m.NetworkCopy(), lucide.Copy, func() {
		s.copy(s.connectionLog(id, a))
		copied = s.copyVersion
		s.changed()
	})
	done := core.NewMemo(cx, func() bool { s.read(); return copied == s.copyVersion && s.copiedValue != "" && copied != 0 })
	copyLog.Label = ""
	copyLog.LabelFunc = func() string { return choose(done.Get(), m.NetworkCopied(), m.NetworkCopy()) }
	copyLog.Tooltip = tooltipCard(cx, dynamicText(cx, copyLog.LabelFunc, 12, false))
	copyLog.Children = []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
		return glyph(cx, choose(done.Get(), lucide.Check, lucide.Copy), 16)
	})}
	actions := []core.Node{icon, identity, copyLog}
	if !ui.Touch(cx) {
		actions = append(actions, dialogCloseButton(cx, panelID+"-close", close))
	}
	return core.View{TestID: "connection-device-header", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10, FlexShrink: core.Shrink(0)}, Children: actions}
}
