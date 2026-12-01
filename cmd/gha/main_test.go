package main

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/zhongtait/gh-account/cmd"
)

func TestMainSuccessAndRedactedError(t *testing.T) {
	originalExecute, originalOutput, originalExit := executeCLI, errorOutput, exitProcess
	t.Cleanup(func() { executeCLI, errorOutput, exitProcess = originalExecute, originalOutput, originalExit })
	executeCLI = func() error { return nil }
	main()

	var output bytes.Buffer
	exited := 0
	executeCLI = func() error { return errors.New("token=ghp_123456789012345678901234567890123456") }
	errorOutput = &output
	exitProcess = func(code int) { exited = code }
	main()
	if exited != 1 || !strings.Contains(output.String(), "ghp_...3456") {
		t.Fatalf("exit=%d output=%q", exited, output.String())
	}
}

func TestMainPropagatesDelegatedExitCode(t *testing.T) {
	originalExecute, originalOutput, originalExit := executeCLI, errorOutput, exitProcess
	t.Cleanup(func() { executeCLI, errorOutput, exitProcess = originalExecute, originalOutput, originalExit })

	var output bytes.Buffer
	exited := 0
	errorOutput = &output
	exitProcess = func(code int) { exited = code }

	// git/gh already printed their diagnostics, so a bare exit is silent.
	executeCLI = func() error { return &cmd.ExitError{Code: 128} }
	main()
	if exited != 128 || output.Len() != 0 {
		t.Fatalf("bare exit: exit=%d output=%q", exited, output.String())
	}

	// Context added by wrapping is printed, and the child's code is kept.
	executeCLI = func() error { return fmt.Errorf("push failed: %w", &cmd.ExitError{Code: 2}) }
	main()
	if exited != 2 || !strings.Contains(output.String(), "push failed: exit status 2") {
		t.Fatalf("wrapped exit: exit=%d output=%q", exited, output.String())
	}
}
