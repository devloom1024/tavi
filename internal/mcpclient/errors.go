package mcpclient

import (
	"context"
	"errors"
	"fmt"

	"tavi/internal/i18n"
)

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Exit    int    `json:"exitCode"`
}

func (e *Error) Error() string                      { return fmt.Sprintf("%s: %s", e.Code, e.Message) }
func (e *Error) ExitCode() int                      { return e.Exit }
func (e *Error) LoggingCode() string                { return e.Code }
func (e *Error) Localized(t i18n.Translator) string { return e.Code + ": " + t.Diagnostic(e.Message) }
func failure(code, message string, exit int) *Error { return &Error{code, message, exit} }
func ContextError(ctx context.Context, unknown bool) error {
	return contextFailure(ctx.Err(), unknown)
}

func contextFailure(err error, unknown bool) error {
	suffix := ""
	if unknown {
		suffix = "; tool outcome may be unknown; do not retry automatically"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return failure("TIMEOUT", "request timed out"+suffix, 124)
	}
	return failure("CANCELLED", "request cancelled"+suffix, 130)
}
