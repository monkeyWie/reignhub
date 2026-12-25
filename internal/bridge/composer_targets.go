package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/monkeyWie/reignhub/internal/agentcli"
	"github.com/monkeyWie/reignhub/internal/clienthub"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
)

// Only an in-process composer can enumerate the controller's paired devices.
// A remote composer asks its execution host directly for that host's Agents.
func localComposerTargets(ctx context.Context, h *clienthub.Hub) ([]control.ComposerTarget, error) {
	cliMu.Lock()
	available := cliServers[h] != nil && cliIssues[h] == ""
	swarm := swarmEnabled[h]
	cliMu.Unlock()
	if !available {
		return nil, fmt.Errorf("请检查 Agent 协同与设备互联设置")
	}
	targets, err := discoverComposerTargets(ctx, h, swarm)
	if !swarm || ctx.Err() != nil {
		return targets, err
	}
	profiles, listErr := profileTargets(ctx, h)
	if listErr != nil {
		return nil, listErr
	}
	if len(profiles) == 0 {
		return targets, err
	}
	for i, p := range profiles {
		profiles[i].Offline = p.Offline || !slices.ContainsFunc(targets, func(t control.ComposerTarget) bool { return t.Device == p.Device && t.Agent == p.Agent })
	}
	return append(profiles, targets...), nil
}

func discoverComposerTargets(ctx context.Context, h agentcli.Controller, swarm bool) ([]control.ComposerTarget, error) {
	rows, err := h.List()
	if err != nil {
		return nil, err
	}
	// Share a budget across all peers. Preserve directory order regardless of
	// response order, and keep Device Link independent of Agent discovery.
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	type batch struct {
		agents []control.ComposerTarget
		err    error
	}
	batches := make([]batch, len(rows))
	devices := []control.ComposerTarget{}
	var pending sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, row := range rows {
		id, _ := row["id"].(string)
		if id == "" {
			continue
		}
		label, _ := row["name"].(string)
		label = strings.Join(strings.Fields(label), " ")
		if label == "" || label == "RAS" {
			label, _ = row["platform"].(string)
		}
		connected := row["connected"] == true
		if id != control.LocalTarget && connected && row["deviceLink"] == true {
			devices = append(devices, control.ComposerTarget{Device: id, Label: label})
		}
		if !swarm || !connected || row["delegationEnabled"] == false {
			continue
		}
		select {
		case slots <- struct{}{}:
			pending.Go(func() {
				defer func() { <-slots }()
				batches[i].agents, batches[i].err = composerAgents(probe, h, id, label)
			})
		case <-probe.Done():
			batches[i].err = probe.Err()
		}
	}
	pending.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	targets := []control.ComposerTarget{}
	for _, b := range batches {
		targets = append(targets, b.agents...)
		if err == nil {
			err = b.err
		}
	}
	if len(targets)+len(devices) == 0 && err != nil {
		return nil, err
	}
	return append(targets, devices...), nil
}

func composerAgents(ctx context.Context, h agentcli.Controller, id, label string) ([]control.ComposerTarget, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Ask the peer for its live Swarm catalogue. Its provider list alone
	// would still advertise Agents after Swarm was switched off.
	method := "providers"
	if id != control.LocalTarget {
		method = "composer.targets"
	}
	result, err := h.Call(ctx, id, control.Request{Method: method, Fresh: true})
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	if id != control.LocalTarget {
		var rows []control.ComposerTarget
		if err := json.Unmarshal(data, &rows); err != nil {
			return nil, err
		}
		var agents []control.ComposerTarget
		for _, t := range rows {
			if t.Device == control.LocalTarget && t.Profile == "" && t.Agent != "" && !t.Offline {
				agents = append(agents, control.ComposerTarget{Device: id, Label: label, Agent: t.Agent, Name: t.Name})
			}
		}
		return agents, nil
	}
	var agents []provider.Status
	if err := json.Unmarshal(data, &agents); err != nil {
		return nil, err
	}
	return control.ComposerAgents(id, label, agents), nil
}
