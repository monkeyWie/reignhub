package agents

import (
	"encoding/json"
	"errors"
	"strings"
)

var (
	errZCodeModelMissing      = &turnFailure{"modelNotFound", "ZCode 无法使用本轮的模型。请在被控端为 ZCode 配置可用模型"}
	errZCodeLoginExpired      = &turnFailure{"agentLoginExpired", "ZCode 授权已过期。请在被控端的 Agents 列表里重新授权。"}
	errZCodeLoginRequired     = &turnFailure{"unauthorized", "请在被控端登录 ZCode 使用的模型账号"}
	errZCodeTurnFailed        = errors.New("ZCode 未完成回复，请查看原会话")
	errZCodeSessionBusy       = &turnFailure{"sessionBusy", "ZCode 正在处理这个会话的另一条消息，请等待完成后再发送"}
	errZCodeSendUnconfirmed   = &turnFailure{"sendUnconfirmed", "无法确认这条消息是否已送达 ZCode。请先在 ZCode 中查看原会话，再决定是否重发"}
	errZCodeReplyDisconnected = &turnFailure{"replyDisconnected", "与 ZCode 的连接已中断。消息已经发出，请在 ZCode 中查看原会话的回复"}
	errZCodeCredentialLocked  = &turnFailure{"credentialLocked", "请在 ReignHub 的 Agents 列表中重新授权 ZCode"}
	errZCodePlanUnavailable   = &turnFailure{"planUnavailable", "ZCode 账号的 Coding Plan 当前不可用，请在被控端的 ZCode 桌面端确认"}
)

// Native errors can contain request bodies, headers and traces. Only a known
// diagnosis may leave the adapter.
func zcodeKnownError(message string) error {
	message = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(message), "Error: "))
	message, _, _ = strings.Cut(message, " (traceId:")
	switch message {
	case "Select a model before sending a message", "Select a model before continuing", "provider-not-found", "model-not-found":
		return errZCodeModelMissing
	case "project_token_login_required":
		return errZCodeLoginRequired
	}
	// The runtime repeats the host's fixed reason inside its own wording.
	return zcodeRefusal(message)
}

// zcodeRefusal maps one of the credential source's fixed codes, wherever it
// appears in native text, to the outcome the user can act on.
func zcodeRefusal(text string) error {
	switch {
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

// zcodeEventPayload carries the fields the adapter reads from a session event.
// A native error code may arrive as text or as a number, so it stays untyped.
type zcodeEventPayload struct {
	Result                                                struct{ Display zcodeDiff }
	Kind, Delta, ResultType, ToolCallID, ToolName, Source string
	Input                                                 json.RawMessage
	Error                                                 struct {
		Code, Message, UnderlyingErrorMessage any
	}
}

func (p zcodeEventPayload) failure() error {
	for _, field := range []any{p.Error.Code, p.Error.UnderlyingErrorMessage, p.Error.Message} {
		if text, ok := field.(string); ok {
			if err := zcodeKnownError(text); err != nil {
				return err
			}
		}
	}
	return errZCodeTurnFailed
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
