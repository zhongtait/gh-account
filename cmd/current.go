package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/config"
	"github.com/zhongtait/gh-account/internal/git"
	"github.com/zhongtait/gh-account/internal/github"
	"github.com/zhongtait/gh-account/internal/remote"
	"github.com/zhongtait/gh-account/internal/terminal"
)

func (app *application) newCurrentCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:     "current",
		Aliases: []string{"whoami"},
		Short:   "Show current GitHub and git identity state",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfgScope := git.ScopeLocal
			if cfg, err := app.deps.Store.LoadConfig(); err == nil {
				if parsed, err := git.ParseScope(cfg.DefaultScope, git.ScopeLocal); err == nil {
					cfgScope = parsed
				}
			}

			return app.showCurrent(cmd, "", config.Account{}, cfgScope, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "write machine-readable JSON")
	return cmd
}

func displayRemote(raw string) string {
	info, err := remote.Parse(raw)
	if err != nil {
		return "(unsupported remote)"
	}
	value, _ := remote.Build(info)
	return value
}

type currentReport struct {
	Alias         string   `json:"alias,omitempty"`
	Aliases       []string `json:"aliases"`
	Login         string   `json:"login"`
	Host          string   `json:"hostname"`
	Authenticated bool     `json:"authenticated"`
	Git           struct {
		Name      string    `json:"name"`
		Email     string    `json:"email"`
		Scope     git.Scope `json:"scope"`
		Available bool      `json:"available"`
	} `json:"git"`
	IdentityMatched *bool  `json:"identity_matched,omitempty"`
	InRepository    bool   `json:"in_repository"`
	Repository      string `json:"repository,omitempty"`
	Branch          string `json:"branch,omitempty"`
	Remote          string `json:"remote,omitempty"`
}

func (app *application) printCurrentSummary(cmd *cobra.Command, alias string, account config.Account, scope git.Scope) error {
	return app.showCurrent(cmd, alias, account, scope, false)
}

func (app *application) showCurrent(cmd *cobra.Command, alias string, account config.Account, scope git.Scope, asJSON bool) error {
	ctx := commandContext(cmd)
	login, host, loginErr := app.currentGitHubIdentity(ctx)
	if loginErr != nil {
		if !asJSON {
			terminal.Warn(app.deps.Stderr, "GitHub identity unavailable: %v", loginErr)
		}
		login, host = "", ""
	}
	report := currentReport{Aliases: []string{}, Login: login, Host: host, Authenticated: login != ""}
	if alias != "" && sameGitHubAccount(login, host, account.Login, account.Hostname) {
		report.Alias, report.Aliases = alias, []string{alias}
	} else if login != "" && app.requireInitialized() == nil {
		file, err := app.deps.Store.LoadAccounts()
		if err != nil {
			return err
		}
		report.Aliases = matchingAliases(file.Accounts, login, host)
		report.Alias, err = app.resolveAlias(report.Aliases, scope)
		if err != nil {
			terminal.Warn(app.deps.Stderr, "Cannot resolve profile: %v", err)
		}
		account = file.Accounts[report.Alias]
	}
	if err := app.showIdentity(ctx, report, account, scope, asJSON); err != nil {
		return err
	}
	if asJSON && !errors.Is(loginErr, github.ErrNoCredential) {
		return loginErr
	}
	return nil
}

func (app *application) showIdentity(ctx context.Context, report currentReport, account config.Account, scope git.Scope, asJSON bool) error {
	identity, err := app.deps.Git.GetIdentity(ctx, scope)
	report.Git.Scope, report.Git.Available = scope, err == nil
	report.Git.Name, report.Git.Email = identity.Name, identity.Email
	if report.Git.Available && report.Alias != "" {
		matched := account.GitName == identity.Name && account.Email == identity.Email
		report.IdentityMatched = &matched
	}
	report.InRepository, _ = app.deps.Git.IsRepo(ctx)
	if report.InRepository {
		report.Repository, _ = app.deps.Git.TopLevel(ctx)
		report.Branch, _ = app.deps.Git.CurrentBranch(ctx)
		if raw, err := app.deps.Git.GetRemoteURL(ctx, "origin"); err == nil {
			report.Remote = displayRemote(raw)
		}
	}
	if asJSON {
		return json.NewEncoder(app.deps.Stdout).Encode(report)
	}
	out := app.deps.Stdout
	fmt.Fprintln(out, terminal.Bold("Current"))
	if report.Login == "" {
		terminal.Info(out, "GitHub : (unavailable)")
	} else if len(report.Aliases) > 0 {
		terminal.Info(out, "GitHub : %s (%s)", report.Login, strings.Join(report.Aliases, ", "))
	} else {
		terminal.Info(out, "GitHub : %s", report.Login)
	}
	if len(report.Aliases) > 1 && report.Alias != "" {
		terminal.Info(out, "Profile : %s", report.Alias)
	}
	if !report.Git.Available {
		terminal.Info(out, "Git     : (unavailable)")
	} else {
		if identity.Name == "" {
			identity.Name = "(unset)"
		}
		if identity.Email == "" {
			identity.Email = "(unset)"
		}
		terminal.Info(out, "Git     : %s <%s> [%s]", identity.Name, identity.Email, scope)
	}
	if report.IdentityMatched != nil && !*report.IdentityMatched {
		terminal.Warn(out, "Git identity differs from %s; run gha use %s", report.Alias, report.Alias)
	}
	if !report.InRepository {
		terminal.Info(out, "Repo    : (not a git repository)")
		return nil
	}
	if report.Repository == "" {
		report.Repository = "(unknown)"
	}
	terminal.Info(out, "Repo    : %s", report.Repository)
	if report.Branch != "" {
		terminal.Info(out, "Branch  : %s", report.Branch)
	}
	if report.Remote == "" {
		terminal.Info(out, "Remote  : (no origin)")
	} else if info, err := remote.Parse(report.Remote); err == nil {
		terminal.Info(out, "Remote  : %s/%s (%s)", info.Owner, info.Repo, info.Protocol)
		terminal.Info(out, "URL     : %s", report.Remote)
	} else {
		terminal.Info(out, "Remote  : %s", report.Remote)
	}
	return nil
}
