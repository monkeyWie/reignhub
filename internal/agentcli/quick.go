package agentcli

import (
	"context"
	"sync"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/provider"
)

// Authenticate exactly the argv seen by the user before expanding a pinned
// route. startVerified rechecks the revision as it resolves model and role.
func (s *Server) quickRun(ctx context.Context, r request) response {
	opts, ok := delegation.ParseRun(r.Args)
	if !ok || opts.Profile == "" {
		return response{Error: "Invalid profile selection."}
	}
	parent, source := s.parent(ctx, r)
	if parent.session == "" {
		return response{Error: "Cannot verify the originating Agent session. Run ReignHub directly with the literal profile reference. No task created."}
	}
	p, _, err := s.resolveProfile(ctx, opts.Profile, "")
	if err != nil {
		return response{Error: "The selected profile is unavailable. Select it again in ReignHub. No task created."}
	}
	parentMode, err := s.parentPermission(ctx, parent)
	if err != nil {
		return response{Error: err.Error()}
	}
	if !s.readyAgent(ctx, p.Device, p.Agent) {
		return response{Error: "The profile's device or Agent is unavailable. Check the connection and Agent in ReignHub. No task created."}
	}
	workspace := currentProject
	if len(r.Args) == 5 && r.Args[4] != autoWorkspace {
		workspace = r.Args[4]
	}
	r.Args = []string{"run", p.Device, p.Agent, workspace, "--profile", opts.Profile}
	return s.startVerified(ctx, p.Device, p.Agent, provider.CreateOptions{}, r, parent, source, parentMode)
}

type discoveredDevice struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Platform    string   `json:"platform,omitempty"`
	Agents      []choice `json:"agents"`
	Unavailable bool     `json:"unavailable,omitempty"`
}

// Share one deadline across connected devices. Preserve directory order and
// distinguish an unavailable catalogue from a successful empty catalogue.
func (s *Server) discover(ctx context.Context) response {
	rows, err := s.hub.List()
	if err != nil {
		return response{Error: "Cannot list devices. Check ReignHub."}
	}
	devices := []discoveredDevice{}
	for _, row := range rows {
		id, _ := row["id"].(string)
		if id == "" || row["connected"] != true {
			continue
		}
		name, _ := row["name"].(string)
		platform, _ := row["platform"].(string)
		devices = append(devices, discoveredDevice{ID: id, Name: name, Platform: platform, Agents: []choice{}, Unavailable: true})
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var pending sync.WaitGroup
	slots := make(chan struct{}, 4)
probeDevices:
	for i := range devices {
		select {
		case <-probe.Done():
			break probeDevices
		case slots <- struct{}{}:
			pending.Go(func() {
				defer func() { <-slots }()
				d := &devices[i]
				var agents []provider.Status
				if s.call(probe, d.ID, control.Request{Method: "providers"}, &agents) != nil {
					return
				}
				d.Unavailable = false
				for _, t := range control.ComposerAgents(d.ID, d.Name, agents) {
					d.Agents = append(d.Agents, choice{ID: t.Agent, Name: t.Name})
				}
			})
		}
	}
	pending.Wait()
	if ctx.Err() != nil {
		return response{Error: "Device discovery cancelled."}
	}
	return response{Result: devices}
}
