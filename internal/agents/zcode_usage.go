package agents

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
)

const zcodeQuotaPath = "/api/monitor/usage/quota/limit"

// Only the login granted to this ReignHub Provider is in scope. Account
// discovery must never issue a project token or contact the plan service.
type zcodeUsageAccount struct {
	family     string
	generation string
	key, label string
}

func (a *zcodeDesktopAuth) usageAccount(ctx context.Context) (zcodeUsageAccount, error) {
	plans, connected := zcodeConnections(filepath.Dir(a.store.path))
	active, err := a.store.secret(ctx, zcodeActiveProviderKey)
	if err != nil {
		return zcodeUsageAccount{}, err
	}
	family := active
	if (family != "zai" && family != "bigmodel") || !connected[family] {
		switch {
		case connected["zai"] && connected["bigmodel"]:
			return zcodeUsageAccount{}, &provider.UsageError{Reason: provider.UsageUnsupported}
		case connected["zai"]:
			family = "zai"
		case connected["bigmodel"]:
			family = "bigmodel"
		default:
			return zcodeUsageAccount{}, nil
		}
	}
	if plans[family] != zcodePlanIndividual {
		return zcodeUsageAccount{}, &provider.UsageError{Reason: provider.UsageUnsupported}
	}
	account := zcodeUsageAccount{family: family}
	if key := a.manualKey(family); key != "" {
		// A manually configured key can bill a different account.
		account.generation = zcodeFingerprint(key)
		return account, nil
	}
	token, err := a.token.loginToken(ctx, family)
	if err != nil || token == "" {
		return zcodeUsageAccount{}, err
	}
	account.generation = zcodeFingerprint(token)
	raw, err := a.store.secret(ctx, "oauth:"+family+":user_info")
	if err != nil {
		return zcodeUsageAccount{}, err
	}
	var profile struct {
		ID     string
		UserID string `json:"user_id"`
		Email  string
	}
	if json.Unmarshal([]byte(raw), &profile) == nil {
		if profile.ID == "" {
			profile.ID = profile.UserID
		}
		u := provider.UsageIdentity("zcode:"+family, profile.ID, profile.Email, "")
		account.key, account.label = u.AccountKey, u.Account
	}
	return account, nil
}

func (p *Provider) zcodeUsage(ctx context.Context, r provider.UsageRequest) (provider.Usage, error) {
	// ZCode Desktop can change its account without notifying this process.
	// Even a warm entry requires a credential-store lookup to establish its
	// owner, which a passive session indicator must never perform.
	if r.CachedOnly {
		return provider.Usage{}, ctx.Err()
	}
	a := p.zcodeLogin
	account, err := a.usageAccount(ctx)
	if err != nil {
		var issue *provider.UsageError
		if errors.As(err, &issue) {
			return provider.Usage{Issue: issue.Reason}, nil
		}
		return provider.Usage{Issue: provider.UsageFailed}, nil
	}
	// Check the login even on cache hits, before returning any old meters.
	p.mu.Lock()
	if p.zcodeUsageAccount != account {
		if p.zcodeUsageAccount.family != "" {
			p.usageCache.Invalidate()
		}
		p.zcodeUsageAccount = account
	}
	p.mu.Unlock()
	if account.family == "" {
		return provider.Usage{}, nil
	}
	return p.usageCache.Read(ctx, r, func(ctx context.Context, identify bool) (provider.Usage, error) {
		u := provider.Usage{AccountKey: account.key, Account: account.label, ModelProvider: "account:" + account.family + "-" + zcodePlanIndividual}
		if identify {
			return u, nil
		}
		auth, err := a.requestAuth(ctx, zcodeRuntimeHeadersAsk{
			AccountAccess: &struct{ AccountType, Mode string }{account.family, zcodePlanIndividual},
		})
		if err != nil {
			var failure *zcodeTokenError
			if errors.As(err, &failure) {
				switch failure.code {
				case "project_token_http_429":
					return u, &provider.UsageError{Reason: provider.UsageLimited}
				case "project_token_http_403", "project_token_http_401", "project_token_login_expired", "project_token_disabled":
					return u, &provider.UsageError{Reason: provider.UsageDenied}
				}
			}
			return u, provider.ErrUnavailable
		}
		snapshot, err := a.token.usageQuota(ctx, account.family, auth.APIKey, u)
		if ctx.Err() != nil {
			return u, ctx.Err()
		}
		if current, e := a.usageAccount(ctx); e != nil || current != account {
			p.usageCache.Invalidate()
			return provider.Usage{}, provider.ErrUnavailable
		}
		return snapshot, err
	})
}

func (t *zcodeTokenSource) usageQuota(ctx context.Context, family, key string, u provider.Usage) (provider.Usage, error) {
	ctx, cancel := context.WithTimeout(ctx, zcodeTokenRequestLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.origin(family)+zcodeQuotaPath, nil)
	if err != nil || key == "" {
		return u, provider.ErrUnavailable
	}
	req.Header.Set("Authorization", key)
	res, err := t.client.Do(req)
	if err != nil {
		return u, provider.ErrUnavailable
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return u, &provider.UsageError{Reason: provider.UsageDenied}
	case http.StatusTooManyRequests:
		return u, provider.UsageFailure("429 Retry-After: " + res.Header.Get("Retry-After"))
	case http.StatusOK:
	default:
		return u, provider.ErrUnavailable
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, zcodeTokenResponseMax+1))
	if err != nil || len(body) > zcodeTokenResponseMax {
		return u, provider.ErrUnavailable
	}
	return zcodeUsageSnapshot(body, u)
}

func zcodeUsageSnapshot(body []byte, u provider.Usage) (provider.Usage, error) {
	var result struct {
		Code    any
		Success *bool
		Data    struct {
			Level  string
			Limits []struct {
				Type          string
				Unit, Number  int
				Percentage    *float64
				NextResetTime int64
			}
		}
	}
	if json.Unmarshal(body, &result) != nil {
		return u, provider.ErrUnavailable
	}
	if result.Success != nil && !*result.Success || result.Code != nil && !zcodeSuccess(result.Code) {
		return u, provider.UsageFailure(string(body))
	}
	// Unit 3 counts hours, 6 weeks and 5 calendar months. The number
	// field is a duration, never a denominator for the remaining quota.
	var slots [3]*provider.UsageWindow
	for _, l := range result.Data.Limits {
		if l.Percentage == nil || *l.Percentage < 0 || *l.Percentage > 100 {
			continue
		}
		w := provider.UsageWindow{UsedPercent: *l.Percentage}
		if l.NextResetTime > 0 {
			w.ResetsAt = time.UnixMilli(l.NextResetTime).Unix()
		}
		switch l.Type {
		case "TOKENS_LIMIT", "CREDIT_LIMIT":
			switch {
			case l.Unit == 3 && l.Number == 5:
				w.Minutes = 300
				slots[0] = &w
			case l.Unit == 6 && l.Number == 1:
				w.Minutes = 10080
				slots[1] = &w
			}
		case "TIME_LIMIT":
			if l.Unit == 5 && l.Number == 1 {
				w.Name, w.Monthly = "MCP", true
				slots[2] = &w
			}
		}
	}
	for _, w := range slots {
		if w != nil {
			u.Windows = append(u.Windows, *w)
		}
	}
	if len(u.Windows) == 0 {
		return u, &provider.UsageError{Reason: provider.UsageUnsupported}
	}
	u.Plan = strings.TrimSpace(result.Data.Level)
	switch strings.ToLower(u.Plan) {
	case "pro":
		u.Plan = "Pro"
	case "lite":
		u.Plan = "Lite"
	case "max":
		u.Plan = "Max"
	}
	u.ObservedAt = time.Now().UnixMilli()
	return u, nil
}
