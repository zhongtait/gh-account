package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhongtait/gh-account/internal/config"
	"github.com/zhongtait/gh-account/internal/github"
	"github.com/zhongtait/gh-account/internal/utils"
)

func TestProfileHistoryAndPreview(t *testing.T) {
	repo := t.TempDir()
	t.Chdir(repo)
	dir := filepath.Join(repo, ".git")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte("[remote \"origin\"]\nurl = https://user:private@github.com/org/project.git\n"), 0600); err != nil {
		t.Fatal(err)
	}
	store := config.NewStore(t.TempDir())
	if err := store.EnsureInitialized(); err != nil {
		t.Fatal(err)
	}
	saveLogoutCredentials(t, store, "github.com|one")
	for alias, login := range map[string]string{"personal": "one", "work": "two", "other": "two"} {
		if err := store.UpsertAccount(alias, config.Account{Login: login, Hostname: "github.com", GitName: alias, Email: alias + "@example.com", Protocol: "https"}); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (string, error) {
		root := NewRootCommand()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(io.Discard)
		root.SetArgs(append([]string{"--config-dir", store.Dir}, args...))
		err := root.Execute()
		return out.String(), err
	}
	must := func(args ...string) string {
		t.Helper()
		out, err := run(args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out
	}
	snapshot := func() string {
		t.Helper()
		var data string
		for _, file := range []string{path, utils.AuthPath(store.Dir), utils.ConfigPath(store.Dir), utils.AccountsPath(store.Dir)} {
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			data += string(b)
		}
		return data
	}
	if _, err := run("use", "-"); err == nil {
		t.Fatal("missing history accepted")
	}
	before := snapshot()
	preview := must("git", "use", "work", "--dry-run", "--update-remote")
	if before != snapshot() || !strings.Contains(preview, "work@example.com") || !strings.Contains(preview, "two/project.git") || strings.Contains(preview, "user:") {
		t.Fatalf("invalid preview: %s", preview)
	}
	must("use", "work")
	must("sync")
	must("use", "work")
	before = snapshot()
	if out := must("use", "-", "--dry-run"); !strings.Contains(out, "personal@example.com") || snapshot() != before {
		t.Fatalf("invalid history preview: %s", out)
	}
	must("use", "-")
	must("use", "-")
	must("use", "other")
	must("use", "-")
	var current currentReport
	out := must("git", "current", "--json")
	if err := json.Unmarshal([]byte(out), &current); err != nil || current.Alias != "work" || current.Login != "two" || current.IdentityMatched == nil || !*current.IdentityMatched || strings.Contains(out, "user:") {
		t.Fatalf("current: %s %v", out, err)
	}
	if err := os.WriteFile(path+".lock", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := run("use", "personal"); err == nil {
		t.Fatal("locked config accepted")
	}
	if err := os.Remove(path + ".lock"); err != nil {
		t.Fatal(err)
	}
	if out := must("use", "-"); !strings.Contains(out, "other@example.com") {
		t.Fatalf("history lost: %s", out)
	}
	if err := store.RemoveAccount("work"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("use", "-"); err == nil {
		t.Fatal("removed alias accepted")
	}
}

type profileTransport struct{}

func (profileTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK, Request: req,
		Body: io.NopCloser(strings.NewReader(`{"login":"one","name":"One","email":"one@example.com"}`)),
	}, nil
}

func TestLoginPreservesAliasForSharedCredential(t *testing.T) {
	store, g, _, out := commandSetup(t)
	client := github.NewOAuthClient(store, out, "id")
	client.HTTP = &http.Client{Transport: profileTransport{}}
	app.deps.GitHub = client
	for _, alias := range []string{"work", "personal"} {
		if err := runCommand(t, app.newLoginCmd(), alias, "--token", "fixture", "--email", alias+"@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	out.Reset()
	if err := runCommand(t, app.newListCmd(), "--json"); err != nil {
		t.Fatal(err)
	}
	var rows []accountRow
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("list: %s, %v", out, err)
	}
	for _, row := range rows {
		if !row.Authenticated || row.Active != (row.Alias == "personal") {
			t.Fatalf("unexpected active profile: %+v", row)
		}
	}
	if err := runCommand(t, app.newUseCmd(), "-"); err != nil || g.identity.Email != "work@example.com" {
		t.Fatalf("previous identity: %+v, %v", g.identity, err)
	}
}

func TestJSONReports(t *testing.T) {
	store, g, gh, out := commandSetup(t)
	app.deps.Stderr = io.Discard
	if err := runCommand(t, app.newListCmd(), "--json"); err != nil || strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("empty list: %s %v", out, err)
	}
	addAlice(t, store)
	saveLogoutCredentials(t, store, "github.com|one")
	for _, name := range []string{"list", "current", "status", "doctor"} {
		root := app.rootCommand()
		cmd, _, err := root.Find([]string{name})
		if err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := app.runGHASubcommand(root, cmd, []string{"--json"}); err != nil {
			t.Fatal(err)
		}
		if !json.Valid(out.Bytes()) || strings.Contains(out.String(), "token-one") {
			t.Fatalf("%s: %s", name, out)
		}
	}
	out.Reset()
	g.isRepo = false
	if err := runCommand(t, app.newDoctorCmd(), "--json"); ExitCode(err) != 1 || !strings.Contains(out.String(), `"healthy":false`) {
		t.Fatalf("doctor: %s %v", out, err)
	}
	out.Reset()
	gh.loginErr = errors.New("offline")
	if err := runCommand(t, app.newStatusCmd(), "--json"); err == nil || !strings.Contains(out.String(), `"authenticated":false`) {
		t.Fatalf("status: %s %v", out, err)
	}
	if ExitCode(ErrAmbiguousAccount) != 2 || ExitCode(fmt.Errorf("wrapped: %w", github.ErrNoCredential)) != 3 || ExitCode(nil) != 0 {
		t.Fatal("account exit codes")
	}
}

func BenchmarkCredentialSelection(b *testing.B) {
	for _, n := range []int{10, 50} {
		store := config.NewStore(b.TempDir())
		auth := config.DefaultAuth()
		for i := range n {
			login := fmt.Sprintf("user%d", i)
			auth.Credentials[login] = config.Credential{Hostname: "github.com", Login: login, AccessToken: "test"}
		}
		if err := store.SaveAuth(auth); err != nil {
			b.Fatal(err)
		}
		b.Run(fmt.Sprintf("%d/per-account", n), func(b *testing.B) {
			for b.Loop() {
				for login := range auth.Credentials {
					if _, ok, err := store.GetCredential("github.com", login); err != nil || !ok {
						b.Fatal(err)
					}
				}
			}
		})
		b.Run(fmt.Sprintf("%d/snapshot", n), func(b *testing.B) {
			for b.Loop() {
				file, err := store.LoadAuth()
				if err != nil {
					b.Fatal(err)
				}
				keys := loadedCredentialKeys(file)
				for login := range auth.Credentials {
					if _, ok := keys[credentialIdentityKey(login, "github.com")]; !ok {
						b.Fatal(login)
					}
				}
			}
		})
	}
}

func TestDirectoryDisambiguation(t *testing.T) {
	store, g, _, _ := commandSetup(t)
	account := addAlice(t, store)
	account.Email = "second@example.com"
	if err := store.UpsertAccount("second", account); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Chdir(dir)
	cfg := config.DefaultConfig()
	cfg.Directories = map[string]config.DirectoryBinding{dir: {Account: "second"}}
	if err := store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if err := runCommand(t, app.newSyncCmd()); err != nil || g.identity.Email != account.Email {
		t.Fatalf("bound alias: %v %v", g.identity, err)
	}
	cfg.Directories[dir] = config.DirectoryBinding{Account: "missing"}
	if err := store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if err := runCommand(t, app.newSyncCmd()); ExitCode(err) != 2 {
		t.Fatalf("stale binding: %v", err)
	}
}
