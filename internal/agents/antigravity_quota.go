package agents

import (
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
)

// AGY can report a successful end_turn and deliver its limit notice in
// several ACP text chunks. Only inspect the final assistant notice. Usage
// owns the reset time, never the countdown on an old message.
func agyQuotaTail(t *provider.Turn) string {
	if len(t.Items) == 0 {
		return ""
	}
	last := &t.Items[len(t.Items)-1]
	if last.Role != "assistant" || last.Type != "agentMessage" {
		return ""
	}
	text := strings.TrimRight(last.Text, " \t\r\n")
	start := strings.LastIndex(text, "⚠")
	if start < 0 || len(text)-start > 256 || start > 0 && text[start-1] != '\n' {
		return ""
	}
	// The countdown can start on its own line. Match the whole vendor
	// message so ordinary discussion of limits remains part of the reply.
	body := strings.TrimPrefix(text[start+len("⚠"):], "\ufe0f")
	message, countdown, ok := strings.Cut(strings.Join(strings.Fields(body), " "), " Resets in ")
	if !ok || !strings.HasSuffix(countdown, ".") {
		return ""
	}
	var window time.Duration
	switch message {
	case "5-hour third-party usage limit reached. Switch to Gemini models or wait for your limit to reset.":
		window = 5 * time.Hour
	case "Third-party quota reached. Please switch to Gemini models or upgrade your subscription to increase your limits.":
		window = 7 * 24 * time.Hour
	default:
		return ""
	}
	if d, err := time.ParseDuration(strings.TrimSuffix(countdown, ".")); err != nil || d < 0 || d > window {
		return ""
	}
	last.Text, last.Status = strings.TrimRight(text[:start], "\r\n"), "failed"
	t.Status, t.FailureCode, t.QuotaGroup = "failed", provider.UsageLimitExceeded, provider.QuotaGroupThirdParty
	return t.QuotaGroup
}

func agyQuotaHistory(turns []provider.Turn) {
	for i := range turns {
		if turns[i].Status == "completed" {
			agyQuotaTail(&turns[i])
		}
	}
}
