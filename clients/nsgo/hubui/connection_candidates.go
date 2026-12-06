package hubui

import (
	"maps"
	"slices"
	"strings"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/monkeyWie/reignhub/internal/connectivity"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func candidateDisclosure(cx *core.Scope, expanded *core.Signal[bool], m locales.Messages) core.Node {
	title := m.NetworkCandidateAddresses()
	v := button(cx, "candidate-addresses", title, nil, "ghost", func() { expanded.Set(!expanded.Get()) }).(core.View)
	v.Expanded, v.ShowsExpanded = expanded.Get, true
	v.Style.MinHeight = core.Pt(42)
	v.Style.Padding = core.Symmetric(6, 0)
	v.Children = []core.Node{label(cx, title, 13, false), spacer(), core.Icon{SVGFunc: func() *core.SVG {
		if expanded.Get() {
			return lucide.ChevronDown()
		}
		return lucide.ChevronRight()
	}, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14)}}}
	return v
}

func (n networkOverview) sideAddresses(side string, m locales.Messages, host bool) []networkRow {
	type entry struct {
		address, protocol, kind string
		servers                 []string
		current                 bool
	}
	items := map[string]*entry{}
	add := func(addr, protocol, kind, server string, current bool) {
		addr = connectivity.CandidateEndpoint(addr)
		if addr == "" {
			return
		}
		key := protocol + "|" + addr
		v := items[key]
		if v == nil {
			v = &entry{address: addr, protocol: protocol}
			items[key] = v
		}
		if kind != "" && (v.kind == "" || kind == "srflx") {
			v.kind = kind
		}
		if server != "" && !slices.Contains(v.servers, server) {
			v.servers = append(v.servers, server)
		}
		v.current = v.current || current
	}
	for _, c := range n.addresses {
		if str(c, "side") == side {
			add(str(c, "address"), str(c, "protocol"), str(c, "kind"), str(c, "server"), false)
		}
	}
	for _, r := range n.routes {
		kind, protocol, _ := strings.Cut(connectivity.PathLabel(str(r, "path")), " · ")
		if kind != "P2P" {
			continue
		}
		for _, c := range objects(r["candidateAddresses"]) {
			if str(c, "side") == side {
				add(str(c, "address"), str(c, "protocol"), str(c, "kind"), str(c, "server"), false)
			}
		}
		if protocol == "WebRTC" {
			protocol = "UDP"
		} else if protocol == "WSS" || protocol == "WebSocket" {
			protocol = "TCP"
		}
		if !host && side == "peer" && str(r, "via") == "direct" {
			add(str(r, "endpoint"), protocol, "", "", false)
		}
		state := str(r, "state")
		if state != "active" && state != "standby" {
			continue
		}
		field, server := "localAddress", "localSTUN"
		if side == "peer" {
			field, server = "peerAddress", "peerSTUN"
		}
		add(str(r, field), protocol, "", str(r, server), state == "active")
	}
	var rows []networkRow
	for _, key := range slices.Sorted(maps.Keys(items)) {
		v := items[key]
		info := []string{v.protocol}
		switch v.kind {
		case "srflx":
			info = append(info, m.NetworkMappedAddress())
		case "host":
			info = append(info, m.NetworkInterfaceAddress())
		case "prflx":
			info = append(info, m.NetworkPeerReflexive())
		}
		if v.current {
			info = append(info, m.NetworkActive())
		}
		slices.Sort(v.servers)
		details := append([]string{strings.Join(info, " · ")}, v.servers...)
		rows = append(rows, networkRow{key: key, title: v.address, detail: strings.Join(details, "\n")})
	}
	return rows
}

func candidateColumns(cx *core.Scope, overview func() networkOverview, host bool, m locales.Messages) core.Node {
	column := func(side, title string) core.Node {
		list := core.NewMemoFunc(cx, func() []networkRow { return overview().sideAddresses(side, m, host) }, slices.Equal)
		return core.View{TestID: "candidate-column-" + side, Style: core.Style{FlexBasis: core.Pt(0), FlexGrow: 1, MinWidth: core.Pt(0), Gap: 6}, Children: []core.Node{
			label(cx, title, 12, true),
			core.Show{When: func() bool { return len(list.Get()) == 0 }, Then: func(cx *core.Scope) core.Node { return label(cx, m.NetworkNoAddress(), 12, true) }},
			core.Each(list.Get, func(r networkRow) string { return r.key }, func(cx *core.Scope, item func() networkRow, _ func() int) core.Node {
				return core.View{Style: core.Style{MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
					dynamicText(cx, func() string { return item().title }, 12, false), dynamicText(cx, func() string { return item().detail }, 11, true),
				}}
			}),
		}}
	}
	left, right := "local", "peer"
	if host {
		left, right = right, left
	}
	return core.View{Style: core.Style{Direction: core.Row, Gap: 14, Padding: core.All(10), CornerRadius: 8}, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).muted} }, Children: []core.Node{
		column(left, m.NetworkController()), column(right, m.NetworkControlled()),
	}}
}
