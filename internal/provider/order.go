package provider

import (
	"cmp"
	"slices"
)

var defaultOrder = []string{
	"codex-app", "claude-code", "antigravity", "cursor",
	"opencode", "gemini", "pi", "muse-code",
	"deepseek-harness", "grok-build", "zcode", "kiro",
}

// CompareDefaultOrder puts built-in Agents first. Custom Agents compare equal
// so each caller can retain its existing tie-breaker.
func CompareDefaultOrder(a, b string) int {
	rank := func(id string) int {
		if i := slices.Index(defaultOrder, id); i >= 0 {
			return i
		}
		return len(defaultOrder)
	}
	return cmp.Compare(rank(a), rank(b))
}
