// Package apperr defines the typed error vocabulary shared by every layer.
// Services return these errors; the HTTP layer maps them to a uniform JSON body
// and never leaks stack traces or internal details to the client.
package apperr

import (
	"errors"
	"fmt"
	"net/http"
)

// Kind is the coarse class of an error; it maps one-to-one onto an HTTP status range.
type Kind string

const (
	KindBadRequest  Kind = "bad_request"
	KindUnauthorized Kind = "unauthorized"
	KindForbidden   Kind = "forbidden"
	KindNotFound    Kind = "not_found"
	KindConflict    Kind = "conflict"
	KindRateLimited Kind = "rate_limited"
	KindMethodNotAllowed Kind = "method_not_allowed"
	KindUpstream    Kind = "upstream"
	KindInternal    Kind = "internal"
)

// Error is a typed application error. Code is a stable machine-readable identifier
// the frontend can branch on; Message is safe to show to the user.
type Error struct {
	Kind    Kind
	Code    string
	Message string
	Cause   error
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *Error) Unwrap() error { return e.Cause }

// HTTPStatus maps the error kind to a response status code.
func (e *Error) HTTPStatus() int {
	switch e.Kind {
	case KindBadRequest:
		return http.StatusBadRequest
	case KindUnauthorized:
		return http.StatusUnauthorized
	case KindForbidden:
		return http.StatusForbidden
	case KindNotFound:
		return http.StatusNotFound
	case KindConflict:
		return http.StatusConflict
	case KindRateLimited:
		return http.StatusTooManyRequests
	case KindMethodNotAllowed:
		return http.StatusMethodNotAllowed
	case KindUpstream:
		return http.StatusBadGateway
	default:
		return http.StatusInternalServerError
	}
}

// New builds a typed error.
func New(kind Kind, code, message string) *Error {
	return &Error{Kind: kind, Code: code, Message: message}
}

// WithCause attaches an underlying error for logging purposes; it is never sent to the client.
func (e *Error) WithCause(cause error) *Error {
	e.Cause = cause
	return e
}

func BadRequest(code, message string) *Error   { return New(KindBadRequest, code, message) }
func Unauthorized(code, message string) *Error { return New(KindUnauthorized, code, message) }
func Forbidden(code, message string) *Error    { return New(KindForbidden, code, message) }
func NotFound(code, message string) *Error     { return New(KindNotFound, code, message) }
func Conflict(code, message string) *Error     { return New(KindConflict, code, message) }
func RateLimited(code, message string) *Error  { return New(KindRateLimited, code, message) }
func MethodNotAllowed(code, message string) *Error {
	return New(KindMethodNotAllowed, code, message)
}
func Upstream(code, message string) *Error     { return New(KindUpstream, code, message) }
func Internal(code, message string) *Error     { return New(KindInternal, code, message) }

// From converts any error into an *Error. Unknown errors become opaque internal errors
// whose real cause is only available through the returned Cause for logging.
func From(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return Internal("internal", "internal server error").WithCause(err)
}

// KindOf reports whether err carries the given kind.
func KindOf(err error, kind Kind) bool {
	var e *Error
	return errors.As(err, &e) && e.Kind == kind
}
