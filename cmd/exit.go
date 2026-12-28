package cmd

import (
	"errors"
	"fmt"
	"os/exec"

	"github.com/zhongtait/gh-account/internal/github"
)

// ExitError carries an exit status after diagnostics have been emitted.
// For delegated git and gh commands main exits with Code and
// prints nothing when a command returns an ExitError unwrapped. Wrap it only
// to add context worth showing; main then prints the message and still exits
// with Code.
type ExitError struct {
	Code int
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("exit status %d", e.Code)
}

// delegatedExitError converts a child process exit into an ExitError and
// leaves every other error unchanged.
func delegatedExitError(err error) error {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		if code < 0 {
			// Killed by a signal: report a generic failure status.
			code = 1
		}
		return &ExitError{Code: code}
	}
	return err
}

// ErrAmbiguousAccount means selection needs an explicit profile.
var ErrAmbiguousAccount = errors.New("multiple accounts")

// ExitCode preserves delegated process codes and distinguishes actionable
// account errors from generic command failures.
func ExitCode(err error) int {
	var delegated *ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &delegated):
		return delegated.Code
	case errors.Is(err, ErrAmbiguousAccount):
		return 2
	case errors.Is(err, github.ErrNoCredential):
		return 3
	default:
		return 1
	}
}
