package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/config"
	"github.com/zhongtait/gh-account/internal/git"
	"github.com/zhongtait/gh-account/internal/github"
	"github.com/zhongtait/gh-account/internal/remote"
	"github.com/zhongtait/gh-account/internal/terminal"
)

func (app *application) newUseCmd() *cobra.Command {
	return app.useCommand(false)
}

func (app *application) useCommand(allowManual bool) *cobra.Command {
	var dryRun, gitOnly, flagGlobal, flagUpdateRemote bool
	cmd := &cobra.Command{
		Use:               "use [alias|-]",
		Aliases:           []string{"switch"},
		Short:             "Switch GitHub account and sync git identity",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: app.completeAccountAliases,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := app.requireInitialized(); err != nil {
				return err
			}

			ctx := commandContext(cmd)
			alias := ""
			if len(args) == 1 {
				alias = args[0]
			} else {
				var err error
				alias, err = app.promptSelectAccount(ctx)
				if err != nil {
					return err
				}
				if alias == "" {
					return nil
				}
			}
			previous := len(args) == 1 && alias == "-"
			if previous {
				resolved, err := app.previousAlias()
				if err != nil {
					return err
				}
				alias = resolved
			}
			account, err := app.deps.Store.GetAccount(alias)
			if err != nil {
				return err
			}

			cfg, err := app.deps.Store.LoadConfig()
			if err != nil {
				return err
			}

			scope, err := resolveScope(cfg, flagGlobal)
			if err != nil {
				return err
			}

			if scope == git.ScopeLocal {
				isRepo, err := app.deps.Git.IsRepo(ctx)
				if err != nil {
					return err
				}
				if !isRepo {
					return fmt.Errorf("not inside a git repository; use --global or run inside a repo")
				}
			}

			updateRemote := flagUpdateRemote || cfg.UpdateRemote
			if dryRun {
				return app.previewUse(ctx, alias, account, scope, gitOnly, updateRemote)
			}
			apply := func() error { return app.applyGitProfile(ctx, scope, alias, account) }
			if gitOnly {
				err = apply()
			} else {
				err = app.switchAndApply(ctx, alias, account, previous, apply)
				if allowManual && errors.Is(err, github.ErrNoCredential) {
					terminal.Warn(app.deps.Stdout, "No OAuth login for %s; applying Git profile only", alias)
					err = apply()
				} else if err == nil {
					terminal.Success(app.deps.Stdout, "Switched GitHub account to %s", account.Login)
				}
			}
			if err != nil {
				return err
			}
			if _, ok := app.deps.Git.(git.CredentialClient); ok {
				terminal.Success(app.deps.Stdout, "Configured Git credentials for %s", account.Login)
			}
			terminal.Success(app.deps.Stdout, "Updated git identity (%s): %s <%s>", scope, account.GitName, account.Email)

			if updateRemote {
				if err := app.updateOriginRemote(ctx, account); err != nil {
					terminal.Warn(app.deps.Stdout, "remote update skipped: %v", err)
				}
			}

			if gitOnly {
				return app.printCurrentSummary(cmd, "", config.Account{}, scope)
			}
			return app.printCurrentSummary(cmd, alias, account, scope)
		},
	}

	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "preview changes without writing configuration")
	cmd.Flags().BoolVar(&gitOnly, "git-only", false, "apply Git identity and credential binding without switching OAuth login")
	cmd.Flags().BoolVar(&flagGlobal, "global", false, "write git identity to global config")
	cmd.Flags().BoolVar(&flagUpdateRemote, "update-remote", false, "rewrite origin remote owner to the account login")
	return cmd
}

func (app *application) previousAlias() (string, error) {
	auth, err := app.deps.Store.LoadAuth()
	if err != nil {
		return "", err
	}
	credential, ok := auth.Credentials[auth.Previous]
	if !ok || auth.Previous == "" || strings.TrimSpace(credential.AccessToken) == "" {
		return "", errors.New("no previous account available; run gha use <alias>")
	}
	if auth.PreviousAlias == "" {
		return app.savedLoginAlias(credential.Login, credential.Hostname, "")
	}
	account, err := app.deps.Store.GetAccount(auth.PreviousAlias)
	if err != nil {
		return "", err
	}
	if !sameGitHubAccount(credential.Login, credential.Hostname, account.Login, account.Hostname) {
		return "", errors.New("previous profile changed; run gha use <alias>")
	}
	return auth.PreviousAlias, nil
}

func (app *application) previewUse(ctx context.Context, alias string, account config.Account, scope git.Scope, gitOnly, updateRemote bool) error {
	identity, err := app.deps.Git.GetIdentity(ctx, scope)
	if err != nil {
		return err
	}
	out := app.deps.Stdout
	fmt.Fprintf(out, "Dry run: %s [%s]\n", alias, scope)
	if !gitOnly {
		var login, host string
		if client, ok := app.deps.GitHub.(*github.OAuthClient); ok {
			auth, err := client.Store.LoadAuth()
			if err != nil {
				return err
			}
			if _, err := github.SelectionKey(auth, account.Login, account.Hostname); err != nil {
				return err
			}
			login, host, _ = github.LocalIdentityFromAuth(auth)
		} else {
			if err := app.requireAccountCredential(ctx, account); err != nil {
				return err
			}
			login, host, _ = app.currentGitHubIdentity(ctx)
		}
		current := "(none)"
		if login != "" {
			current = host + "/" + login
		}
		fmt.Fprintf(out, "GitHub: %s -> %s/%s\n", current, account.Hostname, account.Login)
	}
	fmt.Fprintf(out, "user.name: %q -> %q\nuser.email: %q -> %q\nHTTPS binding: %s\n", identity.Name, account.GitName, identity.Email, account.Email, credentialAccountKey(account))
	if updateRemote {
		old, next, err := app.originChange(ctx, account)
		if err != nil {
			terminal.Warn(out, "remote update skipped: origin unavailable or unsupported")
		} else {
			fmt.Fprintf(out, "origin: %s -> %s\n", displayRemote(old), displayRemote(next))
		}
	}
	return nil
}

func (app *application) switchAndApply(ctx context.Context, alias string, account config.Account, previous bool, apply func() error) error {
	if client, ok := app.deps.GitHub.(*github.OAuthClient); ok {
		return client.SwitchAndApply(account.Login, account.Hostname, alias, previous, apply)
	}
	var err error
	if client, ok := app.deps.GitHub.(github.HostClient); ok {
		err = client.SwitchUserAtHost(ctx, account.Login, account.Hostname)
	} else {
		err = app.deps.GitHub.SwitchUser(ctx, account.Login)
	}
	if err != nil {
		return fmt.Errorf("switch GitHub account: %w", err)
	}
	return apply()
}

func (app *application) applyGitProfile(ctx context.Context, scope git.Scope, alias string, account config.Account) error {
	identity := git.Identity{Name: account.GitName, Email: account.Email}
	if client, ok := app.deps.Git.(accountConfigurator); ok {
		return app.setGitAccount(ctx, client, scope, alias, account, identity)
	}
	terminal.Warn(app.deps.Stdout, "Git credential helper integration is unavailable")
	return app.deps.Git.SetIdentity(ctx, scope, identity)
}

func (app *application) setGitAccount(ctx context.Context, client accountConfigurator, scope git.Scope, alias string, account config.Account, identity git.Identity) error {
	helper := credentialHelperCommand(app.deps.Store, account)
	key := credentialAccountKey(account)
	if native, ok := client.(*git.NativeClient); ok {
		return native.SetAccount(scope, helper, key, alias, identity)
	}
	if combined, ok := client.(git.AccountConfigClient); ok {
		return combined.SetAccountConfig(ctx, scope, identity, helper, key)
	}
	if err := client.SetCredentialHelper(ctx, scope, helper, key); err != nil {
		return fmt.Errorf("configure Git credentials: %w", err)
	}
	return client.SetIdentity(ctx, scope, identity)
}

func resolveScope(cfg config.ConfigFile, flagGlobal bool) (git.Scope, error) {
	if flagGlobal {
		return git.ScopeGlobal, nil
	}
	return git.ParseScope(cfg.DefaultScope, git.ScopeLocal)
}

func (app *application) originChange(ctx context.Context, account config.Account) (string, string, error) {
	repo, err := app.deps.Git.IsRepo(ctx)
	if err != nil {
		return "", "", err
	}
	if !repo {
		return "", "", errors.New("not inside a git repository")
	}
	current, err := app.deps.Git.GetRemoteURL(ctx, "origin")
	if err != nil {
		return "", "", err
	}
	next, err := remote.Rewrite(current, account.Login, account.Protocol)
	return current, next, err
}

func (app *application) updateOriginRemote(ctx context.Context, account config.Account) error {
	currentURL, nextURL, err := app.originChange(ctx, account)
	if err != nil {
		return err
	}
	if nextURL == currentURL {
		terminal.Info(app.deps.Stdout, "Remote already points to %s", nextURL)
		return nil
	}
	if err := app.deps.Git.SetRemoteURL(ctx, "origin", nextURL); err != nil {
		return err
	}
	terminal.Success(app.deps.Stdout, "Updated origin remote: %s", nextURL)
	return nil
}

func (app *application) promptSelectAccount(ctx context.Context) (string, error) {
	file, err := app.deps.Store.LoadAccounts()
	if err != nil {
		return "", err
	}
	if len(file.Accounts) == 0 {
		terminal.Info(app.deps.Stdout, "No accounts configured. Run %s", terminal.Bold("gha add"))
		return "", nil
	}

	aliases := make([]string, 0, len(file.Accounts))
	for a := range file.Accounts {
		aliases = append(aliases, a)
	}
	sort.Strings(aliases)

	auth, _ := app.deps.Store.LoadAuth()
	activeAlias := app.activeProfile(ctx, auth, file.Accounts)

	fmt.Fprintln(app.deps.Stdout, terminal.Bold("Available accounts:"))
	for i, a := range aliases {
		acc := file.Accounts[a]
		activeMark := ""
		if a == activeAlias {
			activeMark = " *"
		}
		fmt.Fprintf(app.deps.Stdout, "  %d) %s (%s <%s>)%s\n", i+1, a, acc.GitName, acc.Email, activeMark)
	}

	fmt.Fprintf(app.deps.Stdout, "Choose [1-%d]: ", len(aliases))
	reader := bufio.NewReader(app.deps.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", nil
	}
	input := strings.TrimSpace(line)
	if input == "" {
		return "", nil
	}

	if idx, convErr := strconv.Atoi(input); convErr == nil {
		if idx >= 1 && idx <= len(aliases) {
			return aliases[idx-1], nil
		}
		return "", fmt.Errorf("invalid selection %q; number out of range", input)
	}

	if _, ok := file.Accounts[input]; ok {
		return input, nil
	}

	return "", fmt.Errorf("invalid selection %q; account not found", input)
}
