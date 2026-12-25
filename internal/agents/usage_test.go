package agents

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/monkeyWie/reignhub/internal/provider"
)

func TestZCodeUsageFailureCodes(t *testing.T) {
	for _, code := range []string{"1308", `"1310"`, "1316", "1317", "1318", "1319", "1320", "1321"} {
		var event zcodeEventPayload
		if json.Unmarshal([]byte(`{"error":{"message":"PRIVATE","code":`+code+`}}`), &event) != nil ||
			event.failure() != errZCodeUsageLimit || errZCodeUsageLimit.code != provider.UsageLimitExceeded {
			t.Errorf("missing limit rejection for %s", code)
		}
	}
	for _, unrelated := range []string{"429", "1113", "1302", "1305", "1309", "1311", "1313", "quota_exceeded", "project_token_http_429", "401", "Insufficient balance"} {
		if zcodeKnownError(unrelated) == errZCodeUsageLimit {
			t.Errorf("misclassified %s", unrelated)
		}
	}
}

func TestZCodeBusinessCodePrecedesGenericRateLimit(t *testing.T) {
	for code, want := range map[string]string{
		"1308": provider.UsageLimitExceeded, "1309": provider.PlanExpired, "1314": provider.PlanExpired,
		"1113": provider.InsufficientBalance, "1302": provider.RateLimitExceeded,
		"1305": provider.ServerOverloaded, "1311": provider.ModelNotIncluded, "1313": provider.AccountRestricted,
		"1000": provider.Unauthorized, "1001": provider.Unauthorized, "1005": provider.Unauthorized,
		"1003": provider.AgentLoginExpired, "1315": provider.InvalidAPIKey,
		"credit_balance_exhausted": provider.InsufficientBalance, "organization_spend_limit_exceeded": provider.SpendLimitExceeded,
	} {
		t.Run(code, func(t *testing.T) {
			var event zcodeEventPayload
			err := json.Unmarshal([]byte(`{"error":{"code":"model_rate_limited","message":"PRIVATE","attribution":{"statusCode":429,"providerErrorCode":"`+code+`"}}}`), &event)
			if err != nil {
				t.Fatal(err)
			}
			for _, result := range []error{event.failure(), (&zcodeRuntime{}).v4CommandFailure(zcodeV4Ack{ReasonCode: code, Message: "PRIVATE"})} {
				cause, ok := result.(*turnFailure)
				if !ok || cause.code != want || cause.Error() == "" || strings.Contains(cause.Error(), "PRIVATE") {
					t.Fatalf("unexpected diagnosis for %s", code)
				}
			}
		})
	}
	for _, raw := range []string{
		`{"error":{"code":"model_request_failed","message":"PRIVATE 1309","attribution":{"statusCode":429}}}`,
		`{"error":{"code":"other","message":"PRIVATE","attribution":{"providerErrorCode":"13090"}}}`,
	} {
		var event zcodeEventPayload
		if err := json.Unmarshal([]byte(raw), &event); err != nil || event.failure() != errZCodeTurnFailed {
			t.Fatal("a generic HTTP error or unrecognized text was classified as a known service error")
		}
	}
}

func TestZCodeQuotaRespectsModelProvider(t *testing.T) {
	u, err := zcodeUsageSnapshot([]byte(`{"data":{"limits":[
		{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":100},
		{"type":"TIME_LIMIT","unit":5,"number":1,"percentage":100}
	]}}`), provider.Usage{ModelProvider: "account:zai-individual-coding-plan"})
	if err != nil {
		t.Fatal(err)
	}
	if !u.Quota((zcodeModelRef{u.ModelProvider, "GLM-X"}).id()).Exhausted ||
		u.Quota((zcodeModelRef{"personal", "GLM-X"}).id()).Known || u.Quota("").Known {
		t.Fatal("a different provider was charged to the ZCode plan")
	}
}

func TestClaudeUsageIdentityChange(t *testing.T) {
	p := &Provider{id: "claude-code"}
	r := &acpRuntime{host: p}
	_, err := r.HandleExtensionMethod(t.Context(), "_auth/status_update", []byte(`{"authStatus":{"kind":"account","label":"Claude Max","account":{"email":"test@example.com"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	info := map[string]any{"unifiedWindows": map[string]any{"five_hour": map[string]any{"utilization": 0.25, "resetsAt": time.Now().Add(time.Hour).Unix()}, "seven_day": map[string]any{"utilization": 0.88, "resetsAt": 1}}}
	err = r.SessionUpdate(t.Context(), acp.SessionNotification{Update: acp.SessionUpdate{UsageUpdate: &acp.SessionUsageUpdate{Used: 99, Size: 100, Meta: map[string]any{"_claude/rateLimit": info}}}})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := p.Usage(t.Context(), provider.UsageRequest{})
	if u.Plan != "Max" || len(u.Windows) != 1 || u.Windows[0].UsedPercent != 25 {
		t.Fatal("incorrect usage")
	}
	_, _ = r.HandleExtensionMethod(t.Context(), "_auth/status_update", []byte(`{"authStatus":{"kind":"none"}}`))
	r.observeUsage(u, info)
	u, _ = p.Usage(t.Context(), provider.UsageRequest{})
	if u.AccountKey != "" || len(u.Windows) > 0 {
		t.Fatal("previous account visible")
	}
}
