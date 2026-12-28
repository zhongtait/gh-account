package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/git"
	"github.com/zhongtait/gh-account/internal/terminal"
)

func (app *application) newSyncCmd() *cobra.Command {
	var flagGlobal bool
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Sync git identity from the active GitHub login",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := app.requireInitialized(); err != nil {
				return err
			}

			ctx := commandContext(cmd)
			login, hostname, err := app.currentGitHubIdentity(ctx)
			if err != nil {
				return fmt.Errorf("unable to detect active GitHub login: %w", err)
			}

			file, err := app.deps.Store.LoadAccounts()
			if err != nil {
				return err
			}

			aliases := matchingAliases(file.Accounts, login, hostname)
			if len(aliases) == 0 {
				return fmt.Errorf("no configured account matches active login %q; run gha add", login)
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

			alias, err := app.resolveAlias(aliases, scope)
			if err != nil {
				return err
			}
			if alias == "" {
				return fmt.Errorf("%w match %s/%s (%s); run gha use <alias>", ErrAmbiguousAccount, hostname, login, strings.Join(aliases, ", "))
			}
			account := file.Accounts[alias]
			if err := app.deps.Git.SetIdentity(ctx, scope, git.Identity{Name: account.GitName, Email: account.Email}); err != nil {
				return err
			}

			terminal.Success(app.deps.Stdout, "Synced git identity from %s (%s)", alias, login)
			report := currentReport{Login: login, Host: hostname, Authenticated: true, Alias: alias, Aliases: []string{alias}}
			return app.showIdentity(ctx, report, account, scope, false)
		},
	}

	cmd.Flags().BoolVar(&flagGlobal, "global", false, "write git identity to global config")
	return cmd
}
