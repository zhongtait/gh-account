package cmd

import (
	"encoding/json"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/github"
	"github.com/zhongtait/gh-account/internal/terminal"
)

func (app *application) newStatusCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the active GitHub OAuth account",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := app.requireInitialized(); err != nil {
				return err
			}
			if asJSON {
				ctx := commandContext(cmd)
				var login, host string
				var err error
				if client, ok := app.deps.GitHub.(github.IdentityClient); ok {
					login, host, err = client.CurrentIdentity(ctx)
				} else {
					login, err = app.deps.GitHub.CurrentLogin(ctx)
					host = "github.com"
				}
				result := struct {
					Login         string `json:"login"`
					Host          string `json:"hostname"`
					Authenticated bool   `json:"authenticated"`
				}{login, host, err == nil && login != ""}
				if writeErr := json.NewEncoder(app.deps.Stdout).Encode(result); writeErr != nil {
					return writeErr
				}
				return err
			}
			status, err := app.deps.GitHub.Status(commandContext(cmd))
			if err != nil {
				return err
			}
			terminal.Info(app.deps.Stdout, "%s", status)
			terminal.Info(app.deps.Stdout, "Run %s to inspect token scopes and permissions", terminal.Bold("gha token --check"))
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "write machine-readable JSON")
	return cmd
}
