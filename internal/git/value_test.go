package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestQuoteGitValueRoundTripsThroughGit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	values := map[string]string{
		"quote":     `John "JJ" Doe`,
		"backslash": `C:\Users\alice`,
		"comment":   "a # b ; c",
		"tab":       "a\tb",
		"newline":   "a\nb",
		"plain":     "Alice Smith",
		"empty":     "",
	}
	var content strings.Builder
	content.WriteString("[test]\n")
	for key, value := range values {
		content.WriteString("\t" + key + " = " + quoteGitValue(value) + "\n")
	}
	if err := os.WriteFile(path, []byte(content.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	parsed, err := readGitConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range values {
		output, err := exec.Command("git", "config", "--file", path, "test."+key).Output()
		var exitErr *exec.ExitError
		if err != nil && !(want == "" && errors.As(err, &exitErr)) {
			t.Fatalf("git config test.%s: %v (config:\n%s)", key, err, content.String())
		}
		if got := strings.TrimSuffix(string(output), "\n"); got != want {
			t.Errorf("git read test.%s = %q, want %q", key, got, want)
		}
		if got := parsed.get("test." + key); got != want {
			t.Errorf("gha read test.%s = %q, want %q", key, got, want)
		}
	}
}

func TestUnquoteGitValueFollowsGitSyntax(t *testing.T) {
	for raw, want := range map[string]string{
		`foo # trailing`:         "foo",
		`foo; trailing`:          "foo",
		`"a # b" # c`:            "a # b",
		`a  "b c"  d`:            "a  b c  d",
		`"  padded  "`:           "  padded  ",
		`a\\b\"c\td\ne\bf`:       "a\\b\"c\td\ne\bf",
		`trailing\`:              `trailing\`,
		`  leading and trailing`: "leading and trailing",
	} {
		if got := unquoteGitValue(raw); got != want {
			t.Errorf("unquoteGitValue(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestRemoteSubsectionIsCaseSensitive(t *testing.T) {
	repo := t.TempDir()
	if output, err := exec.Command("git", "init", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, output)
	}
	configPath := filepath.Join(repo, ".git", "config")
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, []byte("[remote \"Upstream\"]\n\turl = https://github.com/upper/repo.git\n[remote \"upstream\"]\n\turl = https://github.com/lower/repo.git\n")...)
	if err := os.WriteFile(configPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	client := NewNativeClient(repo)
	ctx := context.Background()
	for name, want := range map[string]string{
		"Upstream": "https://github.com/upper/repo.git",
		"upstream": "https://github.com/lower/repo.git",
	} {
		got, err := client.GetRemoteURL(ctx, name)
		if err != nil || got != want {
			t.Fatalf("GetRemoteURL(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	if got := canonicalSection(`Remote "A\"B\\C"`); got != `remote.A"B\C` {
		t.Fatalf("canonicalSection escaped subsection = %q", got)
	}
	if got := canonicalSection("Remote.Origin"); got != "remote.origin" {
		t.Fatalf("canonicalSection deprecated form = %q", got)
	}
	if got := formatSection(`remote.A"B\C`); got != `remote "A\"B\\C"` {
		t.Fatalf("formatSection = %q", got)
	}
	if got := canonicalKey("Remote.Upstream.URL"); got != "remote.Upstream.url" {
		t.Fatalf("canonicalKey = %q", got)
	}
	if got := canonicalKey("NoDot"); got != "nodot" {
		t.Fatalf("canonicalKey without dot = %q", got)
	}
}

func TestUpdateConfigKeepsLockCreatedAfterCommit(t *testing.T) {
	repo := t.TempDir()
	if output, err := exec.Command("git", "init", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, output)
	}
	configPath := filepath.Join(repo, ".git", "config")
	lockPath := configPath + ".lock"
	originalRename := gitRename
	t.Cleanup(func() { gitRename = originalRename })
	gitRename = func(from, to string) error {
		if err := originalRename(from, to); err != nil {
			return err
		}
		// Simulate another Git process acquiring the lock right after the
		// replacement; gha must not delete that lock.
		return os.WriteFile(lockPath, []byte("other"), 0o644)
	}
	client := NewNativeClient(repo)
	if err := client.SetIdentity(context.Background(), ScopeLocal, Identity{Name: "A", Email: "a@example.com"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("lock created by another process was removed: %v", err)
	}
}
