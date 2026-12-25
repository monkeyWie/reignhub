package codex

import (
	"encoding/json"
	"strings"

	"github.com/monkeyWie/reignhub/internal/provider"
)

// Native error messages and additional details may echo API keys or request
// headers. Only a recognized presentation code leaves the host.
type turnError struct {
	Message        string
	CodexErrorInfo json.RawMessage
}

func (e turnError) failureCode() string {
	message := strings.ToLower(e.Message)
	if strings.Contains(message, "invalid_api_key") || strings.Contains(message, "incorrect api key provided") {
		return provider.InvalidAPIKey
	}
	var code string
	if json.Unmarshal(e.CodexErrorInfo, &code) == nil {
		switch code {
		case "misalignmentPolicyViolation", "cyberPolicy":
			return "safetyPolicyBlocked"
		case provider.UsageLimitExceeded:
			// The app-server folds QuotaExceeded, UsageNotIncluded and
			// workspace billing limits into the same protocol variant.
			// Match only the fixed diagnostics in codex-rs/protocol/src/error.rs.
			switch strings.TrimSpace(e.Message) {
			case "Quota exceeded. Check your plan and billing details.":
				return provider.BillingIssue
			case "To use Codex with your ChatGPT plan, upgrade to Plus: https://chatgpt.com/explore/plus.":
				return provider.PlanUnavailable
			case "Your workspace is out of credits. Add credits to continue.",
				"Your workspace is out of credits. Ask your workspace owner to refill in order to continue.":
				return provider.InsufficientBalance
			case "You hit your spend cap set in your workspace. Increase your spend cap to continue.",
				"You hit your spend cap set by the owner of your workspace. Ask an owner to increase your spend cap to continue.":
				return provider.SpendLimitExceeded
			}
			return provider.UsageLimitExceeded
		case "apiKeySpendLimitExceeded", "organizationSpendLimitExceeded", "projectSpendLimitExceeded", "gatewaySpendLimitExceeded":
			return provider.SpendLimitExceeded
		case provider.Unauthorized, "contextWindowExceeded", provider.RateLimitExceeded, "modelNotFound",
			provider.SessionBudgetExceeded, provider.ServerOverloaded:
			return code
		}
	}
	if strings.Contains(message, "this request was blocked by our safety systems") {
		return "safetyPolicyBlocked"
	}
	return ""
}
