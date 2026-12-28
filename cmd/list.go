package cmd

import (
	"encoding/json"
	"fmt"
	"sort"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/terminal"
)

type accountRow struct {
	Alias         string `json:"alias"`
	Login         string `json:"login"`
	Host          string `json:"hostname"`
	Name          string `json:"git_name"`
	Email         string `json:"email"`
	Protocol      string `json:"protocol"`
	Authenticated bool   `json:"authenticated"`
	Active        bool   `json:"active"`
}

func (app *application) newListCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List configured accounts",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := app.requireInitialized(); err != nil {
				return err
			}

			file, err := app.deps.Store.LoadAccounts()
			if err != nil {
				return err
			}
			if len(file.Accounts) == 0 {
				if asJSON {
					return json.NewEncoder(app.deps.Stdout).Encode([]accountRow{})
				}
				terminal.Info(app.deps.Stdout, "No accounts configured. Run %s", terminal.Bold("gha add"))
				return nil
			}

			// Load and decrypt auth.yaml once. Calling Store.GetCredential for
			// every account would reread and decrypt the complete credential file
			// for each row in the table.
			auth, err := app.deps.Store.LoadAuth()
			if err != nil {
				return fmt.Errorf("load auth: %w", err)
			}
			credentialKeys := loadedCredentialKeys(auth)

			activeAlias := app.activeProfile(commandContext(cmd), auth, file.Accounts)

			aliases := make([]string, 0, len(file.Accounts))
			for alias := range file.Accounts {
				aliases = append(aliases, alias)
			}
			sort.Strings(aliases)

			rows := make([]accountRow, 0, len(aliases))
			for _, alias := range aliases {
				account := file.Accounts[alias]
				_, found := credentialKeys[credentialIdentityKey(account.Login, account.Hostname)]
				rows = append(rows, accountRow{
					Alias: alias, Login: account.Login, Host: account.Hostname,
					Name: account.GitName, Email: account.Email, Protocol: account.Protocol,
					Authenticated: found, Active: alias == activeAlias,
				})
			}
			if asJSON {
				return json.NewEncoder(app.deps.Stdout).Encode(rows)
			}
			w := tabwriter.NewWriter(app.deps.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "ALIAS\tLOGIN\tEMAIL\tPROTOCOL\tAUTH\tACTIVE")
			for _, row := range rows {
				mark, status := "", "no token"
				if row.Active {
					mark = "*"
				}
				if row.Authenticated {
					status = "logged in"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", row.Alias, row.Login, row.Email, row.Protocol, status, mark)
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "write machine-readable JSON")
	return cmd
}
