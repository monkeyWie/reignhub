package hubui

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/swarm"
)

type profileSource struct {
	id, key, name string
	online        bool
	cached        string
}

type peerProfiles struct {
	source           profileSource
	targets          []control.ComposerTarget
	fresh, reachable bool
}

func profileCacheKey(id string) string { return "profile-directory/" + url.PathEscape(id) }

func swarmDisabled(d Object) bool {
	return d["connected"] == true && d["delegationEnabled"] == false
}

func (s *State) swarmOff(id string) bool {
	if id == control.LocalTarget && s.host["delegationEnabled"] != nil {
		return s.host["delegationEnabled"] == false
	}
	for _, d := range s.devices {
		if str(d, "id") == id {
			return swarmDisabled(d)
		}
	}
	return false
}

func (s *State) profileSources(parent string) []profileSource {
	if s.swarmOff(parent) {
		return nil
	}
	var sources []profileSource
	for _, d := range s.devices {
		id := str(d, "id")
		if id == "" || id == parent || swarmDisabled(d) {
			continue
		}
		key := swarm.OwnerKey(str(d, "service"), str(d, "public"))
		if id == control.LocalTarget {
			key = swarm.OwnerKey(str(s.host, "serviceUrl"), str(s.host, "public"))
		}
		if key == "" {
			continue
		}
		sources = append(sources, profileSource{id: id, key: key, name: s.environmentName(id), online: s.connectionReady(id)})
	}
	return sources
}

// Fetch only public projections. Never send the current session, project,
// search term or draft to other devices. A slow peer cannot stall the parent.
func readPeerProfiles(ctx context.Context, api API, parent string, sources []profileSource) []peerProfiles {
	read, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	peers := make([]peerProfiles, len(sources))
	keys := []string{}
	jobs := make(chan int, len(peers))
	for i, source := range sources {
		peers[i].source = source
		if source.online {
			keys = append(keys, source.key)
			jobs <- i
		}
	}
	close(jobs)
	type answer struct {
		index   int
		targets []control.ComposerTarget
		fresh   bool
	}
	answers := make(chan answer, len(keys))
	for range min(4, len(keys)) {
		go func() {
			for i := range jobs {
				if read.Err() != nil {
					return
				}
				targets, err := profileResult[[]control.ComposerTarget](rpc(read, api, sources[i].id, "", "", "composer.profiles", Object{"fresh": true}))
				answers <- answer{i, targets, err == nil && len(targets) <= 256}
			}
		}()
	}
	var allowed []string
	routes := make(chan []string, 1)
	pending := len(keys)
	if pending > 0 {
		pending++
		go func() {
			list, err := profileResult[[]string](rpc(read, api, parent, "", "", "composer.profileRoutes", Object{"fresh": true, "params": keys}))
			if err != nil {
				list = nil
			}
			routes <- list
		}()
	}
collect:
	for range pending {
		select {
		case a := <-answers:
			if a.fresh {
				peers[a.index].targets, peers[a.index].fresh = a.targets, true
			}
		case allowed = <-routes:
		case <-read.Done():
			break collect
		}
	}
	for i := range peers {
		p := &peers[i]
		if !p.fresh {
			var cached profileCache
			if json.Unmarshal([]byte(p.source.cached), &cached) == nil && cached.Owner == p.source.key {
				p.targets = cached.Targets
			}
		}
		p.reachable = p.fresh && slices.Contains(allowed, p.source.key)
	}
	return peers
}

type profileCache struct {
	Owner   string
	Targets []control.ComposerTarget
}

func (s *State) cacheProfiles(id string, targets []control.ComposerTarget) {
	if id == control.LocalTarget {
		return
	}
	var list []control.ComposerTarget
	for _, t := range targets {
		if swarm.ValidRef(t.Profile) {
			list = append(list, t)
		}
	}
	key := profileCacheKey(id)
	var owner string
	for _, d := range s.devices {
		if str(d, "id") == id && !swarmDisabled(d) {
			owner = swarm.OwnerKey(str(d, "service"), str(d, "public"))
			break
		}
	}
	raw, err := json.Marshal(profileCache{owner, list})
	if owner == "" || err != nil || len(list) == 0 || len(raw) > 1<<20 {
		s.cx.Storage().RemoveItem(key)
		return
	}
	_ = s.cx.Storage().SetItem(key, string(raw))
}

func (e *referenceEditor) peerOptions(data *referenceResult, match func(string) bool) []referenceOption {
	l := e.s.messages()
	var options []referenceOption
	for _, peer := range data.peers {
		for _, t := range peer.targets {
			if !swarm.ValidRef(t.Profile) || !match(peer.source.name+" "+t.Name+" "+t.Agent+" "+t.AgentName+" "+t.ModelName+" "+t.Model) {
				continue
			}
			detail := profileDetails(l, t, peer.source.name)
			disabled := true
			switch {
			case !peer.fresh || t.Offline:
				detail = l.ReferenceOffline() + " · " + peer.source.name + " · " + t.Agent
			case t.Device != control.LocalTarget:
				detail = peer.source.name + " · " + l.ProfileUseOwner()
			case !peer.reachable:
				detail = peer.source.name + " · " + l.ProfileNoRoute()
			default:
				disabled = false
			}
			t.Profile += "." + peer.source.key
			t.Device = peer.source.key
			t.Offline = disabled
			ref := profileReference(t)
			ref.Host = data.read.host
			opt := referenceOption{ref: ref}
			opt.Label = t.Name
			opt.Detail = detail
			opt.Disabled = disabled
			options = append(options, opt)
		}
	}
	return options
}
