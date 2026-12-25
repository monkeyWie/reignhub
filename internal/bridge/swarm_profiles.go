//go:build !android && !ios

package bridge

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/monkeyWie/reignhub/internal/clienthub"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/swarm"
)

// Management belongs only to the local desktop. A paired controller can
// discover the issuing host's projections through composer.targets.
func manageProfiles(ctx context.Context, h *clienthub.Hub, method string, params json.RawMessage) (any, error) {
	cliMu.Lock()
	desktop := cliServers[h] != nil
	cliMu.Unlock()
	if !desktop {
		return nil, errors.New("请在运行 Agent 协同的电脑上管理预设")
	}
	if method == "host.delegation.profiles" {
		return desktopProfiles(ctx, h, false)
	}
	var p swarm.Profile
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	if method == "host.delegation.profile.delete" {
		return struct{}{}, swarm.Delete(ctx, h.DB.DB, p.Ref())
	}
	return swarm.Save(ctx, h.DB.DB, p)
}

func desktopProfiles(ctx context.Context, h *clienthub.Hub, discovery bool) ([]swarm.Profile, error) {
	profiles, err := swarm.List(ctx, h.DB.DB)
	if err != nil || len(profiles) == 0 {
		return profiles, err
	}
	rows, err := h.List()
	if err != nil {
		return nil, err
	}
	online := make(map[string]bool, len(rows))
	disabled := make(map[string]bool)
	for _, row := range rows {
		id, _ := row["id"].(string)
		online[id] = row["connected"] == true
		disabled[id] = online[id] && row["delegationEnabled"] == false
	}
	visible := profiles[:0]
	for _, p := range profiles {
		if discovery && disabled[p.Device] {
			continue
		}
		p.Offline = !online[p.Device]
		visible = append(visible, p)
	}
	return visible, nil
}

func profileTargets(ctx context.Context, h *clienthub.Hub) ([]control.ComposerTarget, error) {
	profiles, err := desktopProfiles(ctx, h, true)
	if err != nil {
		return nil, err
	}
	targets := make([]control.ComposerTarget, len(profiles))
	for i, p := range profiles {
		targets[i] = control.ProfileTarget(p)
	}
	return targets, nil
}
