package provider

import (
	"strings"
	"testing"
)

func TestPromptSpanRequiresAnExactAnnotatedRoute(t *testing.T) {
	profile := strings.Repeat("1", 32) + "." + strings.Repeat("a", 32)
	for _, route := range []PromptRoute{
		{Device: "local"},
		{Agent: "pi", Device: "Mac \"Mini\""},
		{Agent: "codex-app", Device: "https://host|peer", Profile: profile},
	} {
		for _, plan := range []bool{false, true} {
			label := "#分组 *A*"
			expanded := route.Expand(label, plan)
			prefix := "先 " + expanded + "\n请 "
			text := prefix + expanded
			span := PromptSpan{Start: len(prefix), End: len(text), Label: label}
			if got, ok := span.Route(text); !ok || got != route {
				t.Fatalf("route did not round trip: %v", route)
			}
			if (PromptSpans{span}).PlainText(text) != prefix+label {
				t.Fatal("pasted command changed")
			}
			for _, bad := range []PromptSpans{nil, {span, span}, {{Start: -1, End: 0, Label: label}}, {{Start: span.Start, End: span.End + 1, Label: label}}, {{Start: span.Start, End: span.End - 1, Label: label}}, {{Start: span.Start, End: span.End, Label: "#other"}}} {
				if bad.PlainText(text) != text {
					t.Fatal("invalid annotations concealed user input")
				}
			}
		}
	}
}
