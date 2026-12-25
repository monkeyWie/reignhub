package control

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/swarm"
)

// ProfileNetwork is the initiating desktop's own device directory.
type ProfileNetwork interface {
	List() ([]map[string]any, error)
	Call(context.Context, string, Request) (any, error)
}

type ProfileAccess struct {
	Network ProfileNetwork
	Resolve func(context.Context, string) (swarm.Profile, error)
}

func (d *Dispatcher) SetProfileAccess(access ProfileAccess) {
	d.delegationMu.Lock()
	defer d.delegationMu.Unlock()
	d.profileAccess = access
}

func (d *Dispatcher) profilesAccess() ProfileAccess {
	d.delegationMu.RLock()
	defer d.delegationMu.RUnlock()
	if !d.delegation {
		return ProfileAccess{}
	}
	return d.profileAccess
}

func ProfilePeers(h ProfileNetwork) map[string]string {
	peers := map[string]string{}
	if h == nil {
		return peers
	}
	rows, err := h.List()
	if err != nil {
		return peers
	}
	for _, row := range rows {
		id, _ := row["id"].(string)
		if id == "" || id == LocalTarget || row["connected"] != true || row["delegationEnabled"] == false {
			continue
		}
		service, _ := row["service"].(string)
		public, _ := row["public"].(string)
		key := swarm.OwnerKey(service, public)
		if key == "" {
			continue
		}
		if prev, ok := peers[key]; ok && prev != id {
			peers[key] = ""
		} else {
			peers[key] = id
		}
	}
	return peers
}

// Report only the intersection, never the parent's other pairings.
func (d *Dispatcher) profileRoutes(raw json.RawMessage) ([]string, error) {
	var keys []string
	if len(raw) > 128<<10 || json.Unmarshal(raw, &keys) != nil || len(keys) > 1024 {
		return nil, swarm.ErrInvalid
	}
	peers := ProfilePeers(d.profilesAccess().Network)
	routes := []string{}
	for _, key := range keys {
		if peers[key] != "" {
			routes = append(routes, key)
		}
	}
	return routes, nil
}

type ProfileCheck struct {
	Target ComposerTarget `json:"target"`
	Digest [32]byte       `json:"digest"`
}

// Only the owner can expand the private role. Send the resulting digest
// back for task matching, and recheck the revision on the actual write.
func (d *Dispatcher) localProfileInput(ctx context.Context, r Request) (swarm.Profile, string, error) {
	resolve := d.profilesAccess().Resolve
	if resolve == nil || !swarm.ValidRef(r.ChildProfile) || len(r.Text) > 64<<10 {
		return swarm.Profile{}, "", swarm.ErrStale
	}
	p, err := resolve(ctx, r.ChildProfile)
	if err != nil || p.Device != LocalTarget || p.Ref() != r.ChildProfile || p.Offline {
		return swarm.Profile{}, "", swarm.ErrStale
	}
	input := p.Prompt(r.Text)
	if len(input) > 64<<10 {
		return swarm.Profile{}, "", swarm.ErrInvalid
	}
	return p, input, nil
}

func (d *Dispatcher) checkProfile(ctx context.Context, r Request) (ProfileCheck, error) {
	p, input, err := d.localProfileInput(ctx, r)
	if err != nil {
		return ProfileCheck{}, err
	}
	return ProfileCheck{Target: ProfileTarget(p), Digest: sha256.Sum256([]byte(strings.TrimSpace(input)))}, nil
}

func CheckPeerProfile(ctx context.Context, h ProfileNetwork, ref, text string) (string, ProfileCheck, error) {
	local, owner, ok := swarm.SplitRoute(ref)
	if !ok || owner == "" {
		return "", ProfileCheck{}, swarm.ErrInvalid
	}
	peer := ProfilePeers(h)[owner]
	if peer == "" {
		return "", ProfileCheck{}, swarm.ErrStale
	}
	read, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	result, err := h.Call(read, peer, Request{Method: "composer.profileCheck", ChildProfile: local, Text: text, Fresh: true})
	if err != nil {
		return "", ProfileCheck{}, err
	}
	var check ProfileCheck
	raw, err := json.Marshal(result)
	if err != nil || json.Unmarshal(raw, &check) != nil || check.Digest == ([32]byte{}) || check.Target.Profile != local || check.Target.Device != LocalTarget || check.Target.Offline || !validComposerSelection(Request{Targets: []ComposerTarget{check.Target}}) {
		return "", ProfileCheck{}, swarm.ErrStale
	}
	check.Target.Profile = ref
	check.Target.Device = owner
	return peer, check, nil
}
