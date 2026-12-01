package cmd

import (
	"context"
	"errors"
	"io"
	"testing"
)

func TestRunSystemGitReturnsChildExitCode(t *testing.T) {
	err := runSystemGit(context.Background(), nil, io.Discard, io.Discard, "-C", t.TempDir(), "rev-parse", "--verify", "missing-ref")
	var exitErr *ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("error = %T %v, want *ExitError", err, err)
	}
	if exitErr.Code != 128 {
		t.Fatalf("exit code = %d, want 128", exitErr.Code)
	}
	if exitErr.Error() != "exit status 128" {
		t.Fatalf("message = %q", exitErr.Error())
	}
}

func TestDelegatedExitErrorKeepsOtherErrors(t *testing.T) {
	if delegatedExitError(nil) != nil {
		t.Fatal("nil error was converted")
	}
	plain := errors.New("start failed")
	if got := delegatedExitError(plain); got != plain {
		t.Fatalf("got %v, want original error", got)
	}
}
