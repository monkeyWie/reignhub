package agents

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/monkeyWie/reignhub/internal/provider"
)

// Pi 1.8's error-body formatter prefixes SDK JSON with a status, sometimes
// including a provider name. Never infer a quota from the HTTP status. Pi's
// Codex transport can even reword an arbitrary 429 as a ChatGPT usage limit.
var piHTTPPrefix = regexp.MustCompile(`^(?:[45][0-9]{2}:? |[A-Za-z0-9_.-]+ API error \([45][0-9]{2}\): )`)

func piFailureCode(vendor, message string) string {
	// Only inspect the dedicated RPC error or AssistantMessage.errorMessage.
	// Skip appended provider diagnostics and never search arbitrary prose.
	line, _, _ := strings.Cut(message, "\n")
	if strings.HasPrefix(line, "No API key found for ") || strings.HasPrefix(line, `Authentication failed for "`) {
		return provider.Unauthorized
	}
	line = piHTTPPrefix.ReplaceAllString(line, "")
	if !strings.HasPrefix(line, "{") {
		// openai-responses-shared emits "Error Code X: ..." and "X: ...".
		code, _, ok := strings.Cut(strings.TrimPrefix(line, "Error Code "), ": ")
		if !ok {
			return ""
		}
		return provider.OpenAIErrorCode(code, "")
	}
	type reason struct {
		Code    json.RawMessage
		Type    string
		Details json.RawMessage
	}
	var body struct {
		reason
		Error *reason
	}
	if json.Unmarshal([]byte(line), &body) != nil {
		return ""
	}
	cause := body.reason
	if body.Error != nil {
		cause = *body.Error
	}
	code := string(cause.Code)
	if strings.HasPrefix(code, `"`) {
		_ = json.Unmarshal(cause.Code, &code)
	}
	switch vendor {
	case "google", "google-vertex":
		// @google/genai serializes the entire response in ApiError.message.
		// RESOURCE_EXHAUSTED alone cannot distinguish quota from capacity.
		var details []map[string]any
		if json.Unmarshal(cause.Details, &details) == nil {
			for _, detail := range details {
				if detail["@type"] == "type.googleapis.com/google.rpc.ErrorInfo" {
					return googleFailureCode(detail, "")
				}
			}
		}
	case "zai", "zai-coding-cn":
		if mapped := zaiErrorCode(code); mapped != "" {
			return mapped
		}
	case "opencode", "opencode-go":
		if cause.Type == "GoUsageLimitError" || cause.Type == "FreeUsageLimitError" {
			return provider.UsageLimitExceeded
		}
	}
	if mapped := provider.OpenAIErrorCode(code, cause.Type); mapped != "" {
		return mapped
	}
	switch cause.Type {
	case "rate_limit_error":
		return provider.RateLimitExceeded
	case "billing_error":
		return provider.BillingIssue
	case "overloaded_error":
		return provider.ServerOverloaded
	}
	return ""
}

func piFailure(vendor, message string) error {
	if code := piFailureCode(vendor, message); code != "" {
		return &turnFailure{code, provider.FailureMessage(code)}
	}
	return errors.New("Pi 请求失败，请在原会话中检查。")
}
