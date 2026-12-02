package codex

import (
	"encoding/json"
	"strings"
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
		return "invalid_api_key"
	}
	var code string
	if json.Unmarshal(e.CodexErrorInfo, &code) == nil {
		switch code {
		case "unauthorized", "contextWindowExceeded", "usageLimitExceeded", "rateLimitExceeded", "modelNotFound":
			return code
		}
	}
	return ""
}
