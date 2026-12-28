package cmd

import (
	"bufio"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/config"
	"github.com/zhongtait/gh-account/internal/git"
	"github.com/zhongtait/gh-account/internal/github"
	"github.com/zhongtait/gh-account/internal/remote"
	"github.com/zhongtait/gh-account/internal/terminal"
)

func (app *application) newAutoCmd() *cobra.Command {
	var (
		alias    string
		login    string
		gitName  string
		email    string
		protocol string
	)

	cmd := &cobra.Command{
		Use:   "auto [flags]",
		Short: "Automatically sync identity from the current GitHub repository",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := app.requireInitialized(); err != nil {
				return err
			}

			ctx := commandContext(cmd)
			var cwd string
			if wd, err := commandGetwd(); err == nil {
				cwd = wd
			}

			remoteURL, err := app.deps.Git.GetRemoteURL(ctx, "origin")
			if err != nil {
				// No origin remote: fall back to an explicit --alias or a
				// configured directory binding so `gha auto` still selects an
				// account for a workspace that has no remote yet.
				if alias != "" {
					return app.runUseForAuto(cmd, alias)
				}
				if boundAlias, _, found, matchErr := app.deps.Store.MatchDirectory(cwd); matchErr == nil && found {
					terminal.Info(app.deps.Stdout, "No origin remote; using directory binding for %s", terminal.Bold(boundAlias))
					return app.runUseForAuto(cmd, boundAlias)
				}
				return fmt.Errorf("unable to read origin remote: %w", err)
			}
			info, err := remote.Parse(remoteURL)
			if err != nil {
				return fmt.Errorf("origin is not a supported GitHub remote: %w", err)
			}

			accountAlias, account, found, err := app.accountForRemote(info, alias)
			if err != nil {
				return err
			}
			if !found {
				// A directory binding is an explicit per-workspace choice, so
				// let it win over the manual-entry prompt when the remote
				// owner has no configured profile.
				if boundAlias, _, matched, matchErr := app.deps.Store.MatchDirectory(cwd); matchErr == nil && matched {
					accountAlias = boundAlias
					if bound, accErr := app.deps.Store.GetAccount(boundAlias); accErr == nil {
						account = bound
						found = true
					}
				}
			}
			loggedIn := false
			if found {
				checker, ok := app.deps.GitHub.(github.CredentialChecker)
				if ok {
					loggedIn, err = checker.HasCredential(ctx, account.Login, account.Hostname)
					if err != nil {
						return fmt.Errorf("check local GitHub credential: %w", err)
					}
				}
			}

			if !found || !loggedIn {
				if found {
					terminal.Warn(app.deps.Stdout, "No local OAuth credential for %s/%s; enter account details manually", info.Host, info.Owner)
				} else {
					terminal.Warn(app.deps.Stdout, "No configured account matches %s/%s; enter account details manually", info.Host, info.Owner)
				}
				reader := bufio.NewReader(app.deps.Stdin)
				choice, err := app.promptAutoChoice(reader)
				if err != nil {
					return err
				}
				if choice == "1" {
					accountAlias, err = app.runLoginForAuto(cmd, info, reader)
					if err != nil {
						return err
					}
					return app.runUseForAuto(cmd, accountAlias)
				}
				if choice != "2" {
					return fmt.Errorf("invalid choice %q; expected 1 or 2", choice)
				}
				accountAlias, account, err = app.promptAutoAccount(reader, info, accountAlias, account, alias, login, gitName, email, protocol)
				if err != nil {
					return err
				}
				if err := app.deps.Store.UpsertAccount(accountAlias, account); err != nil {
					return err
				}
				terminal.Success(app.deps.Stdout, "Saved account %s", terminal.Bold(accountAlias))
			}

			return app.runUseForAuto(cmd, accountAlias)
		},
	}

	cmd.Flags().StringVar(&alias, "alias", "", "account alias for manual account setup")
	cmd.Flags().StringVar(&login, "login", "", "GitHub login for manual account setup")
	cmd.Flags().StringVar(&gitName, "git-name", "", "git user.name for manual account setup")
	cmd.Flags().StringVar(&email, "email", "", "git user.email for manual account setup")
	cmd.Flags().StringVar(&protocol, "protocol", "", "git protocol for manual account setup (https|ssh)")
	return cmd
}

func (app *application) promptAutoChoice(reader *bufio.Reader) (string, error) {
	fmt.Fprintln(app.deps.Stdout, "1) Login with GitHub OAuth (gha login)")
	fmt.Fprintln(app.deps.Stdout, "2) Enter account details manually")
	fmt.Fprint(app.deps.Stdout, "Choose [1/2]: ")
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", err
	}
	choice := strings.TrimSpace(line)
	if choice == "" {
		choice = "1"
	}
	return choice, nil
}

func (app *application) runLoginForAuto(cmd *cobra.Command, info remote.Info, reader *bufio.Reader) (string, error) {
	previousStdin := app.deps.Stdin
	app.deps.Stdin = reader
	defer func() { app.deps.Stdin = previousStdin }()
	loginCmd := app.newLoginCmd()
	loginCmd.SetContext(commandContext(cmd))
	loginCmd.SetIn(reader)
	loginCmd.SetOut(app.deps.Stdout)
	loginCmd.SetErr(app.deps.Stderr)
	_ = loginCmd.Flags().Set("hostname", info.Host)
	if protocol := remote.AccountProtocol(info.Protocol); protocol != "" {
		_ = loginCmd.Flags().Set("protocol", protocol)
	}
	if err := loginCmd.RunE(loginCmd, nil); err != nil {
		return "", err
	}

	login, hostname, err := app.currentGitHubIdentity(commandContext(cmd))
	if err != nil {
		return "", fmt.Errorf("login succeeded but active GitHub account is unavailable: %w", err)
	}
	return app.savedLoginAlias(login, hostname, suggestAlias(login))
}

func (app *application) accountForRemote(info remote.Info, preferredAlias string) (string, config.Account, bool, error) {
	file, err := app.deps.Store.LoadAccounts()
	if err != nil {
		return "", config.Account{}, false, err
	}
	if preferredAlias != "" {
		if candidate, ok := file.Accounts[preferredAlias]; ok && sameGitHubAccount(info.Owner, info.Host, candidate.Login, candidate.Hostname) {
			return preferredAlias, candidate, true, nil
		}
	}
	aliases := matchingAliases(file.Accounts, info.Owner, info.Host)
	switch len(aliases) {
	case 0:
		return "", config.Account{}, false, nil
	case 1:
		return aliases[0], file.Accounts[aliases[0]], true, nil
	default:
		alias, err := app.resolveAlias(aliases, git.ScopeLocal)
		if err != nil {
			return "", config.Account{}, false, err
		}
		if alias != "" {
			return alias, file.Accounts[alias], true, nil
		}
		return "", config.Account{}, false, fmt.Errorf("%w match %s/%s; use --alias to specify one", ErrAmbiguousAccount, info.Host, info.Owner)
	}
}

func (app *application) promptAutoAccount(reader *bufio.Reader, info remote.Info, existingAlias string, existing config.Account, aliasFlag, loginFlag, gitNameFlag, emailFlag, protocolFlag string) (string, config.Account, error) {
	loginDefault := info.Owner
	if existing.Login != "" {
		loginDefault = existing.Login
	}
	login := loginFlag
	if login == "" {
		login = app.promptWithDefault(reader, "GitHub Login", loginDefault)
	}
	if strings.TrimSpace(login) == "" {
		return "", config.Account{}, fmt.Errorf("GitHub login is required")
	}

	aliasDefault := existingAlias
	if aliasDefault == "" {
		aliasDefault = suggestAlias(login)
	}
	accountAlias := aliasFlag
	if accountAlias == "" {
		accountAlias = app.promptWithDefault(reader, "Alias", aliasDefault)
	}
	if strings.TrimSpace(accountAlias) == "" {
		return "", config.Account{}, fmt.Errorf("alias is required")
	}

	gitNameDefault := login
	if existing.GitName != "" {
		gitNameDefault = existing.GitName
	}
	gitName := gitNameFlag
	if gitName == "" {
		gitName = app.promptWithDefault(reader, "Git Name", gitNameDefault)
	}

	email := emailFlag
	if email == "" && existing.Email != "" {
		email = existing.Email
	}
	if email == "" {
		email = app.promptWithDefault(reader, "Email", "")
	}

	protocolDefault := remote.AccountProtocol(info.Protocol)
	if existing.Protocol != "" {
		protocolDefault = existing.Protocol
	}
	if protocolDefault == "" {
		protocolDefault = "https"
	}
	protocol := protocolFlag
	if protocol == "" {
		protocol = app.promptWithDefault(reader, "Protocol [https/ssh]", protocolDefault)
	}
	if normalized := remote.AccountProtocol(protocol); normalized != "" {
		protocol = normalized
	}

	return accountAlias, config.Account{
		Login:    strings.TrimSpace(login),
		Hostname: info.Host,
		GitName:  strings.TrimSpace(gitName),
		Email:    strings.TrimSpace(email),
		Protocol: strings.TrimSpace(protocol),
	}, nil
}

func (app *application) promptWithDefault(reader *bufio.Reader, label, defaultValue string) string {
	if defaultValue == "" {
		fmt.Fprintf(app.deps.Stdout, "%s: ", label)
	} else {
		fmt.Fprintf(app.deps.Stdout, "%s [%s]: ", label, defaultValue)
	}
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return ""
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return defaultValue
	}
	return line
}

func (app *application) runUseForAuto(cmd *cobra.Command, alias string) error {
	useCmd := app.useCommand(true)
	useCmd.SetContext(commandContext(cmd))
	useCmd.SetOut(app.deps.Stdout)
	useCmd.SetErr(app.deps.Stderr)
	return useCmd.RunE(useCmd, []string{alias})
}
