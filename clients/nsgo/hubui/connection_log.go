package hubui

import (
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	qroute "github.com/monkeyWie/qent/route"
)

const diagnosticLimit = 300

// Export only connection metadata. Pairing params, commands and conversations
// must never be serialized into a diagnostic report.
var diagnosticURL = regexp.MustCompile(`(?i)(?:https?|wss?)://[^\s<>"']+`)
var diagnosticSecret = regexp.MustCompile(`(?i)("?(?:token|password|secret|authorization|key|grant)"?\s*[:=]\s*)(?:"[^"\r\n]*"|[^\s,;]+)`)
var diagnosticBearer = regexp.MustCompile(`(?i)Bearer\s+[^\s,;]+`)

func safeDiagnostic(value string) string {
	value = diagnosticURL.ReplaceAllStringFunc(value, func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil {
			return "[redacted URL]"
		}
		u.User, u.RawQuery, u.Fragment = nil, "", ""
		return u.String()
	})
	value = diagnosticBearer.ReplaceAllString(value, "Bearer [redacted]")
	value = diagnosticSecret.ReplaceAllString(value, "${1}[redacted]")
	if len(value) > 4096 {
		value = value[:4096] + "…"
	}
	return value
}
func appendDiagnostic(events []connectionStep, p qroute.Progress) []connectionStep {
	p.Message, p.Detail = safeDiagnostic(p.Message), safeDiagnostic(p.Detail)
	if len(events) > 0 && events[len(events)-1].Progress == p {
		return events
	}
	events = append(events, connectionStep{Progress: p, at: time.Now()})
	if len(events) > diagnosticLimit {
		events = append([]connectionStep(nil), events[len(events)-diagnosticLimit:]...)
	}
	return events
}
func (s *State) logConnection(id, stage, message, detail, state string) {
	if stage == "address" {
		return
	}
	h := s.connection(id)
	h.diagnostics = appendDiagnostic(h.diagnostics, qroute.Progress{Stage: stage, Message: message, Detail: detail, State: state})
}
func (s *State) observeTransports() {
	for _, d := range s.devices {
		id := str(d, "id")
		h := s.connection(id)
		state := fmt.Sprintf("connected=%t path=%s", flag(d, "connected"), str(d, "path"))
		if !h.observed || h.lastTransport != state {
			l := s.messages()
			message, level := l.ConnStepTransportReady(), "success"
			if !flag(d, "connected") {
				message, level = l.ConnStepTransportLost(), "warning"
			}
			s.logConnection(id, "transport", message, state, level)
			h.observed, h.lastTransport = true, state
			if flag(d, "connected") {
				s.resumeTransfers(id, "")
			}
		}
	}
}
func (s *State) connectionLog(id string, a *connectAttempt) string {
	var b strings.Builder
	fmt.Fprintf(&b, "ReignHub connection diagnostics\nRuntime: %s/%s %s\nClient: %s\nDevice: %s\nStatus: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version(), s.clientName, id, s.connectionTitle(id))
	if (id == "" || id == "local") && a == nil && s.api.CanHost() {
		network := object(s.host["network"])
		fmt.Fprintf(&b, "Host: %s\nName: %s\nService: %s\nHost transport: %s\n", safeDiagnostic(str(s.host, "deviceId")), safeDiagnostic(str(s.host, "name")), safeDiagnostic(str(s.host, "serviceUrl")), safeDiagnostic(str(network, "state")))
	}
	if detail := s.connectionDetails(id); detail != "" {
		fmt.Fprintf(&b, "Details: %s\n", safeDiagnostic(detail))
	}
	for _, d := range s.devices {
		if str(d, "id") == id {
			fmt.Fprintf(&b, "Name: %s\nService: %s\nTransport: connected=%t path=%s\n", safeDiagnostic(deviceName(d)), safeDiagnostic(str(d, "service")), flag(d, "connected"), str(d, "path"))
		}
	}
	overview := s.networkOverview(id, a)
	fmt.Fprintf(&b, "Control server: %s\nSignaling: %s\nDevice presence: %s\n", overview.service, overview.signal, overview.device)
	for _, node := range overview.relayNodes {
		fmt.Fprintf(&b, "Go relay: %s = %s\n", strings.ReplaceAll(relayNodeAddresses(node), "\n", ", "), str(node, "state"))
	}
	for _, path := range slices.Sorted(maps.Keys(overview.paths)) {
		fmt.Fprintf(&b, "Route: %s = %s\n", path, str(overview.paths, path))
	}
	routeLines := make([]string, 0, len(overview.routes))
	for _, route := range overview.routes {
		line := fmt.Sprintf("Candidate: %s %s %s = %s", str(route, "path"), str(route, "via"), safeDiagnostic(str(route, "endpoint")), str(route, "state"))
		if local, peer := str(route, "localSTUN"), str(route, "peerSTUN"); local != "" || peer != "" {
			line += fmt.Sprintf(" localSTUN=%s peerSTUN=%s", local, peer)
		}
		if ms := number(route, "latencyMs"); ms > 0 {
			line += fmt.Sprintf(" (%d ms)", ms)
		}
		routeLines = append(routeLines, line)
	}
	slices.Sort(routeLines)
	for _, line := range routeLines {
		fmt.Fprintln(&b, line)
	}
	for _, node := range slices.Sorted(maps.Keys(overview.probes)) {
		fmt.Fprintf(&b, "Discovery: %s = %s\n", safeDiagnostic(node), str(overview.probes, node))
	}
	if summary := s.networkSummary(id); summary != "" {
		fmt.Fprintf(&b, "Network:\n%s\n", summary)
	}
	events := append([]connectionStep(nil), s.connection(id).diagnostics...)
	if id != "" {
		events = append(events, s.connection("").diagnostics...)
	}
	if a != nil {
		fmt.Fprintf(&b, "Endpoint: %s\nAttempt: active=%t complete=%t\n", safeDiagnostic(str(a.params, "service")), a.active, a.complete)
		if !a.started.IsZero() {
			fmt.Fprintf(&b, "Attempt started: %s\n", s.localTime(a.started).Format(time.RFC3339Nano))
		}
		if !a.finished.IsZero() {
			fmt.Fprintf(&b, "Attempt ended: %s\n", s.localTime(a.finished).Format(time.RFC3339Nano))
		}
		events = append(events, a.events...)
		if a.err != "" {
			fmt.Fprintf(&b, "Attempt error: %s\n", safeDiagnostic(a.err))
		}
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].at.Before(events[j].at) })
	if len(events) > diagnosticLimit {
		events = events[len(events)-diagnosticLimit:]
	}
	for _, e := range events {
		fmt.Fprintf(&b, "%s [%s/%s] %s", s.localTime(e.at).Format(time.RFC3339Nano), e.Stage, e.State, e.Message)
		if e.Detail != "" {
			fmt.Fprintf(&b, " | %s", e.Detail)
		}
		b.WriteByte('\n')
	}
	return b.String()
}
