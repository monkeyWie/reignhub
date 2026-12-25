package hubui

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/swarm"
)

func profileResult[T any](result any, err error) (T, error) {
	var out T
	if err != nil {
		return out, err
	}
	data, err := json.Marshal(result)
	if err == nil {
		err = json.Unmarshal(data, &out)
	}
	return out, err
}

func loadSwarmProfiles(ctx context.Context, api API) ([]swarm.Profile, error) {
	return profileResult[[]swarm.Profile](api.Call(ctx, "host.delegation.profiles", nil, "", nil))
}

func saveSwarmProfile(ctx context.Context, api API, p swarm.Profile) (swarm.Profile, error) {
	params, err := profileResult[Object](p, nil)
	if err != nil {
		return swarm.Profile{}, err
	}
	return profileResult[swarm.Profile](api.Call(ctx, "host.delegation.profile.save", params, "", nil))
}

func deleteSwarmProfile(ctx context.Context, api API, p swarm.Profile) error {
	_, err := api.Call(ctx, "host.delegation.profile.delete", Object{"id": p.ID, "revision": p.Revision}, "", nil)
	return err
}

func swarmTargets(ctx context.Context, api API) ([]control.ComposerTarget, error) {
	result := readReferences(ctx, api, referenceRead{composerDestination: composerDestination{host: control.LocalTarget}, trigger: "#"})
	return slices.DeleteFunc(result.targets, func(t control.ComposerTarget) bool { return t.Profile != "" || t.Agent == "" || t.Offline }), result.err
}

func swarmModels(ctx context.Context, api API, device, agent string) ([]provider.Model, error) {
	models := func(cwd string) ([]provider.Model, error) {
		return profileResult[[]provider.Model](rpc(ctx, api, device, agent, "", "models", Object{"fresh": true, "options": Object{"cwd": cwd}}))
	}
	rows, err := models("")
	if err != nil || len(rows) > 0 {
		return rows, err
	}
	// Workspace-scoped catalogues must use the destination's own path.
	folder, err := rpc(ctx, api, device, agent, "", "directory.workspace", Object{"fresh": true})
	if err != nil {
		return nil, err
	}
	if cwd := str(object(folder), "path"); cwd != "" {
		return models(cwd)
	}
	return rows, nil
}
