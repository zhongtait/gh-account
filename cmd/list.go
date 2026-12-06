package cmd

import (
	"fmt"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/config"
	"github.com/zhongtait/gh-account/internal/terminal"
	"github.com/zhongtait/gh-account/internal/utils"
)

func newListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List configured accounts",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireInitialized(); err != nil {
				return err
			}

			file, err := deps.Store.LoadAccounts()
			if err != nil {
				return err
			}
			if len(file.Accounts) == 0 {
				terminal.Info(deps.Stdout, "No accounts configured. Run %s", terminal.Bold("gha add"))
				return nil
			}

			// Load and decrypt auth.yaml once. Calling Store.GetCredential for
			// every account would reread and decrypt the complete credential file
			// for each row in the table.
			auth, authErr := deps.Store.LoadAuth()
			credentialKeys := loadedCredentialKeys(auth)

			activeLogin, activeHostname, _ := currentGitHubIdentity(commandContext(cmd))

			aliases := make([]string, 0, len(file.Accounts))
			for alias := range file.Accounts {
				aliases = append(aliases, alias)
			}
			sort.Strings(aliases)

			w := tabwriter.NewWriter(deps.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "ALIAS\tLOGIN\tEMAIL\tPROTOCOL\tAUTH\tACTIVE")
			for _, alias := range aliases {
				account := file.Accounts[alias]
				active := ""
				if activeLogin != "" && sameGitHubAccount(activeLogin, activeHostname, account.Login, account.Hostname) {
					active = "*"
				}
				authStatus := "no token"
				if authErr == nil {
					if _, found := credentialKeys[credentialIdentityKey(account.Login, account.Hostname)]; found {
						authStatus = "logged in"
					}
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", alias, account.Login, account.Email, account.Protocol, authStatus, active)
			}
			return w.Flush()
		},
	}
}

func loadedCredentialKeys(auth config.AuthFile) map[string]struct{} {
	keys := make(map[string]struct{}, len(auth.Credentials))
	for _, credential := range auth.Credentials {
		if strings.TrimSpace(credential.AccessToken) == "" {
			continue
		}
		keys[credentialIdentityKey(credential.Login, credential.Hostname)] = struct{}{}
	}
	return keys
}

func credentialIdentityKey(login, hostname string) string {
	return strings.ToLower(strings.TrimSpace(login)) + "\x00" + utils.NormalizeHostname(hostname)
}
