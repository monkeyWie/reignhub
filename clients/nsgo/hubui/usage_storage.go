package hubui

import (
	"encoding/json"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/nsgo-dev/nsgo/core"
)

const usagePrefix = "usage-snapshot/"

type storedUsage struct {
	Revision int64
	Usage    provider.Usage
}

func (r usageRoute) storageKey() string {
	return usagePrefix + url.PathEscape(r.target) + "/" + url.PathEscape(r.provider)
}

// One observation per executor and Agent. The age of an observation only
// controls revalidation. Identity changes and device removal invalidate it.
func (s *State) loadUsageSnapshots() {
	s.usageSnapshots = make(map[usageRoute]provider.Usage)
	s.usageRevisions = make(map[usageRoute]int64)
	core.Untracked(s.cx, func() bool {
		store := s.cx.Storage()
		for _, key := range store.Keys() {
			suffix, ok := strings.CutPrefix(key, usagePrefix)
			if !ok {
				continue
			}
			target, id, ok := strings.Cut(suffix, "/")
			target, e1 := url.PathUnescape(target)
			id, e2 := url.PathUnescape(id)
			var rec storedUsage
			raw, _ := store.GetItem(key)
			if !ok || e1 != nil || e2 != nil || target == "" || id == "" || json.Unmarshal([]byte(raw), &rec) != nil || rec.Usage.NeedsRead {
				store.RemoveItem(key)
				continue
			}
			r := usageRoute{target, id}
			s.usageSnapshots[r], s.usageRevisions[r] = rec.Usage, rec.Revision
		}
		return true
	})
}

func (s *State) forgetUsage(target, agent string) {
	for route := range s.usageSnapshots {
		if route.target == target && (agent == "" || route.provider == agent) {
			delete(s.usageSnapshots, route)
			delete(s.usageRevisions, route)
			s.cx.Storage().RemoveItem(route.storageKey())
		}
	}
}

func (s *State) usageRevision(route usageRoute) int64 {
	agents := s.workspace(route.target).providers
	if route.target == "local" && len(s.localProviders) > 0 {
		agents = s.localProviders
	} else if route.target == s.target && len(agents) == 0 {
		agents = s.providers
	}
	for _, a := range agents {
		if str(a, "id") == route.provider {
			return number(a, "usageRevision")
		}
	}
	return 0
}

// Query support may change independently of account access. Keep the last
// observation and timestamp unless access was denied or the account changed.
func (s *State) observeUsage(route usageRoute, u provider.Usage) {
	if u.NeedsRead || u.ObservedAt == 0 && u.Issue == "" && u.AccountKey == "" {
		return
	}
	prev := s.usageSnapshots[route]
	switch u.Issue {
	case provider.UsageDenied:
		u = provider.Usage{AccountKey: u.AccountKey, Account: u.Account, Issue: u.Issue, RetryAt: u.RetryAt}
	case provider.UsageLimited, provider.UsageFailed, provider.UsageUnsupported:
		if (u.AccountKey == "" || u.AccountKey == prev.AccountKey) && prev.ObservedAt > 0 && prev.ObservedAt >= u.ObservedAt {
			prev.Issue, prev.RetryAt = u.Issue, u.RetryAt
			u = prev
		}
	default:
		if prev.AccountKey == u.AccountKey && prev.ObservedAt > u.ObservedAt {
			return
		}
	}
	u.Cooldown = false
	rev := s.usageRevision(route)
	if reflect.DeepEqual(s.usageSnapshots[route], u) && s.usageRevisions[route] == rev {
		return
	}
	s.usageSnapshots[route], s.usageRevisions[route] = u, rev
	if data, err := json.Marshal(storedUsage{rev, u}); err == nil {
		_ = s.cx.Storage().SetItem(route.storageKey(), string(data))
	}
	s.changed()
}

func (s *State) usageNeedsRead(src usageSource, manual bool, now time.Time) bool {
	r := usageRoute{src.target, src.id}
	u := s.usageSnapshots[r]
	if u.RetryAt > now.UnixMilli() {
		return false
	}
	age := now.Sub(time.UnixMilli(u.ObservedAt))
	if u.Issue == "" && u.ObservedAt > 0 && age >= 0 && age < provider.UsageCooldown && !u.Changed && src.revision == s.usageRevisions[r] {
		return false
	}
	if manual || src.revision != s.usageRevisions[r] {
		return true
	}
	switch u.Issue {
	case provider.UsageDenied, provider.UsageUnsupported:
		return false
	case "":
		return u.ObservedAt == 0 || age < 0 || age >= provider.UsageTTL || u.Changed
	default:
		return true
	}
}

// A transient read failure does not invalidate a known future reset. Never
// use persisted availability to authorize a send or assume a reset succeeded.
func usageForSchedule(u provider.Usage, model string) provider.QuotaStatus {
	if u.Issue == provider.UsageLimited || u.Issue == provider.UsageFailed {
		u.Issue = ""
	}
	return u.Quota(model)
}
