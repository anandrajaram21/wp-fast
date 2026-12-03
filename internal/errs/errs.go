// Package errs defines wpf's structured errors. Every error surfaced to a user or agent
// carries a stable machine-readable code, a message, and ideally a hint describing the fix.
package errs

import (
	"context"
	"errors"
	"fmt"
)

// Code is a stable, documented error identifier.
type Code string

// Error codes. These are part of the public CLI/MCP contract; do not rename.
const (
	Internal       Code = "internal"
	Usage          Code = "usage"
	InvalidInput   Code = "invalid_input"
	NotFound       Code = "not_found"
	Conflict       Code = "conflict"
	SetupRequired  Code = "setup_required"
	NotRunning     Code = "not_running"
	Unavailable    Code = "unavailable"
	PortInUse      Code = "port_in_use"
	DownloadFailed Code = "download_failed"
	ProcessFailed  Code = "process_failed"
	Unsupported    Code = "unsupported"
	Cancelled      Code = "cancelled"
)

var exitCodes = map[Code]int{
	Internal:       1,
	Usage:          2,
	InvalidInput:   2,
	NotFound:       3,
	Conflict:       4,
	SetupRequired:  5,
	NotRunning:     6,
	Unavailable:    6,
	PortInUse:      7,
	DownloadFailed: 8,
	ProcessFailed:  9,
	Unsupported:    10,
	Cancelled:      130,
}

// Error is a structured error.
type Error struct {
	Code    Code   `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
	Err     error  `json:"-"`
}

func (e *Error) Error() string {
	if e.Err != nil {
		if e.Message == "" {
			return e.Err.Error()
		}
		return e.Message + ": " + e.Err.Error()
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Err }

// WithHint returns a copy of e with the hint set.
func (e *Error) WithHint(format string, args ...any) *Error {
	c := *e
	c.Hint = fmt.Sprintf(format, args...)
	return &c
}

// New creates a structured error.
func New(code Code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Wrap attaches a code and message to an underlying error.
func Wrap(err error, code Code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Err: err}
}

// As extracts a structured error, wrapping unknown errors as Internal
// (or Cancelled when err wraps context.Canceled).
func As(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return &Error{
			Code:    e.Code,
			Message: err.Error(),
			Hint:    firstHint(e),
		}
	}
	if errors.Is(err, context.Canceled) {
		return &Error{Code: Cancelled, Message: err.Error()}
	}
	return &Error{Code: Internal, Message: err.Error()}
}

func firstHint(err error) string {
	for err != nil {
		var e *Error
		if !errors.As(err, &e) {
			return ""
		}
		if e.Hint != "" {
			return e.Hint
		}
		err = e.Err
	}
	return ""
}

// Is reports whether err carries the given code.
func Is(err error, code Code) bool {
	var e *Error
	if errors.As(err, &e) {
		return e.Code == code
	}
	return code == Cancelled && errors.Is(err, context.Canceled)
}

// ExitCode maps an error to a process exit code.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if c, ok := exitCodes[As(err).Code]; ok {
		return c
	}
	return 1
}

// ExitCodes returns the documented exit code table (used by `wpf schema`).
func ExitCodes() map[Code]int {
	out := make(map[Code]int, len(exitCodes))
	for k, v := range exitCodes {
		out[k] = v
	}
	return out
}
