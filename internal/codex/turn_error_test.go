package codex

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

func TestQuotaWriteRejection(t *testing.T) {
	for _, code := range []string{provider.UsageLimitExceeded, provider.RateLimitExceeded, provider.Unauthorized, provider.SessionBudgetExceeded, provider.ServerOverloaded, "other"} {
		rejected := &rpc.Error{Code: -32000, Message: "PRIVATE", Data: rawJSON(map[string]string{"codexErrorInfo": code})}
		err := serverWriteError("turn/start", rejected)
		var failure *provider.Failure
		if code != "other" {
			if !errors.As(err, &failure) || failure.Code != code || bytes.Contains([]byte(err.Error()), []byte("PRIVATE")) {
				t.Fatal("quota rejection was not sanitized")
			}
		} else if err != rejected {
			t.Fatal("changed an unrelated error", code)
		}
	}
	rejection := &rpc.Error{Message: "Quota exceeded. Check your plan and billing details.", Data: rawJSON(map[string]string{"codexErrorInfo": "usageLimitExceeded"})}
	var failure *provider.Failure
	if !errors.As(serverWriteError("turn/steer", rejection), &failure) || failure.Code != provider.BillingIssue {
		t.Fatal("billing refusal offered a quota reset")
	}
	if serverWriteError("thread/resume", rejection) != rejection {
		t.Fatal("changed unrelated RPC")
	}
}

func TestTurnFailureHistoryAndLiveParity(t *testing.T) {
	for _, tc := range []struct{ code, message, want string }{
		{"unauthorized", "Incorrect API key provided: PRIVATE_FIXTURE", "invalid_api_key"},
		{"usageLimitExceeded", "PRIVATE_FIXTURE", provider.UsageLimitExceeded},
		{"usageLimitExceeded", "Quota exceeded. Check your plan and billing details.", provider.BillingIssue},
		{"usageLimitExceeded", "Your workspace is out of credits. Add credits to continue.", provider.InsufficientBalance},
		{"usageLimitExceeded", "You hit your spend cap set in your workspace. Increase your spend cap to continue.", provider.SpendLimitExceeded},
		{"usageLimitExceeded", "To use Codex with your ChatGPT plan, upgrade to Plus: https://chatgpt.com/explore/plus.", provider.PlanUnavailable},
		{"projectSpendLimitExceeded", "PRIVATE_FIXTURE", provider.SpendLimitExceeded},
		{"sessionBudgetExceeded", "PRIVATE_FIXTURE", provider.SessionBudgetExceeded},
		{"serverOverloaded", "PRIVATE_FIXTURE", provider.ServerOverloaded},
		{"rateLimitExceeded", "PRIVATE_FIXTURE", "rateLimitExceeded"},
		{"other", "HTTP 429 PRIVATE_FIXTURE", ""},
		{"misalignmentPolicyViolation", "PRIVATE_FIXTURE", "safetyPolicyBlocked"},
		{"cyberPolicy", "PRIVATE_FIXTURE", "safetyPolicyBlocked"},
		{"other", "This request was blocked by our safety systems. Reason: PRIVATE_FIXTURE", "safetyPolicyBlocked"},
		{"policyCapacityUnavailable", "PRIVATE_FIXTURE", ""},
	} {
		t.Run(tc.code, func(t *testing.T) {
			checkTurnFailure(t, map[string]any{"message": tc.message, "codexErrorInfo": tc.code}, tc.want)
		})
	}
}
func checkTurnFailure(t *testing.T, native map[string]any, want string) {
	t.Helper()
	turn := map[string]any{"id": "t", "status": "failed", "error": native, "items": []any{}}
	state := map[string]any{"turnHistory": map[string]any{"kind": "canonical", "history": map[string]any{
		"isComplete": true, "entitiesByKey": map[string]any{"t": map[string]any{"turnId": "t", "status": "failed", "error": native}},
		"islands": []any{map[string]any{"entries": []any{map[string]any{"value": "t"}}}},
	}}}
	turns, _, err := stateTurns(state)
	if err != nil || len(turns) != 1 {
		t.Fatal("missing IPC turn", err)
	}
	for _, raw := range []map[string]any{turn, turns[0]} {
		source := normalizeTurn(rawJSON(raw))
		if source.FailureCode != want || bytes.Contains(rawJSON(source), []byte("PRIVATE_FIXTURE")) {
			t.Fatal("incorrect normalized failure")
		}
		source.Items = []provider.Item{{ID: "u", Role: "user", Text: "fixture"}}
		var assembled provider.TranscriptBuffer
		ctx := provider.WithTranscriptObserver(context.Background(), assembled.Add)
		if err := provider.EmitTranscriptTurn(ctx, provider.Transcript{}, source); err != nil || assembled.Turns[0].FailureCode != source.FailureCode {
			t.Fatal("history fragments lost the cause", err)
		}
	}

	p := &Provider{}
	epoch, cursor := p.stream().log.Position()
	for _, retry := range []bool{true, false} {
		p.observeStream(rpc.Message{Method: "error", Params: rawJSON(map[string]any{"threadId": "s", "turnId": "t", "error": native, "willRetry": retry})})
	}
	p.observeStream(rpc.Message{Method: "turn/completed", Params: rawJSON(map[string]any{"threadId": "s", "turn": turn})})
	batch, err := p.stream().log.Probe(context.Background(), "s", epoch, cursor)
	if err != nil || len(batch.Events) != 2 || bytes.Contains(rawJSON(batch), []byte("PRIVATE_FIXTURE")) {
		t.Fatal("unexpected failure events", err)
	}
	for _, event := range batch.Events {
		if event.Status != "failed" || event.FailureCode != want || event.TurnID != "t" {
			t.Fatal("missing terminal failure")
		}
	}
}
