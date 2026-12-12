package persistence

import (
	"context"
	"strings"
	"unicode/utf8"
)

type PromptHit struct {
	Session
	Landmark
}

// Sessions are the visible, filtered catalogue in display order.
type PromptSearcher interface {
	SearchPrompts(context.Context, []Session, string, int) ([]PromptHit, error)
}

func PromptText(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// Keep the match in view even when the prompt starts with a long paste.
func PromptExcerpt(text, query string) string {
	text = PromptText(text)
	lower := strings.ToLower(text)
	i := strings.Index(lower, query)
	if i < 0 {
		return ""
	}
	n := utf8.RuneCountInString(lower[:i])
	start := max(0, n-12)
	end := start + 88
	var b strings.Builder
	if start > 0 {
		b.WriteRune('…')
	}
	for _, r := range text {
		if end == 0 {
			b.WriteRune('…')
			break
		}
		if start <= 0 {
			b.WriteRune(r)
		}
		start--
		end--
	}
	return b.String()
}
