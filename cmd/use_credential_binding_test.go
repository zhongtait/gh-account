package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhongtait/gh-account/internal/config"
	"github.com/zhongtait/gh-account/internal/git"
	"github.com/zhongtait/gh-account/internal/github"
)

func TestUseChangesActiveCredentialOnlyAfterGitSucceeds(t *testing.T) {
	for _, tc := range []struct {
		name        string
		isRepo      bool
		repoErr     error
		helperErr   error
		identityErr error
		lockedRepo  bool
		wantErr     string
	}{
		{name: "outside repository", wantErr: "not inside a git repository"},
		{name: "repository check fails", repoErr: errors.New("repository error"), wantErr: "repository error"},
		{name: "helper write fails", isRepo: true, helperErr: errors.New("helper error"), wantErr: "helper error"},
		{name: "identity write fails", isRepo: true, identityErr: errors.New("identity error"), wantErr: "identity error"},
		{name: "native config is locked", lockedRepo: true, wantErr: "create git config lock"},
		{name: "success", isRepo: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, client, _, out := commandSetup(t)
			if err := store.SaveConfig(config.ConfigFile{DefaultScope: "local"}); err != nil {
				t.Fatal(err)
			}
			if err := store.UpsertAccount("work", config.Account{Login: "work", GitName: "Work", Email: "work@example.com"}); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveAuth(config.AuthFile{
				Active: "github.com|personal",
				Credentials: map[string]config.Credential{
					"github.com|personal": {Hostname: "github.com", Login: "personal", AccessToken: "personal-token"},
					"github.com|work":     {Hostname: "github.com", Login: "work", AccessToken: "work-token"},
				},
			}); err != nil {
				t.Fatal(err)
			}
			app.deps.GitHub = github.NewOAuthClient(store, out, "")
			client.isRepo, client.isRepoErr = tc.isRepo, tc.repoErr
			client.setHelper, client.setIdentityErr = tc.helperErr, tc.identityErr
			if tc.lockedRepo {
				root := t.TempDir()
				if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, ".git", "config.lock"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				app.deps.Git = git.NewNativeClient(root)
			}
			err := runCommand(t, app.newUseCmd(), "work")
			wantActive := "github.com|work"
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("use error = %v, want %q", err, tc.wantErr)
				}
				wantActive = "github.com|personal"
			} else if err != nil {
				t.Fatal(err)
			}
			auth, err := store.LoadAuth()
			if err != nil {
				t.Fatal(err)
			}
			if auth.Active != wantActive {
				t.Fatalf("active credential = %q, want %q", auth.Active, wantActive)
			}
		})
	}
}

func TestUseSSHProfileRefreshesCredentialBinding(t *testing.T) {
	store, _, _, _ := commandSetup(t)
	if err := store.UpsertAccount("sshacc", config.Account{
		Login:    "sshacc",
		Hostname: "github.com",
		GitName:  "SSH User",
		Email:    "ssh@example.com",
		Protocol: "ssh",
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		scope  git.Scope
		remote string
	}{
		{"existing HTTPS remote", git.ScopeLocal, "https://github.com/old/repo.git"},
		{"existing SSH remote", git.ScopeLocal, "git@github.com:old/repo.git"},
		{"global binding", git.ScopeGlobal, "https://github.com/old/repo.git"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			gitDir := filepath.Join(root, ".git")
			if err := os.MkdirAll(gitDir, 0o755); err != nil {
				t.Fatal(err)
			}
			configPath := filepath.Join(gitDir, "config")
			if err := os.WriteFile(configPath, []byte("[remote \"origin\"]\nurl = "+tc.remote+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.scope == git.ScopeGlobal {
				configPath = filepath.Join(root, "global.gitconfig")
				t.Setenv("GIT_CONFIG_GLOBAL", configPath)
			}
			if err := store.SaveConfig(config.ConfigFile{DefaultScope: string(tc.scope)}); err != nil {
				t.Fatal(err)
			}
			client := git.NewNativeClient(root)
			app.deps.Git = client
			if err := client.SetCredentialHelper(context.Background(), tc.scope, "old-helper", "github.com|old"); err != nil {
				t.Fatal(err)
			}
			if err := runCommand(t, app.newUseCmd(), "sshacc"); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), "old-helper") || strings.Contains(string(data), "github.com|old") || !strings.Contains(string(data), "account-key = github.com|sshacc") || !strings.Contains(string(data), "credential-helper --account-key 'github.com|sshacc'") {
				t.Fatalf("credential binding was not switched:\n%s", data)
			}
			if got, err := client.GetRemoteURL(context.Background(), "origin"); err != nil || got != tc.remote {
				t.Fatalf("remote unexpectedly changed: %q, %v", got, err)
			}
		})
	}
}

func TestUseRestoresLoginOnGitFailure(t *testing.T) {
	store, _, _, out := commandSetup(t)
	app.deps.GitHub = github.NewOAuthClient(store, out, "id")
	saveLogoutCredentials(t, store, "github.com|one")
	account := addAlice(t, store)
	account.Login = "two"
	if err := store.UpsertAccount("work", account); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveConfig(config.ConfigFile{DefaultScope: "local"}); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	app.deps.Git = git.NewNativeClient(root)
	assertActive := func(want string) {
		t.Helper()
		auth, err := store.LoadAuth()
		if err != nil || auth.Active != want {
			t.Fatalf("active = %q, want %q, err = %v", auth.Active, want, err)
		}
	}
	if err := runCommand(t, app.newUseCmd(), "work"); err == nil || !strings.Contains(err.Error(), "not inside") {
		t.Fatal(err)
	}
	assertActive("github.com|one")
	dir := filepath.Join(root, ".git")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(dir, "config.lock")
	if err := os.WriteFile(lock, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := runCommand(t, app.newUseCmd(), "work"); err == nil || !strings.Contains(err.Error(), "lock") {
		t.Fatal(err)
	}
	assertActive("github.com|one")
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := runCommand(t, app.newUseCmd(), "alice"); err == nil {
		t.Fatal("missing login accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "config")); !os.IsNotExist(err) {
		t.Fatalf("unexpected config after failed switch: %v", err)
	}
	if err := runCommand(t, app.newUseCmd(), "alice", "--git-only"); err != nil {
		t.Fatal(err)
	}
	assertActive("github.com|one")
	if err := runCommand(t, app.newUseCmd(), "work"); err != nil {
		t.Fatal(err)
	}
	assertActive("github.com|two")
	data, err := os.ReadFile(filepath.Join(dir, "config"))
	if err != nil || !strings.Contains(string(data), "github.com|two") || !strings.Contains(string(data), account.Email) {
		t.Fatalf("incomplete profile: %s, %v", data, err)
	}
}
