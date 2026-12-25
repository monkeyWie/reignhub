package provider

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
)

// ScheduledSessionChecker can confirm a provider-specific resting state after
// the scheduler has verified the latest turn, write access and input queue.
// The check must not take ownership of the session or submit input.
type ScheduledSessionChecker interface {
	ScheduledSessionReady(context.Context, Transcript) bool
}

// QuotaStatus is a decision for one model. A missing reset is never a
// prediction about when the provider will accept another request.
type QuotaStatus struct {
	Exhausted  bool   `json:"exhausted"`
	ResetsAt   int64  `json:"resetsAt,omitempty"` // Unix seconds
	AccountKey string `json:"accountKey,omitempty"`
	Known      bool   `json:"known"`
}

func (u Usage) Quota(model string) QuotaStatus {
	var status QuotaStatus
	if u.ModelProvider != "" {
		// ZCode can run personal models and multiple billing providers.
		// An individual plan only covers that provider's own model IDs.
		var ref struct{ ProviderID, ModelID string }
		if json.Unmarshal([]byte(model), &ref) != nil || ref.ProviderID != u.ModelProvider || ref.ModelID == "" {
			return status
		}
		model = ref.ModelID
	}
	// Only an opaque UsageIdentity digest may cross the quota boundary.
	if len(u.AccountKey) == 64 {
		if _, err := hex.DecodeString(u.AccountKey); err == nil {
			status.AccountKey = u.AccountKey
		}
	}
	if u.Issue != "" || u.NeedsRead || u.Changed {
		return status
	}
	now := time.Now()
	missingReset, expiredLimit := false, false
	for _, w := range u.Windows {
		if !w.appliesTo(model) || math.IsNaN(w.UsedPercent) || w.UsedPercent < 0 || w.UsedPercent > 100 {
			continue
		}
		if w.ResetsAt != 0 && w.ResetsAt <= now.Unix() {
			// The clock alone cannot establish that a previously exhausted
			// plan is usable again. Ask for a new reading before sending.
			expiredLimit = expiredLimit || w.UsedPercent == 100
			continue
		}
		// Without a reset, only a current quota observation can be used.
		if w.ResetsAt == 0 && (u.ObservedAt <= 0 || u.ObservedAt > now.UnixMilli() || now.Sub(time.UnixMilli(u.ObservedAt)) >= UsageTTL) {
			expiredLimit = expiredLimit || w.UsedPercent == 100
			continue
		}
		status.Known = true
		if w.UsedPercent == 100 {
			status.Exhausted = true
			missingReset = missingReset || w.ResetsAt == 0
			status.ResetsAt = max(status.ResetsAt, w.ResetsAt)
		}
	}
	if missingReset {
		status.ResetsAt = 0
	}
	if expiredLimit && !status.Exhausted {
		status.Exhausted, status.Known = true, false
	}
	return status
}

const (
	QuotaGroupGemini     = "gemini"
	QuotaGroupThirdParty = "thirdParty"
)

// AntigravityQuotaGroup uses the same model families for usage readings
// and turn failures. Unknown or ambiguous IDs do not imply a shared limit.
func AntigravityQuotaGroup(model string) string {
	parts := modelTokens(model)
	gemini := slices.Contains(parts, "gemini")
	thirdParty := slices.Contains(parts, "claude") || slices.Contains(parts, "gpt")
	if gemini == thirdParty {
		return ""
	}
	if gemini {
		return QuotaGroupGemini
	}
	return QuotaGroupThirdParty
}

func modelTokens(model string) []string {
	return strings.FieldsFunc(strings.ToLower(model), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func (w UsageWindow) appliesTo(model string) bool {
	name := strings.ToLower(strings.TrimSpace(w.Name))
	bucket := strings.ToLower(strings.TrimSpace(w.Bucket))
	if name == "mcp" || bucket == "mcp" {
		return false
	}
	if w.Shared || bucket == "codex" || w.Model == "" && bucket == "" && (name == "" || name == "codex") {
		return true
	}
	model = strings.ToLower(strings.TrimSpace(model))
	if model == "" {
		return false
	}
	if model == name || model == bucket || strings.EqualFold(model, w.Model) {
		return true
	}
	// Match a whole model-family token. Substring matching can incorrectly
	// apply one model's meter to a different family or a similarly named ID.
	switch name {
	case "opus", "sonnet":
		return slices.Contains(modelTokens(model), name)
	case "gemini":
		return AntigravityQuotaGroup(model) == QuotaGroupGemini
	case "claude / gpt":
		return AntigravityQuotaGroup(model) == QuotaGroupThirdParty
	}
	return false
}
