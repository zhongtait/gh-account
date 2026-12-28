package cmd

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/config"
	"github.com/zhongtait/gh-account/internal/git"
	"github.com/zhongtait/gh-account/internal/github"
	"github.com/zhongtait/gh-account/internal/remote"
	"github.com/zhongtait/gh-account/internal/utils"
)

func TestSSHCloneUsesConfiguredAccountWithoutOAuth(t *testing.T) {
	for _, repository := range []string{"git@github.com:alice/repo.git", "ssh://git@github.com/alice/repo.git", "alice/repo"} {
		t.Run(repository, func(t *testing.T) {
			store, _, gh, _ := commandSetup(t)
			addAliceWithProtocol(t, store, "ssh")
			gh.login = ""
			gh.hasCredential = false
			gh.credentialErr = errors.New("OAuth credential checks must be skipped for SSH")
			originalClone, originalLogin := app.cloneGit, app.cloneLogin
			t.Cleanup(func() { app.cloneGit, app.cloneLogin = originalClone, originalLogin })
			app.cloneLogin = func(*cobra.Command, remote.Info) (string, error) {
				t.Fatal("SSH clone started OAuth login")
				return "", nil
			}
			destination := filepath.Join(t.TempDir(), "repo")
			cloneCalled := false
			app.cloneGit = func(_ context.Context, url, helper string, _, _ io.Writer) error {
				cloneCalled = true
				if helper != "" {
					t.Fatalf("SSH clone received credential helper %q", helper)
				}
				if repository == "alice/repo" && url != "git@github.com:alice/repo.git" {
					t.Fatalf("shorthand clone URL = %q", url)
				}
				if err := os.MkdirAll(filepath.Join(destination, ".git"), 0o755); err != nil {
					return err
				}
				return os.WriteFile(filepath.Join(destination, ".git", "config"), nil, 0o600)
			}
			for _, accountArgs := range [][]string{nil, {"--account", "alice"}} {
				cloneCalled = false
				args := append([]string{repository, "--dir", destination}, accountArgs...)
				if err := runCommand(t, app.newCloneCmd(), args...); err != nil {
					t.Fatal(err)
				}
				if !cloneCalled {
					t.Fatal("SSH clone was not executed")
				}
			}
			client := git.NewNativeClient(destination)
			alias, err := client.BoundProfile(git.ScopeLocal)
			if err != nil || alias != "alice" {
				t.Fatalf("SSH profile = %q, %v", alias, err)
			}
			data, err := os.ReadFile(filepath.Join(destination, ".git", "config"))
			if err != nil || strings.Contains(string(data), "helper") {
				t.Fatalf("unexpected SSH config: %s, %v", data, err)
			}
			identity, err := client.GetIdentity(context.Background(), git.ScopeLocal)
			if err != nil || identity != (git.Identity{Name: "Alice", Email: "alice@example.com"}) {
				t.Fatalf("cloned identity = %+v, %v", identity, err)
			}
		})
	}
}

func TestHTTPSCloneRequiresOAuthWithSSHProfile(t *testing.T) {
	store, _, gh, _ := commandSetup(t)
	addAliceWithProtocol(t, store, "ssh")
	gh.hasCredential = false
	info, err := remote.Parse("https://github.com/alice/repo.git")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.selectCloneAccount(context.Background(), app.newCloneCmd(), info, "alice", true); err == nil || !strings.Contains(err.Error(), "cannot clone") {
		t.Fatalf("HTTPS clone credential error = %v", err)
	}
}

func TestSelectCloneAccountVariants(t *testing.T) {
	ctx := context.Background()
	info, _ := remote.Parse("https://github.com/org/repo.git")

	store, _, _, _ := commandSetup(t)
	if err := os.WriteFile(utils.AccountsPath(store.Dir), []byte("accounts: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.selectCloneAccount(ctx, app.newCloneCmd(), info, "", false); err == nil {
		t.Fatal("malformed accounts accepted")
	}

	// Explicit organization clone without a checker is rejected.
	store, _, _, _ = commandSetup(t)
	account := config.Account{Login: "alice", Hostname: "github.com", GitName: "Alice", Email: "alice@example.com", Protocol: "https"}
	if err := store.UpsertAccount("alice", account); err != nil {
		t.Fatal(err)
	}
	app.deps.GitHub = loginOnlyGitHub{login: "alice"}
	if _, _, err := app.selectCloneAccount(ctx, app.newCloneCmd(), info, "alice", true); err == nil || !strings.Contains(err.Error(), "checking is unavailable") {
		t.Fatal(err)
	}
	app.deps.GitHub = &commandGitHub{login: "alice", host: "github.com", hasCredential: true, credentialErr: errors.New("check")}
	if _, _, err := app.selectCloneAccount(ctx, app.newCloneCmd(), info, "alice", true); err == nil || !strings.Contains(err.Error(), "check account credential") {
		t.Fatal(err)
	}

	// Without a checker, an owner match wins immediately.
	ownerInfo, _ := remote.Parse("https://github.com/alice/repo.git")
	app.deps.GitHub = loginOnlyGitHub{login: "alice"}
	if alias, _, err := app.selectCloneAccount(ctx, app.newCloneCmd(), ownerInfo, "", false); err != nil || alias != "alice" {
		t.Fatalf("owner=%q %v", alias, err)
	}

	// Active account wins among multiple usable accounts; a single candidate is
	// selected, while multiple non-active candidates require disambiguation.
	store, _, gh, _ := commandSetup(t)
	for alias, login := range map[string]string{"alice": "alice", "bob": "bob"} {
		if err := store.UpsertAccount(alias, config.Account{Login: login, Hostname: "github.com", GitName: login, Email: login + "@example.com", Protocol: "https"}); err != nil {
			t.Fatal(err)
		}
	}
	gh.login, gh.hasCredential = "alice", true
	if alias, _, err := app.selectCloneAccount(ctx, app.newCloneCmd(), info, "", false); err != nil || alias != "alice" {
		t.Fatalf("active=%q %v", alias, err)
	}
	gh.login = "nobody"
	if _, _, err := app.selectCloneAccount(ctx, app.newCloneCmd(), info, "", false); err == nil || !strings.Contains(err.Error(), "multiple accounts") {
		t.Fatal(err)
	}
	if err := store.RemoveAccount("bob"); err != nil {
		t.Fatal(err)
	}
	if alias, _, err := app.selectCloneAccount(ctx, app.newCloneCmd(), info, "", false); err != nil || alias != "alice" {
		t.Fatalf("single=%q %v", alias, err)
	}

	// Accounts on another host are skipped. With no usable credential the login
	// flow runs, then verifies the newly stored account.
	store, _, gh, _ = commandSetup(t)
	if err := store.UpsertAccount("enterprise", config.Account{Login: "org", Hostname: "ghe.example", GitName: "Org", Email: "org@example.com", Protocol: "https"}); err != nil {
		t.Fatal(err)
	}
	gh.login, gh.hasCredential = "newuser", true
	app.deps.Stdin = strings.NewReader("new@example.com\n")
	if alias, _, err := app.selectCloneAccount(ctx, app.newCloneCmd(), info, "", false); err != nil || alias != "newuser" {
		t.Fatalf("login selection=%q %v", alias, err)
	}
}

func TestCloneCommandFailureAndRetryPaths(t *testing.T) {
	store, _, gh, _ := commandSetup(t)
	account := config.Account{Login: "alice", Hostname: "github.com", GitName: "Alice", Email: "alice@example.com", Protocol: "https"}
	if err := store.UpsertAccount("alice", account); err != nil {
		t.Fatal(err)
	}
	clone := app.newCloneCmd()
	if values, directive := clone.ValidArgsFunction(clone, nil, ""); values != nil || directive != cobra.ShellCompDirectiveDefault {
		t.Fatal("unexpected default completion")
	}
	originalSelect, originalRun, originalDestination, originalLogin, originalLocal := app.cloneSelectAccount, app.cloneRun, app.cloneDestinationFor, app.cloneLogin, cloneLocalGit
	t.Cleanup(func() {
		app.cloneSelectAccount, app.cloneRun, app.cloneDestinationFor, app.cloneLogin, cloneLocalGit = originalSelect, originalRun, originalDestination, originalLogin, originalLocal
	})
	app.cloneSelectAccount = func(context.Context, *cobra.Command, remote.Info, string, bool) (string, config.Account, error) {
		return "", config.Account{}, errors.New("select")
	}
	if err := clone.RunE(clone, []string{"https://github.com/alice/repo.git"}); err == nil {
		t.Fatal("select error ignored")
	}
	app.cloneSelectAccount = originalSelect
	if err := clone.RunE(clone, []string{"bad"}); err == nil || !strings.Contains(err.Error(), "supported GitHub remote") {
		t.Fatal(err)
	}
	app.cloneSelectAccount = func(context.Context, *cobra.Command, remote.Info, string, bool) (string, config.Account, error) {
		return "alice", account, nil
	}
	app.cloneRun = func(context.Context, string, remote.Info, config.Account) error {
		return errors.New("Authentication failed")
	}
	app.cloneLogin = func(*cobra.Command, remote.Info) (string, error) { return "", errors.New("login") }
	if err := clone.RunE(clone, []string{"https://github.com/alice/repo.git"}); err == nil || !strings.Contains(err.Error(), "automatic login failed") {
		t.Fatal(err)
	}
	app.cloneLogin = func(*cobra.Command, remote.Info) (string, error) { return "missing", nil }
	if err := clone.RunE(clone, []string{"https://github.com/alice/repo.git"}); err == nil || !strings.Contains(err.Error(), "account") {
		t.Fatal(err)
	}
	app.cloneLogin = originalLogin
	app.cloneRun = originalRun
	app.cloneSelectAccount = func(context.Context, *cobra.Command, remote.Info, string, bool) (string, config.Account, error) {
		return "alice", account, nil
	}
	app.cloneRun = func(context.Context, string, remote.Info, config.Account) error { return nil }
	app.cloneDestinationFor = func(string, remote.Info) (string, error) { return "", errors.New("destination") }
	if err := clone.RunE(clone, []string{"https://github.com/alice/repo.git", "use", "alice"}); err == nil {
		t.Fatal("destination error ignored")
	}
	app.cloneDestinationFor = originalDestination
	app.cloneRun = originalRun
	app.cloneSelectAccount = originalSelect

	// Retry succeeds, then configures the prepared repository.
	destination := t.TempDir()
	if err := os.MkdirAll(filepath.Join(destination, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(destination, ".git", "config"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	app.cloneSelectAccount = func(context.Context, *cobra.Command, remote.Info, string, bool) (string, config.Account, error) {
		return "alice", account, nil
	}
	calls := 0
	app.cloneRun = func(context.Context, string, remote.Info, config.Account) error {
		calls++
		if calls == 1 {
			return errors.New("Authentication failed")
		}
		return nil
	}
	app.cloneLogin = func(*cobra.Command, remote.Info) (string, error) { return "alice", nil }
	app.cloneDestinationFor = func(string, remote.Info) (string, error) { return destination, nil }
	if err := clone.RunE(clone, []string{"https://github.com/alice/repo.git"}); err != nil {
		t.Fatal(err)
	}
	app.cloneRun = func(context.Context, string, remote.Info, config.Account) error { return errors.New("network") }
	if err := clone.RunE(clone, []string{"https://github.com/alice/repo.git", "use", "alice"}); err == nil {
		t.Fatal("explicit clone error ignored")
	}
	app.cloneSelectAccount, app.cloneRun, app.cloneDestinationFor, app.cloneLogin = originalSelect, originalRun, originalDestination, originalLogin

	oldClone := app.cloneGit
	t.Cleanup(func() { app.cloneGit = oldClone })
	t.Chdir(t.TempDir())
	cloneLocalGit = func(string) accountConfigurator {
		return failingCloneConfig{identityErr: errors.New("identity config")}
	}
	app.cloneGit = func(context.Context, string, string, io.Writer, io.Writer) error { return nil }
	if err := clone.RunE(clone, []string{"https://github.com/alice/repo.git", "use", "alice"}); err == nil || !strings.Contains(err.Error(), "configure cloned") {
		t.Fatal(err)
	}

	// Auto retry combines the original auth failure with a failed login.
	app.cloneGit = func(context.Context, string, string, io.Writer, io.Writer) error {
		return errors.New("Authentication failed")
	}
	gh.oauthErr = errors.New("oauth")
	if err := clone.RunE(clone, []string{"https://github.com/alice/repo.git"}); err == nil || !strings.Contains(err.Error(), "automatic login failed") {
		t.Fatal(err)
	}
}

func TestCloneCredentialAndLoginErrorBranches(t *testing.T) {
	store, _, gh, _ := commandSetup(t)
	account := config.Account{Login: "alice", Hostname: "github.com", GitName: "Alice", Email: "alice@example.com", Protocol: "https"}
	if err := store.UpsertAccount("alice", account); err != nil {
		t.Fatal(err)
	}
	info, _ := remote.Parse("https://github.com/alice/repo.git")
	gh.hasCredential = false
	if _, _, err := app.selectCloneAccount(context.Background(), app.newCloneCmd(), info, "alice", true); err == nil || !strings.Contains(err.Error(), "cannot clone") {
		t.Fatal(err)
	}
	app.deps.GitHub = loginOnlyGitHub{login: "alice"}
	if err := app.requireAccountCredential(context.Background(), account); err == nil {
		t.Fatal("missing checker accepted")
	}
	app.deps.GitHub = &commandGitHub{credentialErr: errors.New("check")}
	if err := app.requireAccountCredential(context.Background(), account); err == nil || !strings.Contains(err.Error(), "check") {
		t.Fatal(err)
	}

	cloneGitOld := app.cloneGit
	t.Cleanup(func() { app.cloneGit = cloneGitOld })
	app.cloneGit = func(_ context.Context, _ string, _ string, _ io.Writer, stderr io.Writer) error {
		_, _ = io.WriteString(stderr, "server denied")
		return errors.New("clone")
	}
	if err := app.cloneWithAccount(context.Background(), info.Raw, info, account); err == nil || !strings.Contains(err.Error(), "server denied") {
		t.Fatal(err)
	}
}

func TestDuplicateAliasesAndBrokenAuth(t *testing.T) {
	store, g, _, out := commandSetup(t)
	app.deps.GitHub = github.NewOAuthClient(store, out, "id")
	saveLogoutCredentials(t, store, "github.com|one")
	for _, alias := range []string{"work", "personal"} {
		account := config.Account{Login: "one", Hostname: "github.com", GitName: alias, Email: alias + "@example.com", Protocol: "https"}
		if err := store.UpsertAccount(alias, account); err != nil {
			t.Fatal(err)
		}
	}
	if err := runCommand(t, app.newCurrentCmd()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "personal, work") || !strings.Contains(out.String(), "(unset)") || strings.Contains(out.String(), "@example.com") {
		t.Fatal(out.String())
	}
	if err := runCommand(t, app.newSyncCmd()); err == nil || !strings.Contains(err.Error(), "personal, work") || g.identity.Email != "" {
		t.Fatalf("ambiguous sync: %v", err)
	}
	ctx := context.Background()
	info, _ := remote.Parse("https://github.com/one/repo.git")
	for _, owner := range []string{"one", "org"} {
		info.Owner = owner
		if _, _, err := app.selectCloneAccount(ctx, app.newCloneCmd(), info, "", false); err == nil || !strings.Contains(err.Error(), "multiple accounts") {
			t.Fatalf("ambiguous clone for %s: %v", owner, err)
		}
	}
	if alias, _, err := app.selectCloneAccount(ctx, app.newCloneCmd(), info, "work", true); err != nil || alias != "work" {
		t.Fatalf("explicit alias: %s %v", alias, err)
	}
	if err := os.WriteFile(utils.AuthPath(store.Dir), []byte("credentials: ["), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.selectCloneAccount(ctx, app.newCloneCmd(), info, "", false); err == nil || !strings.Contains(err.Error(), "parse auth.yaml") {
		t.Fatalf("clone: %v", err)
	}
	out.Reset()
	if err := runCommand(t, app.newCurrentCmd(), "--json"); ExitCode(err) != 1 || !strings.Contains(out.String(), `"authenticated":false`) {
		t.Fatalf("current with broken auth: %s, %v", out, err)
	}
	addAliceWithProtocol(t, store, "ssh")
	ssh, _ := remote.Parse("alice/repo")
	if alias, _, err := app.selectCloneAccount(ctx, app.newCloneCmd(), ssh, "", false); err != nil || alias != "alice" {
		t.Fatalf("SSH owner with unrelated broken HTTPS credentials: %q, %v", alias, err)
	}
	if err := runCommand(t, app.newListCmd()); err == nil || !strings.Contains(err.Error(), "parse auth.yaml") {
		t.Fatalf("list: %v", err)
	}
}
