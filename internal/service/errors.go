// Package service holds the business logic shared by the REST API and the
// web UI (D-031). Every method authorizes the caller from the context
// (auth.FromContext), so neither front end can bypass RBAC.
package service

import (
	"errors"
	"fmt"
	"strings"

	"github.com/samkirsch10/command-control/internal/store"
)

// Kind classifies a service error; the API maps it to an HTTP status.
type Kind int

const (
	KindInternal Kind = iota
	KindValidation
	KindUnauthenticated
	KindForbidden
	KindNotFound
	KindConflict
	KindRateLimited
)

// FieldError describes one invalid input field.
type FieldError struct {
	Field   string
	Message string
}

// Error is a classified error with a stable machine-readable code (D-053).
type Error struct {
	Kind    Kind
	Code    string
	Message string
	Details []FieldError
	cause   error
}

func (e *Error) Error() string {
	if len(e.Details) == 0 {
		return e.Message
	}
	parts := make([]string, len(e.Details))
	for i, d := range e.Details {
		parts[i] = d.Field + ": " + d.Message
	}
	return e.Message + " (" + strings.Join(parts, "; ") + ")"
}

func (e *Error) Unwrap() error { return e.cause }

// AsError classifies any error. Unclassified errors are internal.
func AsError(err error) *Error {
	var e *Error
	switch {
	case errors.As(err, &e):
		return e
	case errors.Is(err, store.ErrNotFound):
		return &Error{Kind: KindNotFound, Code: "not_found", Message: "not found", cause: err}
	case errors.Is(err, store.ErrConflict):
		return &Error{Kind: KindConflict, Code: "conflict", Message: "conflicts with an existing resource", cause: err}
	default:
		return &Error{Kind: KindInternal, Code: "internal", Message: "internal error", cause: err}
	}
}

// validator collects field errors.
type validator struct{ errs []FieldError }

func (v *validator) add(field, format string, args ...any) {
	v.errs = append(v.errs, FieldError{Field: field, Message: fmt.Sprintf(format, args...)})
}

func (v *validator) check(ok bool, field, format string, args ...any) {
	if !ok {
		v.add(field, format, args...)
	}
}

func (v *validator) err() error {
	if len(v.errs) == 0 {
		return nil
	}
	return &Error{Kind: KindValidation, Code: "validation_failed", Message: "invalid request", Details: v.errs}
}

func invalid(field, format string, args ...any) error {
	var v validator
	v.add(field, format, args...)
	return v.err()
}

func notFound(what string) error {
	return &Error{Kind: KindNotFound, Code: "not_found", Message: what + " not found"}
}

func conflict(code, message string) error {
	return &Error{Kind: KindConflict, Code: code, Message: message}
}

var errForbidden = &Error{Kind: KindForbidden, Code: "forbidden", Message: "you do not have permission to do this"}
