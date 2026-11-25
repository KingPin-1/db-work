// Package werr carries safe, fixed diagnostics from validation to the output envelope.
package werr

// Error is a validation or policy failure with a stable code and a message safe to show.
type Error struct {
	Code    string
	Message string
	// Detail is the agent-facing explanation of an error in its own query (v3 error.detail).
	Detail any
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func New(code, message string) *Error { return &Error{Code: code, Message: message} }

// Input is the default INVALID_INPUT failure.
func Input(message string) *Error { return New("INVALID_INPUT", message) }

// Require returns an INVALID_INPUT error when ok is false.
func Require(ok bool, message string) error {
	if ok {
		return nil
	}
	return Input(message)
}

// RequireCode returns an error with code when ok is false.
func RequireCode(ok bool, message, code string) error {
	if ok {
		return nil
	}
	return New(code, message)
}
