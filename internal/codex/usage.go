package codex

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

type usageAccount struct{ Type, Email, PlanType, WorkspaceName string }
type limitWindow struct {
	UsedPercent                  *float64
	WindowDurationMins, ResetsAt int64
}
type limitBucket struct {
	LimitID, LimitName, PlanType string
	Primary, Secondary           *limitWindow
}
type usageLimits struct {
	AccountID           string
	RateLimits          limitBucket
	RateLimitsByLimitID map[string]limitBucket
}

func (p *Provider) Usage(ctx context.Context, r provider.UsageRequest) (provider.Usage, error) {
	return p.usageCache.Read(ctx, r, p.readUsage)
}

func usageError(err error) error {
	var e *rpc.Error
	if errors.As(err, &e) {
		return provider.UsageFailure(e.Error() + " " + string(e.Data))
	}
	return provider.ErrUnavailable
}

// A personal login identifies the same plan before and after a quota read.
// Without a named workspace, require a billing ID for organizational plans.
func (a usageAccount) identity(id string) provider.Usage {
	u := provider.UsageIdentity("codex", "", a.Email, a.WorkspaceName)
	if u.AccountKey != "" {
		switch a.PlanType {
		case "free", "go", "plus", "pro", "prolite", "promax":
			return u
		}
		if a.WorkspaceName != "" {
			return u
		}
	}
	if id == "" || u.AccountKey == "" {
		u.AccountKey = ""
		return u
	}
	return provider.UsageIdentity("codex", id, a.Email, "")
}

func (p *Provider) readUsage(ctx context.Context, identify bool) (provider.Usage, error) {
	p.mu.Lock()
	c := p.client
	p.mu.Unlock()
	if c == nil || !c.Alive() {
		return provider.Usage{}, provider.ErrUnavailable
	}
	read := func() (usageAccount, error) {
		var a struct{ Account usageAccount }
		err := c.Call(ctx, "account/read", map[string]bool{"refreshToken": false}, &a)
		return a.Account, err
	}
	a, err := read()
	if err != nil {
		return provider.Usage{}, usageError(err)
	}
	if a.Type != "chatgpt" {
		return provider.Usage{}, nil
	}
	if identify {
		return a.identity(""), nil
	}
	var limits usageLimits
	if err := c.Call(ctx, "account/rateLimits/read", map[string]bool{"excludeResetCreditDetails": true}, &limits); err != nil {
		return a.identity(""), usageError(err)
	}
	// An account switch during the network read must not relabel another plan.
	if current, err := read(); err != nil || current != a {
		p.usageCache.Invalidate()
		return provider.Usage{}, provider.ErrUnavailable
	}
	return limits.snapshot(a), nil
}

func (l usageLimits) snapshot(a usageAccount) provider.Usage {
	u := a.identity(l.AccountID)
	u.ObservedAt = time.Now().UnixMilli()
	u.Plan = a.PlanType
	if u.Plan == "" || u.Plan == "unknown" {
		u.Plan = l.RateLimits.PlanType
	}
	if u.Plan == "unknown" {
		u.Plan = ""
	}
	if u.Plan != "" {
		u.Plan = strings.ToUpper(u.Plan[:1]) + strings.ReplaceAll(u.Plan[1:], "_", " ")
	}
	add := func(id string, b limitBucket) {
		if id == "" {
			id = "codex"
		}
		name := b.LimitName
		if id != "codex" && name == "" {
			name = id
		}
		if strings.EqualFold(name, "codex") {
			name = ""
		}
		for i, w := range []*limitWindow{b.Primary, b.Secondary} {
			if w == nil || w.UsedPercent == nil || *w.UsedPercent < 0 {
				continue
			}
			window := provider.UsageWindow{Bucket: id, Secondary: i == 1, Name: name, Minutes: w.WindowDurationMins, UsedPercent: *w.UsedPercent, ResetsAt: w.ResetsAt}
			if id == "codex" {
				window.Shared = true
			} else if strings.HasPrefix(id, "gpt-") {
				window.Model = id
			}
			u.Windows = append(u.Windows, window)
		}
	}
	if len(l.RateLimitsByLimitID) == 0 {
		add(l.RateLimits.LimitID, l.RateLimits)
	} else {
		ids := make([]string, 0, len(l.RateLimitsByLimitID))
		for id := range l.RateLimitsByLimitID {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			add(id, l.RateLimitsByLimitID[id])
		}
	}
	return u
}

// A rolling update may include just one bucket or window. Never drop the
// other buckets or infer a fresh account identity from such a notification.
func (p *Provider) observeLimits(raw json.RawMessage) {
	var n struct{ RateLimits limitBucket }
	if json.Unmarshal(raw, &n) != nil {
		return
	}
	b := n.RateLimits
	if b.LimitID == "" {
		b.LimitID = "codex"
	}
	if b.Primary == nil && b.Secondary == nil {
		return
	}
	delta := usageLimits{RateLimits: b}.snapshot(usageAccount{})
	if len(delta.Windows) == 0 {
		return
	}
	p.usageCache.Changed(func(u provider.Usage) provider.Usage {
		u.Windows = slices.Clone(u.Windows)
		for _, w := range delta.Windows {
			i := slices.IndexFunc(u.Windows, func(old provider.UsageWindow) bool {
				return old.Bucket == w.Bucket && old.Secondary == w.Secondary
			})
			if i < 0 {
				u.Windows = append(u.Windows, w)
				continue
			}
			if w.Minutes == 0 {
				w.Minutes = u.Windows[i].Minutes
			}
			if w.ResetsAt == 0 {
				w.ResetsAt = u.Windows[i].ResetsAt
			}
			if b.LimitName == "" {
				w.Name = u.Windows[i].Name
			}
			u.Windows[i] = w
		}
		u.ObservedAt = delta.ObservedAt
		return u
	})
}
