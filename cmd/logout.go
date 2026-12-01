package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/github"
	"github.com/zhongtait/gh-account/internal/terminal"
	"github.com/zhongtait/gh-account/internal/utils"
)

func newLogoutCmd() *cobra.Command {
	var hostname string
	var all bool

	cmd := &cobra.Command{
		Use:   "logout [alias]",
		Short: "Log out a locally stored GitHub OAuth account",
		Long: "Remove a locally stored GitHub OAuth credential.\n\n" +
			"With an alias, remove that account's credential. Without an alias, remove\n" +
			"only the active credential for --hostname. Use --all to remove every\n" +
			"stored credential for --hostname.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeAccountAliases,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := commandContext(cmd)
			hostname = utils.NormalizeHostname(hostname)

			if all {
				if len(args) == 1 {
					return errors.New("--all cannot be combined with an account alias")
				}
				client, ok := deps.GitHub.(github.LogoutAllClient)
				if !ok {
					return errors.New("logging out all accounts is not supported by this GitHub client")
				}
				removed, err := client.LogoutAll(ctx, hostname)
				if err != nil {
					return fmt.Errorf("failed to logout: %w", err)
				}
				terminal.Success(deps.Stdout, "Removed %d local OAuth credential(s) for %s", removed, hostname)
				return nil
			}

			loginName := ""
			alias := ""
			if len(args) == 1 {
				alias = strings.TrimSpace(args[0])
				if err := requireInitialized(); err != nil {
					return err
				}
				account, err := deps.Store.GetAccount(alias)
				if err != nil {
					return err
				}
				loginName = account.Login
				if !cmd.Flags().Changed("hostname") && account.Hostname != "" {
					hostname = account.Hostname
				}
			}

			if err := deps.GitHub.Logout(ctx, loginName, hostname); err != nil {
				if loginName != "" {
					return fmt.Errorf("failed to logout %s: %w", loginName, err)
				}
				return fmt.Errorf("failed to logout: %w", err)
			}

			if alias != "" {
				terminal.Success(deps.Stdout, "Removed local OAuth credential for %s (%s)", alias, loginName)
			} else {
				terminal.Success(deps.Stdout, "Removed local active OAuth credential for %s", hostname)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&hostname, "hostname", "github.com", "GitHub hostname")
	cmd.Flags().BoolVar(&all, "all", false, "remove every stored credential for --hostname")
	return cmd
}
