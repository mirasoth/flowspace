package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	domainerr "github.com/mirasoth/flowspace/pkg/errors"
)

// Structured turn failure payloads (ported from flowspace internal/agent/
// query_outcome.go + chat_user_error.go, generalized for the flowspace API).

// ErrTooManyTurns is the service-wide concurrency limit sentinel (429).
// It wraps the domain-level ErrUnavailable.
var ErrTooManyTurns = fmt.Errorf("session: too many concurrent agent turns: %w", domainerr.ErrUnavailable)

// AgentQueryError is a structured failure from the ACP agent or turn gate.
// UserFacing is safe for API clients; Detail is the internal error string.
type AgentQueryError struct {
	Code       string
	UserFacing string
	Detail     string
}

func (e *AgentQueryError) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	if e.UserFacing != "" {
		return e.UserFacing
	}
	return "agent query failed"
}

// QueryErrorPayload is the JSON body for SSE `error` events.
type QueryErrorPayload struct {
	Status       string `json:"status"`
	UserMessage  string `json:"user_message"`
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
}

// OutcomeFromError builds a structured SSE payload from an error.
func OutcomeFromError(err error) QueryErrorPayload {
	if err == nil {
		return QueryErrorPayload{
			Status:      "failed",
			UserMessage: defaultUserError(),
		}
	}
	var aq *AgentQueryError
	if errors.As(err, &aq) {
		return QueryErrorPayload{
			Status:       "failed",
			UserMessage:  aq.UserFacing,
			ErrorCode:    aq.Code,
			ErrorMessage: aq.Detail,
		}
	}
	return QueryErrorPayload{
		Status:       "failed",
		UserMessage:  UserFacingErrorMessage(err),
		ErrorMessage: err.Error(),
	}
}

// MarshalQueryErrorPayload JSON-encodes the SSE error data field.
func MarshalQueryErrorPayload(err error) string {
	b, marshalErr := json.Marshal(OutcomeFromError(err))
	if marshalErr != nil {
		return defaultUserError()
	}
	return string(b)
}

// UserFacingErrorMessage converts internal errors into copy suitable for
// API clients. Prefer AgentQueryError and sentinels over string matching;
// full detail stays in logs and QueryErrorPayload.ErrorMessage.
func UserFacingErrorMessage(err error) string {
	if err == nil {
		return defaultUserError()
	}
	var aq *AgentQueryError
	if errors.As(err, &aq) && strings.TrimSpace(aq.UserFacing) != "" {
		return aq.UserFacing
	}

	switch {
	case errors.Is(err, ErrQueryTimeout):
		return "The request took too long and timed out. Try again with a shorter message or fewer attachments."
	case errors.Is(err, ErrQueryBusy):
		return "A turn is already in progress on this session. Wait for it to finish or cancel it first."
	case errors.Is(err, ErrTooManyTurns):
		return "The service is handling too many concurrent agent turns right now. Please retry in a moment."
	case errors.Is(err, context.Canceled):
		return "Cancelled by user"
	}

	raw := err.Error()
	lower := strings.ToLower(raw)

	if strings.Contains(lower, "cancelled by user") {
		return "Cancelled by user"
	}
	if strings.Contains(lower, "query timeout") {
		return "The request took too long and timed out. Try again with a shorter message or fewer attachments."
	}
	if strings.Contains(lower, "connect to acp agent") ||
		strings.Contains(lower, "to acp agent") {
		return "We could not reach the agent service. If you run it locally, make sure it is started, then try again."
	}
	if strings.Contains(lower, "websocket: close sent") ||
		strings.Contains(lower, "websocket: close") ||
		strings.Contains(lower, "use of closed network connection") {
		return "The connection to the agent was lost while processing the turn. Please try again."
	}

	return defaultUserError()
}

func defaultUserError() string {
	return "We could not complete this request. Please try again."
}
