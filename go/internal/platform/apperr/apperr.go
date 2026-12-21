// Package apperr defines the application-level error contract returned by use
// cases and mapped by transport layers. Domain packages return their own
// sentinel errors; application services translate those into apperr values.
package apperr

import (
	"errors"
	"fmt"
	"net/http"
)

// Error carries a stable machine code, a safe user-facing message, an HTTP
// status suggestion and optional public detail. Internal detail is kept in Err
// and never echoed to clients.
type Error struct {
	Code       string
	Message    string
	HTTPStatus int
	Err        error
	Detail     map[string]any
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *Error) Unwrap() error { return e.Err }

func New(code, message string, status int) *Error {
	return &Error{Code: code, Message: message, HTTPStatus: status}
}

func Wrap(code, message string, status int, err error) *Error {
	return &Error{Code: code, Message: message, HTTPStatus: status, Err: err}
}

func Invalid(message string) *Error { return New("VALIDATION", message, http.StatusBadRequest) }
func Unauthenticated(message string) *Error {
	return New("UNAUTHENTICATED", message, http.StatusUnauthorized)
}
func Forbidden(message string) *Error { return New("FORBIDDEN", message, http.StatusForbidden) }
func NotFound(message string) *Error  { return New("NOT_FOUND", message, http.StatusNotFound) }
func Conflict(message string) *Error  { return New("CONFLICT", message, http.StatusConflict) }

// ConflictCode reports a 409 with a stable feature-specific code, for conflicts
// that callers need to distinguish from a generic state conflict (for example
// EVALUATION_EXISTS when a session already has a scorecard).
func ConflictCode(code, message string) *Error {
	return New(code, message, http.StatusConflict)
}
func QuotaExceeded(message string) *Error {
	return New("AI_QUOTA_EXCEEDED", message, http.StatusPaymentRequired)
}
func Internal(err error) *Error {
	return Wrap("INTERNAL", "internal error", http.StatusInternalServerError, err)
}

// BadGateway reports an upstream dependency failure (502). The caller chooses a
// stable code; the message must not contain upstream internals.
func BadGateway(code, message string) *Error {
	return New(code, message, http.StatusBadGateway)
}

// GatewayTimeout reports an upstream dependency timeout (504).
func GatewayTimeout(code, message string) *Error {
	return New(code, message, http.StatusGatewayTimeout)
}

// Unavailable reports a missing or unconfigured dependency (503). The message
// names the configuration gap; providers are never silently faked.
func Unavailable(code, message string) *Error {
	return New(code, message, http.StatusServiceUnavailable)
}

// TooManyRequests reports throttling of an abuse-prone endpoint (429). Callers
// should not leak whether the account exists.
func TooManyRequests(message string) *Error {
	return New("TOO_MANY_REQUESTS", message, http.StatusTooManyRequests)
}

// WithDetail attaches structured detail (for example a quota usage record) to
// an application error. Details are safe to expose as they are built from
// server-side values, never from user input.
func (e *Error) WithDetail(detail map[string]any) *Error {
	e.Detail = detail
	return e
}

// As extracts an *Error from the chain, if any.
func As(err error) (*Error, bool) {
	var target *Error
	if errors.As(err, &target) {
		return target, true
	}
	return nil, false
}
