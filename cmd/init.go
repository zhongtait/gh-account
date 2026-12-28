package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/terminal"
	"github.com/zhongtait/gh-account/internal/utils"
)

func (app *application) newInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Initialize gha configuration",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := app.deps.Store.EnsureInitialized(); err != nil {
				return err
			}
			terminal.Success(app.deps.Stdout, "Initialized config directory: %s", app.deps.Store.Dir)
			terminal.Info(app.deps.Stdout, "Accounts file: %s", utils.AccountsPath(app.deps.Store.Dir))
			terminal.Info(app.deps.Stdout, "Config file: %s", utils.ConfigPath(app.deps.Store.Dir))
			fmt.Fprintln(app.deps.Stdout)
			terminal.Info(app.deps.Stdout, "Next: add an account with %s", terminal.Bold("gha add"))
			return nil
		},
	}
}
