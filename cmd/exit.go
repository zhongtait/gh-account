package cmd

import (
	"errors"
	"fmt"
	"os/exec"
)

// ExitError carries the exit status of a delegated git or gh process. The
// child has already written its own diagnostics, so main exits with Code and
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
