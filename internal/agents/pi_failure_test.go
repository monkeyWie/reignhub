package agents

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/monkeyWie/reignhub/internal/provider"
)

func TestPiFailureHistoryAndLive(t *testing.T) {
	for _, tc := range []struct{ vendor, message, want string }{
		{"zai", `429: {"code":"1309","message":"PRIVATE"}`, provider.PlanExpired},
		{"zai-coding-cn", `429: {"error":{"code":1113}}`, provider.InsufficientBalance},
		{"zai", `429: {"code":1308}`, provider.UsageLimitExceeded},
		{"other", `429: {"code":1308}`, ""},
		{"opencode-go", `429: {"type":"GoUsageLimitError"}`, provider.UsageLimitExceeded},
		{"google", `{"error":{"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"RATE_LIMIT_EXCEEDED"}]}}`, provider.RateLimitExceeded},
		{"google-vertex", `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED"}}`, ""},
		{"anthropic", `400 {"type":"error","error":{"type":"billing_error"}}`, provider.BillingIssue},
		{"anthropic", `429 {"error":{"type":"rate_limit_error"}}`, provider.RateLimitExceeded},
		{"anthropic", `401 {"error":{"type":"authentication_error"}}`, provider.Unauthorized},
		{"openai", `OpenAI API error (429): {"code":"insufficient_quota"}`, provider.BillingIssue},
		{"openai", "subscription_sharing_usage_limit_exceeded: PRIVATE\nCheck your ChatGPT usage", provider.UsageLimitExceeded},
		{"openai", "Error Code rate_limit_exceeded: PRIVATE", provider.RateLimitExceeded},
		{"openai", "No API key found for openai.\n\nUse /login", provider.Unauthorized},
		{"openai-codex", "You have hit your ChatGPT usage limit.", ""},
		{"openai", `429: {"message":"usage_limit_reached","token":"PRIVATE"}`, ""},
		{"unknown", "HTTP 429 PRIVATE", ""},
	} {
		event := map[string]any{"role": "assistant", "stopReason": "error", "provider": tc.vendor, "errorMessage": tc.message, "content": []any{}}
		message, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		var m piStoredMessage
		if err := json.Unmarshal(message, &m); err != nil {
			t.Fatal(err)
		}
		history := piHistory([]piStoredMessage{{Role: "user"}, m})
		if len(history) != 1 || history[0].Status != "failed" || history[0].FailureCode != tc.want || len(history[0].Items) != 1 {
			t.Errorf("history %s: %+v, want %q", tc.message, history, tc.want)
		}
		wire := `{"type":"message_end","message":` + string(message) + "}\n" + `{"type":"agent_settled"}`
		r := &piRuntime{host: &Provider{}, process: &process{out: io.NopCloser(strings.NewReader(wire))}, done: make(chan struct{}), settled: make(chan struct{}, 1)}
		r.read()
		var failure *turnFailure
		if len(r.settled) != 1 || r.failure == nil || strings.Contains(r.failure.Error(), "PRIVATE") || errors.As(r.failure, &failure) != (tc.want != "") || failure != nil && failure.code != tc.want {
			t.Errorf("live %s: %v, want %q", tc.message, r.failure, tc.want)
		}
	}
}

func TestPiSettledAfterRetry(t *testing.T) {
	const failed = `{"role":"assistant","stopReason":"error","errorMessage":"Error Code rate_limit_exceeded: PRIVATE"}`
	const success = `{"role":"assistant","stopReason":"stop","content":"usage_limit_reached: example"}`
	const first = `{"type":"message_end","message":` + failed + `}
{"type":"agent_end","willRetry":true}
`
	const second = `{"type":"message_end","message":` + success + `}
{"type":"agent_end","willRetry":false}
{"type":"agent_settled","aborted":false}
`
	r := &piRuntime{host: &Provider{}, settled: make(chan struct{}, 1)}
	for i, wire := range []string{first, second} {
		r.done = make(chan struct{})
		r.process = &process{out: io.NopCloser(strings.NewReader(wire))}
		r.read()
		if len(r.settled) != i || (r.failure == nil) != (i == 1) {
			t.Fatalf("attempt %d settled incorrectly: %v", i, r.failure)
		}
	}
	var messages []piStoredMessage
	if err := json.Unmarshal([]byte(`[{"role":"user"},`+failed+`,`+success+`]`), &messages); err != nil {
		t.Fatal(err)
	}
	turns := piHistory(messages)
	if len(turns) != 1 || turns[0].Status != "completed" || turns[0].FailureCode != "" || len(turns[0].Items) != 2 {
		t.Fatalf("recovered turn retained a failure: %+v", turns)
	}
}
