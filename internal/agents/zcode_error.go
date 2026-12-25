package agents

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/monkeyWie/reignhub/internal/provider"
)

var (
	errZCodeUsageLimit        = &turnFailure{provider.UsageLimitExceeded, provider.FailureMessage(provider.UsageLimitExceeded)}
	errZCodeModelMissing      = &turnFailure{"modelNotFound", "ZCode 无法使用本轮的模型。请在被控端为 ZCode 配置可用模型"}
	errZCodeLoginExpired      = &turnFailure{provider.AgentLoginExpired, "ZCode 授权已过期，请在运行 ZCode 的设备上打开「设置 → Agent 管理」重新授权。"}
	errZCodeLoginRequired     = &turnFailure{provider.Unauthorized, "请在被控端登录 ZCode 使用的模型账号"}
	errZCodeTurnFailed        = errors.New("ZCode 未完成回复，请查看原会话")
	errZCodeSessionBusy       = &turnFailure{"sessionBusy", "ZCode 正在处理这个会话的另一条消息，请等待完成后再发送"}
	errZCodeSendUnconfirmed   = &turnFailure{"sendUnconfirmed", "无法确认这条消息是否已送达 ZCode。请先在 ZCode 中查看原会话，再决定是否重发"}
	errZCodeReplyDisconnected = &turnFailure{"replyDisconnected", "与 ZCode 的连接已中断。消息已经发出，请在 ZCode 中查看原会话的回复"}
	errZCodeCredentialLocked  = &turnFailure{"credentialLocked", "请在 ReignHub 的「设置 → Agent 管理」中重新授权 ZCode"}
	errZCodePlanUnavailable   = &turnFailure{provider.PlanUnavailable, "ZCode 账号的 Coding Plan 当前不可用，请在被控端的 ZCode 桌面端确认"}
	errZCodeAuthRateLimit     = &turnFailure{provider.RateLimitExceeded, "ZCode 请求过于频繁，请稍后再试。"}
	errZCodeAuthNetwork       = &turnFailure{"agentAuthNetworkError", "无法连接 ZCode 授权服务，请检查网络或稍后再试。"}
	errZCodeAuthTimeout       = &turnFailure{"agentAuthTimeout", "连接 ZCode 授权服务超时，请稍后再试。"}
	errZCodeAuthUnavailable   = &turnFailure{"agentAuthUnavailable", "ZCode 授权服务暂时不可用，请稍后再试。"}
)

// Both https://docs.bigmodel.cn/cn/api/api-code and
// https://docs.z.ai/api-reference/api-code use HTTP 429 for distinct
// business errors. Only a window with a reset qualifies for scheduled sends.
func zaiErrorCode(code string) string {
	switch code {
	case "1308", "1310", "1316", "1317", "1318", "1319", "1320", "1321":
		return provider.UsageLimitExceeded
	case "1309", "1314":
		return provider.PlanExpired
	case "1113":
		return provider.InsufficientBalance
	case "1311":
		return provider.ModelNotIncluded
	case "1302":
		return provider.RateLimitExceeded
	case "1305":
		return provider.ServerOverloaded
	case "1313":
		return provider.AccountRestricted
	case "1000", "1001", "1005":
		return provider.Unauthorized
	case "1003":
		return provider.AgentLoginExpired
	case "1315":
		return provider.InvalidAPIKey
	}
	return ""
}

// Native errors can contain request bodies, headers and traces. Only a known
// diagnosis may leave the adapter.
func zcodeKnownError(message string) error {
	message = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(message), "Error: "))
	message, _, _ = strings.Cut(message, " (traceId:")
	switch message {
	case "1211", "Select a model before sending a message", "Select a model before continuing", "provider-not-found", "model-not-found":
		return errZCodeModelMissing
	case "project_token_login_required":
		return errZCodeLoginRequired
	}
	code := zaiErrorCode(message)
	if code == "" {
		code = provider.OpenAIErrorCode(message, "")
	}
	if code == provider.UsageLimitExceeded {
		return errZCodeUsageLimit
	}
	if code != "" {
		return &turnFailure{code, provider.FailureMessage(code)}
	}
	// The runtime repeats the host's fixed reason inside its own wording.
	return zcodeRefusal(message)
}

func zcodeErrorCode(code any) string {
	switch v := code.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

// zcodeRefusal maps one of the credential source's fixed codes, wherever it
// appears in native text, to the outcome the user can act on.
func zcodeRefusal(text string) error {
	switch {
	case strings.Contains(text, "project_token_network_error"):
		return errZCodeAuthNetwork
	case strings.Contains(text, "project_token_timeout"):
		return errZCodeAuthTimeout
	case strings.Contains(text, "project_token_http_5"):
		return errZCodeAuthUnavailable
	case strings.Contains(text, "project_token_http_429"):
		return errZCodeAuthRateLimit
	case strings.Contains(text, "credential_store_"), strings.Contains(text, "credential_value_"):
		return errZCodeCredentialLocked
	case strings.Contains(text, "project_token_login_expired"):
		return errZCodeLoginExpired
	case strings.Contains(text, "project_token_login_required"), strings.Contains(text, "project_token_scope_invalidated"),
		strings.Contains(text, "project_token_http_401"), strings.Contains(text, "project_token_http_403"):
		return errZCodeLoginRequired
	case strings.Contains(text, "project_token_key_missing"), strings.Contains(text, "project_token_disabled"),
		strings.Contains(text, "project_token_project_unavailable"), strings.Contains(text, "project_token_plan_unsupported"):
		return errZCodePlanUnavailable
	}
	return nil
}

// ZCode's turn.failed and stored assistant errors carry the provider's
// business code under attribution. The outer model error can be generic.
type zcodeErrorDetail struct {
	Code, Message, UnderlyingErrorMessage any
	Attribution                           struct {
		ProviderErrorCode any
	}
}

func (e zcodeErrorDetail) failure() error {
	for _, field := range []any{e.Attribution.ProviderErrorCode, e.Code, e.UnderlyingErrorMessage, e.Message} {
		if err := zcodeKnownError(zcodeErrorCode(field)); err != nil {
			return err
		}
	}
	return errZCodeTurnFailed
}

type zcodeEventPayload struct {
	Result                                                struct{ Display zcodeDiff }
	Kind, Delta, ResultType, ToolCallID, ToolName, Source string
	Input                                                 json.RawMessage
	Error                                                 zcodeErrorDetail
}

func (p zcodeEventPayload) failure() error {
	return p.Error.failure()
}

// Startup failures can precede the first stream event. Keep only the tail in
// memory and discard it once the child exits.
type zcodeStderr []byte

func (s *zcodeStderr) Write(p []byte) (int, error) {
	const limit = 4096
	n := len(p)
	if n >= limit {
		*s = append((*s)[:0], p[n-limit:]...)
	} else {
		keep := min(len(*s), limit-n)
		copy(*s, (*s)[len(*s)-keep:])
		*s = append((*s)[:keep], p...)
	}
	return n, nil
}

func (s zcodeStderr) failure() error {
	for line := range strings.SplitSeq(string(s), "\n") {
		if strings.HasPrefix(line, "Error: ") {
			if err := zcodeKnownError(line); err != nil {
				return err
			}
		}
	}
	return errZCodeTurnFailed
}
