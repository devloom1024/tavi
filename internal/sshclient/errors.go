package sshclient

import (
	"context"
	"errors"
	"fmt"
)

// Code is the stable machine-readable classification returned by SSH commands.
type Code string

const (
	CodeProfileNotFound    Code = "PROFILE_NOT_FOUND"
	CodeCredentialRequired Code = "CREDENTIAL_REQUIRED"
	CodeCredentialDenied   Code = "CREDENTIAL_DENIED"
	CodeHostKeyRejected    Code = "HOST_KEY_REJECTED"
	CodeAuthFailed         Code = "AUTH_FAILED"
	CodeConnectFailed      Code = "CONNECT_FAILED"
	CodeSessionAttached    Code = "SESSION_ATTACHED"
	CodeSessionAmbiguous   Code = "SESSION_AMBIGUOUS"
	CodeSessionConflict    Code = "SESSION_CONFLICT"
	CodeSessionLost        Code = "SESSION_LOST"
	CodeSessionBusy        Code = "SESSION_BUSY"
	CodeExecUnknown        Code = "EXEC_OUTCOME_UNKNOWN"
	CodeRemoteExit         Code = "REMOTE_EXIT"
	CodeWorkerUnavailable  Code = "WORKER_UNAVAILABLE"
	CodeConfigInvalid      Code = "CONFIG_INVALID"
	CodeConfigConflict     Code = "CONFIG_CONFLICT"
	CodeCancelled          Code = "CANCELLED"
	CodeTimeout            Code = "TIMEOUT"
)

type Error struct {
	Code       Code    `json:"code"`
	Message    string  `json:"message"`
	Exit       int     `json:"exitCode"`
	Candidates []State `json:"candidates,omitempty"`
	Cause      error   `json:"-"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}
func (e *Error) ExitCode() int {
	if e == nil || e.Exit == 0 {
		return 1
	}
	return e.Exit
}

func (e *Error) LoggingCode() string {
	if e == nil {
		return ""
	}
	return string(e.Code)
}

func sshError(code Code, message string, exit int, cause error) *Error {
	return &Error{Code: code, Message: message, Exit: exit, Cause: cause}
}

func classify(err error) error {
	if err == nil {
		return nil
	}
	var typed *Error
	if errors.As(err, &typed) {
		return typed
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return sshError(CodeTimeout, "operation timed out", 124, err)
	}
	if errors.Is(err, context.Canceled) {
		return sshError(CodeCancelled, "operation cancelled", 130, err)
	}
	return sshError(CodeConnectFailed, "SSH connection failed", 3, err)
}
