package control

import (
	"errors"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/terminal"
)

const SessionReadOnly = "SESSION_READ_ONLY"
const TurnChanged = "TURN_CHANGED"

const WriteOutcomeUnknown = "WRITE_OUTCOME_UNKNOWN"

// ResponseError preserves machine-readable failure semantics across JSON APIs.
type ResponseError struct {
	Code    string
	Message string
}

func (e *ResponseError) ResponseCode() string { return e.Code }

func (e *ResponseError) Error() string        { return e.Message }
func (e *ResponseError) OutcomeUnknown() bool { return e.Code == WriteOutcomeUnknown }

func OutcomeUnknown(err error) bool {
	var outcome interface{ OutcomeUnknown() bool }
	return errors.As(err, &outcome) && outcome.OutcomeUnknown()
}

func ErrorCode(err error) string {
	if errors.Is(err, terminal.ErrFileChecksum) {
		return "DEVICE_LINK_CHECKSUM"
	}
	if errors.Is(err, terminal.ErrFileDestination) {
		return "DEVICE_LINK_DESTINATION"
	}
	if errors.Is(err, terminal.ErrMissing) {
		return "TERMINAL_GONE"
	}
	if errors.Is(err, terminal.ErrDetached) {
		return "TERMINAL_DETACHED"
	}
	if errors.Is(err, terminal.ErrClosing) {
		return "TERMINAL_CLOSING"
	}
	if errors.Is(err, terminal.ErrCloseUnconfirmed) {
		return "TERMINAL_CLOSE_UNCONFIRMED"
	}
	if OutcomeUnknown(err) {
		return WriteOutcomeUnknown
	}
	if errors.Is(err, provider.ErrSessionReadOnly) {
		return SessionReadOnly
	}
	if errors.Is(err, provider.ErrTurnChanged) {
		return TurnChanged
	}
	var response interface{ ResponseCode() string }
	if errors.As(err, &response) {
		return response.ResponseCode()
	}
	return ""
}
