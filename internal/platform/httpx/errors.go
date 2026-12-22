// Package httpx holds the HTTP conventions shared by every module: the
// response envelope, the application error type, the central error handler
// and request validation. See docs/API_CONVENTIONS.md.
package httpx

import (
	"fmt"
	"net/http"
	"time"
)

// Stable, machine-readable error codes. Clients branch on these, so never
// rename one; add new codes instead.
const (
	CodeBadRequest         = "bad_request"
	CodeValidation         = "validation_failed"
	CodeUnauthorized       = "unauthorized"
	CodeForbidden          = "forbidden"
	CodeNotFound           = "not_found"
	CodeMethodNotAllowed   = "method_not_allowed"
	CodeConflict           = "conflict"
	CodePayloadTooLarge    = "payload_too_large"
	CodeUnsupportedMedia   = "unsupported_media_type"
	CodeRateLimited        = "rate_limited"
	CodeInternal           = "internal_error"
	CodeServiceUnavailable = "service_unavailable"
)

// AppError is an error that knows how it should be presented to API clients.
// Message is safe to show to end users. Err is the internal cause; it is
// logged but never serialised.
type AppError struct {
	Status  int
	Code    string
	Message string
	Details any
	// RetryAfter, when positive, is sent as the Retry-After header (seconds).
	RetryAfter time.Duration
	Err        error
}

func (e *AppError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *AppError) Unwrap() error { return e.Err }

// NewError builds an AppError with an explicit status and code.
func NewError(status int, code, message string) *AppError {
	return &AppError{Status: status, Code: code, Message: message}
}

// WithCause attaches an internal cause for logging.
func (e *AppError) WithCause(err error) *AppError {
	e.Err = err
	return e
}

// WithDetails attaches client-facing structured details.
func (e *AppError) WithDetails(details any) *AppError {
	e.Details = details
	return e
}

// BadRequest is returned for malformed requests.
func BadRequest(message string) *AppError {
	return NewError(http.StatusBadRequest, CodeBadRequest, message)
}

// Unauthorized is returned when authentication is missing or invalid.
func Unauthorized(message string) *AppError {
	return NewError(http.StatusUnauthorized, CodeUnauthorized, message)
}

// Forbidden is returned when the caller lacks permission.
func Forbidden(message string) *AppError {
	return NewError(http.StatusForbidden, CodeForbidden, message)
}

// NotFound is returned when a resource does not exist or is outside the
// caller's tenant. Never distinguish the two cases to the client.
func NotFound(message string) *AppError {
	return NewError(http.StatusNotFound, CodeNotFound, message)
}

// Conflict is returned when a request conflicts with current state.
func Conflict(code, message string) *AppError {
	return NewError(http.StatusConflict, code, message)
}

// TooManyRequests is returned when a limit or cooldown applies.
func TooManyRequests(code, message string, retryAfter time.Duration) *AppError {
	e := NewError(http.StatusTooManyRequests, code, message)
	e.RetryAfter = retryAfter
	return e
}

// Internal wraps an unexpected error. The cause is logged, never returned.
func Internal(err error) *AppError {
	return NewError(http.StatusInternalServerError, CodeInternal, "An unexpected error occurred.").WithCause(err)
}
