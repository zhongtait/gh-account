package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/remote"
	"github.com/zhongtait/gh-account/internal/terminal"
)

func (app *application) newRemoteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remote",
		Short: "Show origin remote details for the current repository",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := commandContext(cmd)
			isRepo, err := app.deps.Git.IsRepo(ctx)
			if err != nil {
				return err
			}
			if !isRepo {
				return fmt.Errorf("not inside a git repository")
			}

			url, err := app.deps.Git.GetRemoteURL(ctx, "origin")
			if err != nil {
				return fmt.Errorf("origin remote not found")
			}

			info, err := remote.Parse(url)
			if err != nil {
				terminal.Info(app.deps.Stdout, "URL: %s", url)
				return nil
			}

			fmt.Fprintln(app.deps.Stdout, terminal.Bold("Remote"))
			terminal.Info(app.deps.Stdout, "Name     : origin")
			terminal.Info(app.deps.Stdout, "Owner    : %s", info.Owner)
			terminal.Info(app.deps.Stdout, "Repo     : %s", info.Repo)
			terminal.Info(app.deps.Stdout, "Protocol : %s", info.Protocol)
			terminal.Info(app.deps.Stdout, "Host     : %s", info.Host)
			terminal.Info(app.deps.Stdout, "URL      : %s", info.Raw)
			return nil
		},
	}
}
