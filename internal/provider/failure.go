package provider

const (
	UsageLimitExceeded    = "usageLimitExceeded"
	RateLimitExceeded     = "rateLimitExceeded"
	PlanExpired           = "planExpired"
	PlanUnavailable       = "planUnavailable"
	InsufficientBalance   = "insufficientBalance"
	BillingIssue          = "billingIssue"
	AgentLoginExpired     = "agentLoginExpired"
	Unauthorized          = "unauthorized"
	ServerOverloaded      = "serverOverloaded"
	ModelNotIncluded      = "modelNotIncluded"
	AccountRestricted     = "accountRestricted"
	SessionBudgetExceeded = "sessionBudgetExceeded"
	SpendLimitExceeded    = "spendLimitExceeded"
	InvalidAPIKey         = "invalid_api_key"
)

// OpenAIErrorCode reads the code before the broader type in an OpenAI-style
// error envelope. Neither an HTTP status nor a generic quota error establishes
// that a subscription has a reset window.
func OpenAIErrorCode(code, typ string) string {
	for _, value := range []string{code, typ} {
		switch value {
		case "usage_limit_reached", "subscription_sharing_usage_limit_exceeded":
			return UsageLimitExceeded
		case "subscription_sharing_workplace_individual_usage_limit_exceeded",
			"project_spend_limit_exceeded", "organization_spend_limit_exceeded",
			"organization_usage_limit_exceeded", "api_key_spend_limit_exceeded":
			return SpendLimitExceeded
		case "credit_balance_exhausted":
			return InsufficientBalance
		case "insufficient_quota", "billing_not_active":
			return BillingIssue
		case "rate_limit_exceeded":
			return RateLimitExceeded
		case "invalid_api_key":
			return InvalidAPIKey
		case "authentication_error":
			return Unauthorized
		}
	}
	return ""
}

// FailureMessage supplies a safe host diagnostic for a recognized service
// rejection. Controllers localize the same code for display.
func FailureMessage(code string) string {
	switch code {
	case UsageLimitExceeded:
		return "模型服务的使用额度已耗尽。"
	case RateLimitExceeded:
		return "模型服务请求过于频繁，请稍后再试。"
	case PlanExpired:
		return "套餐已到期，请续费或切换账号。"
	case PlanUnavailable:
		return "账号的套餐当前不可用，请检查套餐状态。"
	case InsufficientBalance:
		return "可用余额不足，请充值或联系管理员。"
	case BillingIssue:
		return "请检查模型服务的套餐和账单状态。"
	case SpendLimitExceeded:
		return "已达到支出上限，请检查预算设置或联系管理员。"
	case AgentLoginExpired:
		return "登录已过期，请在运行 Agent 的设备上重新登录。"
	case Unauthorized:
		return "身份验证失败，请检查被控端的 Agent 登录或凭据配置。"
	case ServerOverloaded:
		return "模型服务繁忙，请稍后再试。"
	case ModelNotIncluded:
		return "当前套餐不包含此模型，请切换模型或升级套餐。"
	case AccountRestricted:
		return "账号使用受限，请联系模型服务商。"
	case SessionBudgetExceeded:
		return "本次会话已达到预算上限，请检查会话预算。"
	case InvalidAPIKey:
		return "API 密钥无效，请检查被控端配置的 API 密钥。"
	}
	return ""
}

const (
	FirstTurnPending    = "FIRST_TURN_PENDING"
	WriterConflict      = "SESSION_WRITER_CONFLICT"
	MetadataPending     = "METADATA_PENDING"
	TurnListUnavailable = "TURN_LIST_UNAVAILABLE"
)

// Failure carries a stable code alongside a safe diagnostic.
type Failure struct {
	Code  string
	Cause error
}

func (f *Failure) Error() string        { return f.Cause.Error() }
func (f *Failure) Unwrap() error        { return f.Cause }
func (f *Failure) ResponseCode() string { return f.Code }
