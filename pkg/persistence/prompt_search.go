package persistence

import (
	"context"
	"strings"
	"unicode/utf8"
)

type PromptHit struct {
	Session
	Landmark
	Matches int
}

// PromptIndexer is a controller-local projection. IDs are the same row identities
// used for navigation within a loaded conversation.
type PromptIndexer interface {
	IndexPrompts(context.Context, Session, []string) error
}

// Grouped searches count sessions toward the limit. A detail read is scoped
// to the selected session and returns its messages in transcript order, newest first.
type PromptQuery struct {
	Sessions []Session
	Text     string
	Limit    int
	Group    bool
}

type PromptSearcher interface {
	SearchPrompts(context.Context, PromptQuery) ([]PromptHit, error)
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
