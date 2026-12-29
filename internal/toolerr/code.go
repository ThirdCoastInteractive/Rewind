// Package toolerr is the coded failure MCP tools return as JSON.
package toolerr

import "errors"

// Error is a business failure with a stable code.
// Current is the row the caller should re-read after CONFLICT.
type Error struct {
	Code    string
	Message string
	Current any
}

// Error returns the code and message.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

// New returns a coded error.
func New(code, message string) *Error {
	return &Error{Code: code, Message: message}
}

// WithCurrent attaches the current row to a coded error.
func WithCurrent(err *Error, current any) *Error {
	if err == nil {
		return nil
	}
	err.Current = current
	return err
}

// As reports whether err is a coded error.
func As(err error) (*Error, bool) {
	var te *Error
	if errors.As(err, &te) {
		return te, true
	}
	return nil, false
}
