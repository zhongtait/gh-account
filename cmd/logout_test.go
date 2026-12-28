package cmd

import (
	"strings"
	"testing"

	"github.com/zhongtait/gh-account/internal/config"
	"github.com/zhongtait/gh-account/internal/github"
)

func saveLogoutCredentials(t *testing.T, store *config.Store, active string) {
	t.Helper()
	auth := config.DefaultAuth()
	for _, item := range []struct{ host, login string }{{"github.com", "one"}, {"github.com", "two"}, {"ghe.example", "three"}} {
		key := item.host + "|" + item.login
		auth.Credentials[key] = config.Credential{Hostname: item.host, Login: item.login, AccessToken: "token-" + item.login}
	}
	auth.Active = active
	if err := store.SaveAuth(auth); err != nil {
		t.Fatal(err)
	}
}

func TestLogoutWithoutAliasRemovesOnlyActiveCredential(t *testing.T) {
	store, _, _, out := commandSetup(t)
	app.deps.GitHub = github.NewOAuthClient(store, out, "id")
	saveLogoutCredentials(t, store, "github.com|two")

	if err := runCommand(t, app.newLogoutCmd()); err != nil {
		t.Fatal(err)
	}
	auth, err := store.LoadAuth()
	if err != nil {
		t.Fatal(err)
	}
	if len(auth.Credentials) != 2 || auth.Active != "" {
		t.Fatalf("unexpected auth: %+v", auth)
	}
	if _, ok := auth.Credentials["github.com|one"]; !ok {
		t.Fatal("inactive credential was removed")
	}
	if !strings.Contains(out.String(), "Removed local active OAuth credential for github.com") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestLogoutAllRemovesEveryCredentialForHost(t *testing.T) {
	store, _, _, out := commandSetup(t)
	app.deps.GitHub = github.NewOAuthClient(store, out, "id")
	saveLogoutCredentials(t, store, "github.com|two")

	if err := runCommand(t, app.newLogoutCmd(), "--all", "--hostname", "HTTPS://GitHub.com/"); err != nil {
		t.Fatal(err)
	}
	auth, err := store.LoadAuth()
	if err != nil {
		t.Fatal(err)
	}
	if len(auth.Credentials) != 1 || auth.Active != "" {
		t.Fatalf("unexpected auth: %+v", auth)
	}
	if _, ok := auth.Credentials["ghe.example|three"]; !ok {
		t.Fatal("credential on another host was removed")
	}
	if !strings.Contains(out.String(), "Removed 2 local OAuth credential(s) for github.com") {
		t.Fatalf("output = %q", out.String())
	}
	if err := runCommand(t, app.newLogoutCmd(), "--all"); err == nil {
		t.Fatal("--all succeeded without credentials")
	}
}

func TestLogoutAllRejectsAliasAndUnsupportedClient(t *testing.T) {
	commandSetup(t)
	if err := runCommand(t, app.newLogoutCmd(), "--all", "alice"); err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("--all with alias: %v", err)
	}
	if err := runCommand(t, app.newLogoutCmd(), "--all"); err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Fatalf("--all with unsupported client: %v", err)
	}
}

func TestLogoutExplicitHostnameOverridesAccountHost(t *testing.T) {
	store, _, _, out := commandSetup(t)
	app.deps.GitHub = github.NewOAuthClient(store, out, "id")
	saveLogoutCredentials(t, store, "")
	if err := store.UpsertAccount("three", config.Account{Login: "three", Hostname: "ghe.example", GitName: "Three", Email: "three@example.com"}); err != nil {
		t.Fatal(err)
	}
	// An explicit --hostname wins over the account's host. github.com has no
	// credential for "three", so the command fails and removes nothing.
	if err := runCommand(t, app.newLogoutCmd(), "--hostname", "github.com", "three"); err == nil {
		t.Fatal("explicit hostname was ignored")
	}
	if _, found, err := store.GetCredential("ghe.example", "three"); err != nil || !found {
		t.Fatalf("credential on the account host was removed: found=%v err=%v", found, err)
	}
	// Without --hostname, the account's host is used.
	if err := runCommand(t, app.newLogoutCmd(), "three"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.GetCredential("ghe.example", "three"); err != nil || found {
		t.Fatalf("credential on the account host was kept: found=%v err=%v", found, err)
	}
}
