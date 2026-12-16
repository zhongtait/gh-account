package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/config"
	"github.com/zhongtait/gh-account/internal/ghman"
)

var (
	ghLookPath   = exec.LookPath
	ghExec       = runSystemGH
	ghEnsure     = ensureGH
	ghNewManager = func(configDir string, stdout, stderr io.Writer) *ghman.Manager {
		return ghman.NewManager(configDir, stdout, stderr)
	}
)

func ghManager() *ghman.Manager {
	configDir := ""
	if deps.Store != nil {
		configDir = deps.Store.Dir
	}
	if configDir == "" {
		if dir, err := commandConfigDir(); err == nil {
			configDir = dir
		}
	}
	// Progress messages go to stderr so they never mix with the stdout of the
	// gh command being run (for example "gha api /user | jq").
	m := ghNewManager(configDir, deps.Stderr, deps.Stderr)
	m.LookPath = ghLookPath
	return m
}

func ensureGH(ctx context.Context) (string, error) {
	m := ghManager()
	return m.EnsureGH(ctx)
}

func runSystemGH(ctx context.Context, binary string, stdin io.Reader, stdout, stderr io.Writer, extraEnv []string, args ...string) error {
	if binary == "" {
		binary = "gh"
	}
	command := exec.CommandContext(ctx, binary, args...)
	command.Stdin = stdin
	command.Stdout = stdout
	command.Stderr = stderr
	if len(extraEnv) > 0 {
		command.Env = append(os.Environ(), extraEnv...)
	}
	return delegatedExitError(command.Run())
}

func newGHCmd() *cobra.Command {
	var flagAccount string

	cmd := &cobra.Command{
		Use:                "gh [flags] <command> [args...]",
		Short:              "Run GitHub CLI (gh) commands with account integration",
		DisableFlagParsing: true,
		SilenceUsage:       true,
		SilenceErrors:      true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
				return cmd.Help()
			}

			accountAlias, ghArgs, err := extractAccountFlag(args)
			if err != nil {
				return err
			}

			if len(ghArgs) > 0 {
				switch ghArgs[0] {
				case "install":
					_, err := ghManager().Install(commandContext(cmd))
					return err
				case "path":
					m := ghManager()
					path, isManaged, err := m.FindGH()
					if err != nil {
						return err
					}
					source := "system"
					if isManaged {
						source = "managed"
					}
					fmt.Fprintf(deps.Stdout, "%s (%s)\n", path, source)
					return nil
				}
			}

			ghBin, err := ghEnsure(commandContext(cmd))
			if err != nil {
				return fmt.Errorf("ensure GitHub CLI (gh): %w", err)
			}

			if len(ghArgs) == 0 {
				return ghExec(commandContext(cmd), ghBin, deps.Stdin, deps.Stdout, deps.Stderr, nil)
			}

			var extraEnv []string
			if err := requireInitialized(); err == nil {
				accountsFile, err := deps.Store.LoadAccounts()
				if err != nil {
					return err
				}

				var targetAccount config.Account
				var token string
				var foundAccount bool

				if accountAlias != "" {
					acc, exists := accountsFile.Accounts[accountAlias]
					if !exists {
						return fmt.Errorf("account %q not found", accountAlias)
					}
					targetAccount = acc
					foundAccount = true

					cred, found, err := deps.Store.GetCredential(targetAccount.Hostname, targetAccount.Login)
					if err != nil {
						return err
					}
					if found {
						token = cred.AccessToken
					}
				} else {
					// The active gha credential is already available locally. Resolving
					// it through CurrentIdentity would make every gha gh invocation
					// depend on a network request to api.github.com before gh starts.
					auth, err := deps.Store.LoadAuth()
					if err != nil {
						return err
					}
					cred, exists := auth.Credentials[auth.Active]
					if exists && strings.TrimSpace(cred.AccessToken) != "" {
						for _, acc := range accountsFile.Accounts {
							if sameGitHubAccount(cred.Login, cred.Hostname, acc.Login, acc.Hostname) {
								targetAccount = acc
								token = cred.AccessToken
								foundAccount = true
								break
							}
						}
					}
				}

				if foundAccount && strings.TrimSpace(token) != "" {
					hostname := targetAccount.Hostname
					if strings.TrimSpace(hostname) == "" {
						hostname = "github.com"
					}
					tokenVar, tokenAliasVar := "GH_TOKEN", "GITHUB_TOKEN"
					// GitHub CLI uses separate token variables for Enterprise
					// Server. Enterprise Cloud hosts under ghe.com use GH_TOKEN.
					if hostname != "github.com" && !strings.HasSuffix(hostname, ".ghe.com") {
						tokenVar, tokenAliasVar = "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"
					}
					extraEnv = []string{
						tokenVar + "=" + token,
						tokenAliasVar + "=" + token,
						"GH_HOST=" + hostname,
					}
				} else if foundAccount && accountAlias != "" {
					return fmt.Errorf("account %q (%s) has no OAuth token; run gha login %s first", accountAlias, targetAccount.Login, accountAlias)
				}
			} else if accountAlias != "" {
				return err
			}

			return ghExec(commandContext(cmd), ghBin, deps.Stdin, deps.Stdout, deps.Stderr, extraEnv, ghArgs...)
		},
	}

	cmd.Flags().StringVarP(&flagAccount, "account", "a", "", "specify the account alias to use for this gh command")
	return cmd
}
