// SPDX-License-Identifier: Apache-2.0

// Package apperr is the error type that services return for problems the
// caller caused or can act on. The HTTP layer turns it into a status code and
// a JSON body. Any other error is an internal error, logged and returned as
// a bare 500.
package apperr

import (
	"errors"
	"net/http"
)

// Error is a caller-facing error.
type Error struct {
	// Status is the HTTP status code.
	Status int
	// Code is a stable, machine-readable identifier such as "not_found".
	Code string
	// Message is a human-readable sentence. It never contains secrets.
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// As returns the *Error in err's chain, if any.
func As(err error) (*Error, bool) {
	var e *Error
	ok := errors.As(err, &e)
	return e, ok
}

func newErr(status int, code, msg string) *Error {
	return &Error{Status: status, Code: code, Message: msg}
}

// Unauthenticated means the request had no valid credential.
func Unauthenticated() *Error {
	return newErr(http.StatusUnauthorized, "unauthenticated", "a valid bearer token is required")
}

// Forbidden means the credential is valid but may not do this.
func Forbidden() *Error {
	return newErr(http.StatusForbidden, "forbidden", "this token may not perform this action")
}

// NotFound means the named resource does not exist.
func NotFound(what string) *Error { return newErr(http.StatusNotFound, "not_found", what+" not found") }

// Invalid means the request was malformed.
func Invalid(msg string) *Error { return newErr(http.StatusBadRequest, "invalid_request", msg) }

// Unprocessable means the request was well-formed JSON but broke the
// schema: a field out of range, a bad symbol record, a non-canonical path.
func Unprocessable(msg string) *Error {
	return newErr(http.StatusUnprocessableEntity, "invalid_request", msg)
}

// Conflict means the request clashes with current state.
func Conflict(code, msg string) *Error { return newErr(http.StatusConflict, code, msg) }

// TooMany means a rate limit or quota stopped the request.
func TooMany(code, msg string) *Error { return newErr(http.StatusTooManyRequests, code, msg) }

// TooLarge is a request body over the size limit.
func TooLarge() *Error {
	return newErr(http.StatusRequestEntityTooLarge, "body_too_large", "the request body is too large")
}
