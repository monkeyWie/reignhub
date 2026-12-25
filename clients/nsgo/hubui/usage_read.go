package hubui

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/nsgo-dev/nsgo/core"
)

type usageRoute struct{ target, provider string }

// Both the usage panel and the composer read the executor's UsageCache.
// Fresh skips the controller's offline projection, not provider rate limits.
func fetchUsage(ctx context.Context, api API, route usageRoute, options Object) (provider.Usage, bool) {
	value, err := rpc(ctx, api, route.target, route.provider, "", "usage", Object{"fresh": true, "params": options})
	if err != nil || value == nil {
		return provider.Usage{}, false
	}
	raw, err := json.Marshal(value)
	var usage provider.Usage
	if err != nil || json.Unmarshal(raw, &usage) != nil {
		return provider.Usage{}, false
	}
	return usage, true
}

// Bound both discovery and quota requests across all providers. A slow
// executor only delays the choice of a source for its own provider.
func readUsage(ctx context.Context, api API, sources []usageEntry, manual bool, publish func(int, provider.Usage, bool)) {
	groups := map[string][]int{}
	for i, source := range sources {
		groups[source.id] = append(groups[source.id], i)
	}
	workers := make(chan struct{}, 6)
	request := func(i int, identify bool) (provider.Usage, bool) {
		if !sources[i].loading {
			return sources[i].Usage, true
		}
		select {
		case workers <- struct{}{}:
		case <-ctx.Done():
			return provider.Usage{}, false
		}
		defer func() { <-workers }()
		source := sources[i]
		return fetchUsage(ctx, api, usageRoute{source.target, source.id}, Object{"identify": identify, "manual": manual})
	}
	var all sync.WaitGroup
	for _, indexes := range groups {
		all.Go(func() {
			if !slices.ContainsFunc(indexes, func(i int) bool { return sources[i].loading }) {
				return
			}
			if len(indexes) == 1 {
				i := indexes[0]
				u, ok := request(i, false)
				publish(i, u, ok)
				return
			}
			entries := make([]usageEntry, len(indexes))
			var calls sync.WaitGroup
			for j, i := range indexes {
				calls.Go(func() {
					u, ok := request(i, true)
					entries[j] = usageEntry{usageSource: sources[i].usageSource, Usage: u, failed: !ok}
				})
			}
			calls.Wait()
			chosen := map[string]int{}
			for j, e := range entries {
				if e.failed || e.AccountKey == "" {
					continue
				}
				if prev, ok := chosen[e.AccountKey]; !ok || preferUsage(e, entries[prev]) {
					chosen[e.AccountKey] = j
				}
			}
			// Read once per known account, then fan out the result to its routes.
			// Unknown identities remain independent.
			groups := make(map[int][]int)
			for j, e := range entries {
				if e.failed {
					publish(indexes[j], provider.Usage{}, false)
					continue
				}
				winner := j
				if e.AccountKey != "" {
					winner = chosen[e.AccountKey]
				}
				groups[winner] = append(groups[winner], indexes[j])
			}
			for j, routes := range groups {
				calls.Go(func() {
					winner := indexes[j]
					u, ok := entries[j].Usage, true
					if u.NeedsRead {
						u, ok = request(winner, false)
					}
					for _, i := range routes {
						if i != winner && u.AccountKey != entries[j].AccountKey {
							// Never share an observation across an account change.
							if sources[i].loading {
								publish(i, provider.Usage{}, false)
							}
							continue
						}
						if sources[i].loading || (i != winner && ok && (u.Issue != "" || u.ObservedAt > sources[i].ObservedAt)) {
							publish(i, u, ok)
						}
					}
				})
			}
			calls.Wait()
		})
	}
	all.Wait()
}

// Never route around a provider restriction by picking a different device.
func preferUsage(next, prev usageEntry) bool {
	priority := func(e usageEntry) int {
		switch {
		case e.Issue == provider.UsageDenied:
			return 6
		case e.Issue == provider.UsageLimited:
			return 5
		case e.Cooldown || !e.NeedsRead && e.ObservedAt > time.Now().Add(-provider.UsageCooldown).UnixMilli():
			return 4
		case e.Changed:
			return 3
		case !e.NeedsRead && e.Issue == "":
			return 2
		case e.NeedsRead:
			return 1
		default:
			return 0
		}
	}
	if a, b := priority(next), priority(prev); a != b {
		return a > b
	}
	if next.RetryAt != prev.RetryAt {
		return next.RetryAt > prev.RetryAt
	}
	if next.ObservedAt != prev.ObservedAt {
		return next.ObservedAt > prev.ObservedAt
	}
	return next.target == "local" && prev.target != "local"
}

// A newly opened composer can use a meter already observed on the host,
// even if another device opened Usage. Never spend a vendor read here.
func (s *State) watchCachedUsage(cx *core.Scope) {
	var cancel context.CancelFunc
	var prior usageSource
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	cx.Cleanup(stop)
	cx.Effect(func() {
		s.read()
		source := usageSource{}
		if s.connected() && s.agentCapability("usage") {
			for _, agent := range s.providers {
				if id := str(agent, "id"); id == str(s.selected, "providerId") {
					source = usageSource{target: s.target, id: id, revision: number(agent, "usageRevision")}
					break
				}
			}
		}
		if prior == source {
			return
		}
		stop()
		prior = source
		if source.id == "" {
			return
		}
		route := usageRoute{source.target, source.id}
		var ctx context.Context
		ctx, cancel = context.WithTimeout(s.ctx, 10*time.Second)
		go func() {
			u, ok := fetchUsage(ctx, s.api, route, Object{"cachedOnly": true})
			cx.Post(func() {
				if ok && ctx.Err() == nil {
					// An unchanged host observation cannot clear a newer local backoff.
					prev := s.usageSnapshots[route]
					if u.AccountKey == prev.AccountKey && u.ObservedAt <= prev.ObservedAt && u.Issue == "" {
						return
					}
					s.observeUsage(route, u)
				}
			})
		}()
	})
}
