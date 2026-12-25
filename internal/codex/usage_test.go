package codex

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/monkeyWie/reignhub/internal/events"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

func TestUsageReadsAccountBucketsWithoutCredentials(t *testing.T) {
	var quotaReads atomic.Int32
	p := &Provider{broker: events.New()}
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		switch m.Method {
		case "account/read":
			return json.RawMessage(`{"account":{"type":"chatgpt","email":"somebody@example.com","planType":"pro"}}`), nil
		case "account/rateLimits/read":
			quotaReads.Add(1)
			return json.RawMessage(`{"accountId":"private-id","rateLimits":{"primary":{"usedPercent":100}},"rateLimitsByLimitId":{"codex":{"primary":{"windowDurationMins":300,"usedPercent":0},"secondary":{"windowDurationMins":10080,"usedPercent":72,"resetsAt":1900000000}}}}`), nil
		default:
			t.Error("unexpected RPC", m.Method)
			return nil, nil
		}
	})
	identity, err := p.Usage(t.Context(), provider.UsageRequest{Identify: true})
	if err != nil || !identity.NeedsRead || identity.AccountKey == "" || quotaReads.Load() != 0 {
		t.Fatal("read limits during identification", err)
	}
	first, err := p.Usage(t.Context(), provider.UsageRequest{})
	if err != nil || first.Plan != "Pro" || len(first.Windows) != 2 || first.Windows[0].Minutes != 300 || first.Windows[1].UsedPercent != 72 || first.AccountKey != identity.AccountKey {
		t.Fatal("incomplete usage", err)
	}
	raw, _ := json.Marshal(first)
	if strings.Contains(string(raw), "somebody") || strings.Contains(string(raw), "private-id") {
		t.Fatal("identity leaked")
	}

	p.observeLimits(json.RawMessage(`{"rateLimits":{"secondary":{"usedPercent":88}}}`))
	next, err := p.Usage(t.Context(), provider.UsageRequest{Manual: true})
	if err != nil || !next.Cooldown || len(next.Windows) != 2 || next.Windows[0].UsedPercent != 0 || next.Windows[1].UsedPercent != 88 || next.Windows[1].Minutes != 10080 || next.Windows[1].ResetsAt != 1900000000 || first.Windows[1].UsedPercent != 72 || quotaReads.Load() != 1 {
		t.Fatal("incomplete push or mutated old observation", err)
	}
	p.observe(rpc.Message{Method: "account/updated"}, nil)
	_, err = p.Usage(t.Context(), provider.UsageRequest{})
	if err != nil || quotaReads.Load() != 2 {
		t.Fatal("account invalidation", err)
	}
}

func TestQuotaWireScope(t *testing.T) {
	var limits usageLimits
	if err := json.Unmarshal([]byte(`{"rateLimitsByLimitId":{
		"codex":{"limitName":"Shared plan","primary":{"usedPercent":30}},
		"gpt-5.3-codex-spark":{"limitName":"Spark","primary":{"usedPercent":100}},
		"private-bucket":{"limitName":"Research","primary":{"usedPercent":100}}
	}}`), &limits); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(limits.snapshot(usageAccount{}))
	var u provider.Usage
	if err := json.Unmarshal(raw, &u); err != nil || strings.Contains(string(raw), "private-bucket") {
		t.Fatal("usage did not preserve privacy")
	}
	if q := u.Quota("gpt-5.3-codex"); !q.Known || q.Exhausted || !u.Quota("gpt-5.3-codex-spark").Exhausted {
		t.Fatal("additional model bucket applied to the shared plan")
	}
}

func TestUsageAccountSwitch(t *testing.T) {
	p := &Provider{broker: events.New()}
	var reads atomic.Int32
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		if m.Method == "account/read" {
			if reads.Add(1) == 1 {
				return json.RawMessage(`{"account":{"type":"chatgpt","email":"first@example.org","planType":"plus"}}`), nil
			}
			return json.RawMessage(`{"account":{"type":"apiKey"}}`), nil
		}
		return json.RawMessage(`{"rateLimits":{"primary":{"usedPercent":42}}}`), nil
	})
	u, err := p.Usage(t.Context(), provider.UsageRequest{})
	if err == nil || u.Plan != "" || len(u.Windows) != 0 {
		t.Fatal("accepted switched account")
	}
	u, err = p.Usage(t.Context(), provider.UsageRequest{})
	if err != nil || u.AccountKey != "" || u.Plan != "" {
		t.Fatal("signed-out identity leaked")
	}
	a := usageAccount{Email: "member@example.org", PlanType: "team"}
	if a.identity("").AccountKey != "" || a.identity("one").AccountKey == a.identity("two").AccountKey {
		t.Fatal("merged ambiguous workspaces")
	}
}
