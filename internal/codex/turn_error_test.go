package codex

import (
	"bytes"
	"context"
	"testing"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

func TestTurnFailureHistoryAndLiveParity(t *testing.T) {
	native := map[string]any{"message": "Incorrect API key provided: PRIVATE_FIXTURE", "codexErrorInfo": "unauthorized"}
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
		if source.FailureCode != "invalid_api_key" || bytes.Contains(rawJSON(source), []byte("PRIVATE_FIXTURE")) {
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
		if event.Status != "failed" || event.FailureCode != "invalid_api_key" || event.TurnID != "t" {
			t.Fatal("missing terminal failure")
		}
	}
}
