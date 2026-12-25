package agents

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
)

const zcodeQuotaFixture = `{"code":200,"success":true,"data":{"level":"pro","limits":[
	{"type":"TIME_LIMIT","unit":5,"number":1,"percentage":1,"nextResetTime":1900000000000},
	{"type":"TOKENS_LIMIT","unit":6,"number":1,"percentage":37.5,"nextResetTime":1890000000000},
	{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":0},
	{"type":"CREDIT_LIMIT","unit":3,"number":5},
	{"type":"TOKENS_LIMIT","unit":6,"number":1,"percentage":-1},
	{"type":"UNRECOGNIZED","unit":3,"number":5,"percentage":60}
]}}`

func TestZCodeUsage(t *testing.T) {
	login := map[string]string{
		zcodeActiveProviderKey:   "zai",
		"oauth:zai:access_token": "fixture-grant",
		"oauth:zai:user_info":    `{"user_id":"private-id","email":"tester@example.org"}`,
	}
	auth, api, dir := zcodeDesktopFixture(t, login, zcodePlanIndividual)
	var queries atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/monitor/usage/quota/limit" {
			api.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodGet || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "pat-0" {
			t.Error("unexpected quota request")
		}
		queries.Add(1)
		_, _ = io.WriteString(w, zcodeQuotaFixture)
	}))
	defer server.Close()
	auth.token.origin = func(family string) string {
		if family != "zai" {
			t.Error("wrong family")
		}
		return server.URL
	}
	p := &Provider{zcodeLogin: auth}
	if u, err := p.Usage(t.Context(), provider.UsageRequest{CachedOnly: true}); err != nil || u.AccountKey != "" || queries.Load() != 0 || len(api.sent()) != 0 {
		t.Fatal("cached-only lookup authenticated or fetched quota")
	}
	if !(&zcodeRuntime{host: p}).Capabilities().Usage {
		t.Fatal("usage missing")
	}
	ctx := t.Context()
	identity, err := p.Usage(ctx, provider.UsageRequest{Identify: true})
	if err != nil || !identity.NeedsRead || identity.AccountKey == "" || identity.Account != "t•••@example.org" || len(api.sent()) != 0 || queries.Load() != 0 {
		t.Fatal("identity lookup", err)
	}
	u, err := p.Usage(ctx, provider.UsageRequest{})
	if err != nil || u.AccountKey != identity.AccountKey || u.Plan != "Pro" || len(u.Windows) != 3 || u.ObservedAt == 0 {
		t.Fatal("quota lookup", err, u.Issue)
	}
	w := u.Windows
	if w[0].Minutes != 300 || w[0].UsedPercent != 0 || w[0].ResetsAt != 0 || w[1].Minutes != 10080 || w[1].UsedPercent != 37.5 || w[1].ResetsAt != 1890000000 || !w[2].Monthly || w[2].Name != "MCP" || w[2].UsedPercent != 1 {
		t.Fatal("invalid windows")
	}
	raw, _ := json.Marshal(u)
	for _, secret := range []string{"pat-0", "fixture-grant", "tester", "private-id"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("private data in snapshot")
		}
	}
	cached, err := p.Usage(ctx, provider.UsageRequest{Manual: true})
	if err != nil || !cached.Cooldown || queries.Load() != 1 {
		t.Fatal("repeated read", err)
	}
	login["oauth:zai:access_token"] = "new-grant"
	login["oauth:zai:user_info"] = `{"user_id":"other","email":"other@example.org"}`
	zcodeWriteStore(t, dir, login)
	if u, err := p.Usage(ctx, provider.UsageRequest{CachedOnly: true}); err != nil || u.AccountKey != "" || len(u.Windows) != 0 || queries.Load() != 1 {
		t.Fatal("unverified account reused during cached-only lookup")
	}
	newAccount, err := p.Usage(ctx, provider.UsageRequest{Identify: true})
	if err != nil || newAccount.AccountKey == u.AccountKey || len(newAccount.Windows) != 0 || !newAccount.NeedsRead {
		t.Fatal("old usage survived login change")
	}
	zcodeWriteStore(t, dir, nil)
	empty, err := p.Usage(ctx, provider.UsageRequest{})
	if err != nil || empty.AccountKey != "" || len(empty.Windows) != 0 || queries.Load() != 1 {
		t.Fatal("logged-out read")
	}
}

func TestZCodeUsageFailures(t *testing.T) {
	for _, tc := range []struct {
		status int
		issue  string
	}{
		{401, provider.UsageDenied}, {403, provider.UsageDenied}, {429, provider.UsageLimited}, {500, provider.UsageFailed},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "120")
			http.Error(w, "private detail", tc.status)
		}))
		token := newZCodeTokenSource(nil)
		token.origin = func(string) string { return server.URL }
		var cache provider.UsageCache
		u, err := cache.Read(t.Context(), provider.UsageRequest{}, func(ctx context.Context, _ bool) (provider.Usage, error) {
			return token.usageQuota(ctx, "bigmodel", "test", provider.Usage{})
		})
		server.Close()
		if err != nil || u.Issue != tc.issue {
			t.Fatalf("HTTP %d got %q", tc.status, u.Issue)
		}
		if tc.status == 429 && time.Until(time.UnixMilli(u.RetryAt)) < time.Minute {
			t.Fatal("lost Retry-After")
		}
	}
	for _, raw := range []string{`{"code":200,"data":{"limits":[{"type":"TOKENS_LIMIT","unit":6,"number":1}]}}`, `{"code":0,"data":{"limits":[]}}`} {
		_, err := zcodeUsageSnapshot([]byte(raw), provider.Usage{})
		var e *provider.UsageError
		if !errors.As(err, &e) || e.Reason != provider.UsageUnsupported {
			t.Fatal("missing data treated as unused")
		}
	}
}
