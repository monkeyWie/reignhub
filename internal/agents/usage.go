package agents

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/monkeyWie/reignhub/internal/provider"
)

// The Claude v1 adapter supplies the identity on the connection and rate
// windows on live usage updates. The ACP token count is unrelated to quota.
func (r *acpRuntime) HandleExtensionMethod(_ context.Context, method string, params json.RawMessage) (any, error) {
	if method != "_auth/status_update" || r.host.id != "claude-code" {
		return nil, acp.NewMethodNotFound(method)
	}
	var n struct {
		AuthStatus struct {
			Kind, Label string
			Account     struct{ Email, Organization string }
		}
	}
	if err := json.Unmarshal(params, &n); err != nil {
		return nil, acp.NewInvalidParams(nil)
	}
	a := n.AuthStatus
	var u provider.Usage
	if a.Kind == "account" {
		u = provider.UsageIdentity("claude", "", a.Account.Email, a.Account.Organization)
		u.Plan = strings.TrimPrefix(a.Label, "Claude ")
	}
	r.mu.Lock()
	r.account = u
	r.mu.Unlock()
	r.host.mu.Lock()
	if r.host.usage.AccountKey != u.AccountKey || r.host.usage.Plan != u.Plan {
		r.host.usage = u
		r.host.usageCache.Invalidate()
	}
	r.host.mu.Unlock()
	return nil, nil
}

type claudeWindow struct {
	Utilization *float64
	ResetsAt    int64
	Status      string
}

func (r *acpRuntime) observeUsage(account provider.Usage, raw any) {
	if account.Plan == "" || raw == nil {
		return
	}
	var info struct {
		claudeWindow
		RateLimitType  string
		UnifiedWindows map[string]claudeWindow
	}
	data, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(data, &info) != nil {
		return
	}
	p := r.host
	p.mu.Lock()
	defer p.mu.Unlock()
	if account.AccountKey != p.usage.AccountKey || account.Plan != p.usage.Plan {
		return
	}
	now := time.Now()
	for _, item := range []struct {
		key, name string
		mins      int64
	}{
		{"five_hour", "", 300}, {"seven_day", "", 10080}, {"seven_day_opus", "Opus", 10080}, {"seven_day_sonnet", "Sonnet", 10080},
	} {
		w := info.UnifiedWindows[item.key]
		if info.RateLimitType == item.key && (info.Utilization != nil || info.Status == "rejected") {
			w = info.claudeWindow
		}
		if w.ResetsAt <= now.Unix() {
			continue
		}
		// Rejected windows may have no utilization in the SDK. A reset
		// time by itself never establishes exhaustion.
		percent := 100.0
		if w.Status != "rejected" {
			if w.Utilization == nil || *w.Utilization < 0 || *w.Utilization > 1 {
				continue
			}
			percent = *w.Utilization * 100
		}
		window := provider.UsageWindow{Name: item.name, Minutes: item.mins, UsedPercent: percent, ResetsAt: w.ResetsAt}
		index := len(p.usage.Windows)
		for i, old := range p.usage.Windows {
			if old.Name == window.Name && old.Minutes == window.Minutes {
				index = i
				break
			}
		}
		if index == len(p.usage.Windows) {
			p.usage.Windows = append(p.usage.Windows, window)
		} else {
			p.usage.Windows[index] = window
		}
		p.usage.ObservedAt = now.UnixMilli()
		p.usageCache.Changed(nil)
	}
}
func (p *Provider) Usage(ctx context.Context, r provider.UsageRequest) (provider.Usage, error) {
	if p.zcodeLogin != nil {
		return p.zcodeUsage(ctx, r)
	}
	if p.standardAgyCLI() {
		return p.usageCache.Read(ctx, r, p.readAntigravityUsage)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.usage
	u.Windows = nil
	now := time.Now().Unix()
	for _, w := range p.usage.Windows {
		if w.ResetsAt > now {
			u.Windows = append(u.Windows, w)
		}
	}
	return u, ctx.Err()
}
