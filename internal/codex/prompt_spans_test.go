package codex

import (
	"slices"
	"strings"
	"testing"

	"github.com/monkeyWie/reignhub/internal/provider"
)

func TestPromptSpansPreserveNativeInput(t *testing.T) {
	label := "#Review"
	prefix := "请检查 "
	expanded := (provider.PromptRoute{Device: "local", Agent: "pi", Profile: strings.Repeat("a", 32) + "." + strings.Repeat("b", 32)}).Expand(label, false)
	prompt := prefix + expanded + " " + expanded
	spans := provider.PromptSpans{{Start: len(prefix), End: len(prefix + expanded), Label: label}}
	ctx := provider.WithPromptSpans(t.Context(), spans)
	raw := []any{map[string]string{"type": "text", "text": prompt}, map[string]string{"type": "text", "text": "upload"}}
	input := submissionInput(ctx, submissionInput(ctx, raw))
	if object(input[0])["text"] != prompt || len(array(object(input[0])["text_elements"])) != 1 || len(array(object(input[1])["text_elements"])) != 0 {
		t.Fatal("changed execution text or duplicated elements")
	}
	for _, kind := range []string{"userMessage", "steeringUserMessage"} {
		item := map[string]any{"type": kind, "content": input, "input": input}
		turn := normalizeTurn(rawJSON(map[string]any{"items": []any{item}}))
		if len(turn.Items) != 1 || !slices.Equal(turn.Items[0].PromptSpans, spans) || turn.Items[0].Text != prompt+"\nupload\n" {
			t.Fatal("native echo lost exact positions")
		}
	}
	for _, in := range [][]any{submissionInput(t.Context(), raw), input} {
		object(in[0])["text"] = prompt + "!"
		if len(array(object(in[0])["text_elements"])) != 0 {
			object(in[0])["text"] = " " + prompt
		}
		turn := normalizeTurn(rawJSON(map[string]any{"items": []any{map[string]any{"type": "userMessage", "content": in}}}))
		if len(turn.Items) != 1 || len(turn.Items[0].PromptSpans) > 0 {
			t.Fatal("unannotated or edited input gained a target")
		}
	}
}
