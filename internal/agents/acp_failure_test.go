package agents

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/monkeyWie/reignhub/internal/provider"
)

func TestACPFailureCategories(t *testing.T) {
	quotaDetails := map[string]any{"details": []any{
		map[string]any{"@type": "type.googleapis.com/google.rpc.RetryInfo", "reason": "RATE_LIMIT_EXCEEDED"},
		map[string]any{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "domain": "cloudcode-pa.googleapis.com", "reason": "QUOTA_EXHAUSTED"},
	}}
	rejected := func(window string) any {
		return map[string]any{"status": "rejected", "rateLimitType": window}
	}
	for _, tc := range []struct {
		id            string
		code          int
		data          map[string]any
		message, want string
	}{
		{"claude-code", -32603, map[string]any{"errorKind": "rate_limit", "rateLimit": rejected("seven_day_opus")}, "", provider.UsageLimitExceeded},
		{"claude-code", -32603, map[string]any{"errorKind": "rate_limit"}, "", provider.RateLimitExceeded},
		{"claude-code", -32603, map[string]any{"errorKind": "rate_limit", "rateLimit": map[string]any{"status": "allowed_warning", "rateLimitType": "five_hour"}}, "", provider.RateLimitExceeded},
		{"claude-code", -32003, map[string]any{"errorKind": "rate_limit", "rateLimit": map[string]any{"status": "rejected", "errorCode": "credits_required"}}, "", provider.InsufficientBalance},
		{"claude-code", -32603, map[string]any{"errorKind": "rate_limit", "rateLimit": map[string]any{"status": "rejected", "rateLimitType": "overage", "overageDisabledReason": "out_of_credits"}}, "", provider.InsufficientBalance},
		{"claude-code", -32603, map[string]any{"errorKind": "billing_error"}, "", provider.BillingIssue},
		{"claude-code", -32603, map[string]any{"errorKind": "account_on_hold"}, "", provider.AccountRestricted},
		{"claude-code", -32000, map[string]any{"reason": "claude_subscription_not_supported"}, "", provider.PlanUnavailable},
		{"claude-code", -32603, map[string]any{"errorKind": "authentication_failed"}, "", provider.Unauthorized},
		{"antigravity", -32603, map[string]any{"reason": "QUOTA_EXHAUSTED"}, "", provider.UsageLimitExceeded},
		{"antigravity", -32603, quotaDetails, "", provider.UsageLimitExceeded},
		{"gemini", 429, map[string]any{"error": quotaDetails}, "", provider.UsageLimitExceeded},
		{"gemini", 429, map[string]any{"details": []any{map[string]any{"reason": "QUOTA_EXHAUSTED"}}}, "", provider.RateLimitExceeded},
		{"antigravity", -32603, nil, "You've reached your quota limit.", provider.UsageLimitExceeded},
		{"antigravity", -32603, nil, "Your organization's prepaid balance is insufficient. Contact your administrator to add funds.", provider.InsufficientBalance},
		{"gemini", 429, map[string]any{"reason": "RATE_LIMIT_EXCEEDED"}, "", provider.RateLimitExceeded},
		{"gemini", 429, map[string]any{"reason": "MODEL_CAPACITY_EXHAUSTED"}, "", provider.ServerOverloaded},
		{"gemini", 429, map[string]any{"reason": "INSUFFICIENT_G1_CREDITS_BALANCE"}, "", provider.InsufficientBalance},
		{"gemini", 429, nil, "Rate limit exceeded. Try again later.", provider.RateLimitExceeded},
		{"other", -32003, nil, "", provider.BillingIssue},
		{"other", -32003, map[string]any{"resetsAt": "not-a-date"}, "", provider.BillingIssue},
		{"other", -32003, map[string]any{"resetsAt": time.Now().Add(-time.Hour).Format(time.RFC3339)}, "", provider.BillingIssue},
		{"other", -32003, map[string]any{"resetsAt": time.Now().Add(time.Hour).Format(time.RFC3339)}, "", provider.UsageLimitExceeded},
		{"other", -32000, nil, "", provider.Unauthorized},
		{"other", -32004, nil, "", provider.ServerOverloaded},
		{"other", -32603, map[string]any{"errorKind": "rate_limit", "rateLimit": rejected("five_hour")}, "", ""},
		{"other", -32603, nil, "You have exhausted your quota on this model.", ""},
		{"gemini", -32603, nil, "RESOURCE_EXHAUSTED", ""},
		{"antigravity", -32603, nil, "tool output: You've reached your quota limit.", ""},
	} {
		r := &acpRuntime{host: &Provider{id: tc.id, def: Catalog(nil)[tc.id]}}
		if tc.message == "" {
			tc.message = "PRIVATE_FIXTURE"
		}
		err := r.mapRequestError(&acp.RequestError{Code: tc.code, Message: tc.message, Data: tc.data}, provider.Usage{})
		var failure *turnFailure
		if tc.want == "" {
			if err == nil || strings.Contains(err.Error(), tc.message) {
				t.Errorf("unknown ACP rejection exposed native message or was lost for %s", tc.id)
			}
			if errors.As(err, &failure) {
				t.Errorf("%s %d misclassified as %s", tc.id, tc.code, failure.code)
			}
			continue
		}
		if !errors.As(err, &failure) || failure.code != tc.want || failure.Error() == "" || strings.Contains(failure.Error(), "PRIVATE_FIXTURE") {
			t.Errorf("%s %d = %v, want safe %s", tc.id, tc.code, err, tc.want)
		}
	}
}

func TestACPFailurePreservesCancellationAndSessionLookup(t *testing.T) {
	r := &acpRuntime{host: &Provider{id: "other"}}
	if err := r.mapRequestError(acp.NewRequestCancelled(nil), provider.Usage{}); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled prompt reported as a failed turn")
	}
	for _, code := range []int{-32002, -32603} {
		err := r.mapRequestError(&acp.RequestError{Code: code, Message: "PRIVATE_FIXTURE", Data: map[string]any{"sessionId": "PRIVATE_ID", "details": "PRIVATE_DETAILS"}}, provider.Usage{})
		if err == nil || strings.Contains(err.Error(), "PRIVATE") || (code == -32002 && !strings.Contains(err.Error(), "会话")) {
			t.Fatal("lost recovery information or leaked request details")
		}
	}
}

func TestACPClaudeQuotaRejectBeforeUsageUpdate(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	p := &Provider{id: "claude-code"}
	r := &acpRuntime{host: p, native: "fixture"}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	r.conn = acp.NewClientSideConnection(r, a, a)
	_, err := r.HandleExtensionMethod(ctx, "_auth/status_update", []byte(`{"authStatus":{"kind":"account","label":"Claude Max","account":{"email":"fixture@example.com"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	reset := time.Now().Unix() + 3600
	data := map[string]any{"errorKind": "rate_limit", "rateLimit": map[string]any{"rateLimitType": "five_hour", "status": "rejected", "resetsAt": reset}}
	go func() {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		if json.NewDecoder(b).Decode(&req) == nil && req.Method == "session/prompt" {
			_ = json.NewEncoder(b).Encode(map[string]any{"id": req.ID, "jsonrpc": "2.0", "error": map[string]any{"code": -32603, "message": "PRIVATE_FIXTURE", "data": data}})
		}
	}()
	err = r.Prompt(ctx, "fixture", nil, nil, "")
	var failure *turnFailure
	if !errors.As(err, &failure) || failure.code != provider.UsageLimitExceeded || strings.Contains(err.Error(), "PRIVATE_FIXTURE") {
		t.Fatalf("unexpected failure: %v", err)
	}
	u, err := p.Usage(ctx, provider.UsageRequest{ForSend: true})
	if q := u.Quota("sonnet"); err != nil || !q.Exhausted || !q.Known || q.ResetsAt != reset {
		t.Fatalf("rejection missing from usage: %+v, %v", q, err)
	}
	_, _ = r.HandleExtensionMethod(ctx, "_auth/status_update", []byte(`{"authStatus":{"kind":"none"}}`))
	r.mapRequestError(acp.NewInternalError(data), u)
	u, _ = p.Usage(ctx, provider.UsageRequest{})
	if len(u.Windows) != 0 {
		t.Fatal("late rejection charged to another account")
	}
}
