package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/config"
	"github.com/zhongtait/gh-account/internal/git"
	"github.com/zhongtait/gh-account/internal/github"
	"github.com/zhongtait/gh-account/internal/remote"
	"github.com/zhongtait/gh-account/internal/terminal"
)

// cloneGit is a variable to keep the command testable without changing the
// native Git client, which intentionally does not shell out to git.
var cloneGit = runGitClone

var (
	cloneSelectAccount  = selectCloneAccount
	cloneRun            = cloneWithAccount
	cloneDestinationFor = cloneDestination
	cloneLogin          = runLoginForClone
	cloneAccountByAlias = func(store *config.Store, alias string) (config.Account, error) { return store.GetAccount(alias) }
	cloneLocalGit       = func(destination string) cloneConfigurator { return git.NewNativeClient(destination) }
	cloneCustomDest     string
)

type cloneConfigurator interface {
	SetIdentity(context.Context, git.Scope, git.Identity) error
	SetCredentialHelper(context.Context, git.Scope, string, string) error
}

func newCloneCmd() *cobra.Command {
	var flagAccount string
	var flagDir string

	cmd := &cobra.Command{
		Use:   "clone <repository> [auto|use <account>]",
		Short: "Clone a GitHub repository with a selected account",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 && len(args) != 2 && len(args) != 3 {
				return errors.New("usage: gha clone <repository> [auto|use <account>]")
			}
			if len(args) == 2 && strings.ToLower(strings.TrimSpace(args[1])) != "auto" {
				return errors.New("the optional mode must be auto or use <account>")
			}
			if len(args) == 3 && strings.ToLower(strings.TrimSpace(args[1])) != "use" {
				return errors.New("the optional account selector must be: use <account>")
			}
			return nil
		},
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			if len(args) == 2 {
				return completeAccountAliases(cmd, args, toComplete)
			}
			return nil, cobra.ShellCompDirectiveDefault
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireInitialized(); err != nil {
				return err
			}

			ctx := commandContext(cmd)
			info, err := remote.Parse(args[0])
			if err != nil {
				return fmt.Errorf("repository is not a supported GitHub remote: %w", err)
			}

			alias := ""
			explicit := len(args) == 3
			if explicit {
				alias = strings.TrimSpace(args[2])
			}
			if flagAccount != "" {
				alias = strings.TrimSpace(flagAccount)
				explicit = true
			}
			if flagDir != "" {
				cloneCustomDest = strings.TrimSpace(flagDir)
				defer func() { cloneCustomDest = "" }()
			}

			alias, account, err := cloneSelectAccount(ctx, cmd, info, alias, explicit)
			if err != nil {
				return err
			}

			info = cloneRemoteForAccount(info, account)
			repoURL := args[0]
			if !strings.Contains(args[0], "://") && !strings.Contains(args[0], ":") {
				if built, err := remote.Build(info); err == nil {
					repoURL = built
				}
			}

			cloneErr := cloneRun(ctx, repoURL, info, account)
			if cloneErr != nil && !explicit && isHTTPRemote(info) && isCloneAuthFailure(cloneErr) {
				terminal.Warn(deps.Stdout, "Account %s cannot access this repository; starting GitHub login", alias)
				loginAlias, loginErr := cloneLogin(cmd, info)
				if loginErr != nil {
					return fmt.Errorf("%w; automatic login failed: %v", cloneErr, loginErr)
				}
				account, err = cloneAccountByAlias(deps.Store, loginAlias)
				if err != nil {
					return err
				}
				alias = loginAlias
				info = cloneRemoteForAccount(info, account)
				if !strings.Contains(args[0], "://") && !strings.Contains(args[0], ":") {
					if built, err := remote.Build(info); err == nil {
						repoURL = built
					}
				}
				cloneErr = cloneRun(ctx, repoURL, info, account)
			}
			if cloneErr != nil {
				return cloneErr
			}

			destination, err := cloneDestinationFor(args[0], info)
			if err != nil {
				return err
			}
			localGit := cloneLocalGit(destination)
			if err := localGit.SetIdentity(ctx, git.ScopeLocal, git.Identity{Name: account.GitName, Email: account.Email}); err != nil {
				return fmt.Errorf("configure cloned repository identity: %w", err)
			}
			if strings.EqualFold(info.Protocol, "https") || strings.EqualFold(info.Protocol, "http") {
				helper := credentialHelperCommand(deps.Store, account)
				if err := localGit.SetCredentialHelper(ctx, git.ScopeLocal, helper, credentialAccountKey(account)); err != nil {
					return fmt.Errorf("configure cloned repository credentials: %w", err)
				}
			}
			terminal.Success(deps.Stdout, "Cloned %s with account %s", args[0], terminal.Bold(alias))
			terminal.Info(deps.Stdout, "Local git identity: %s <%s>", account.GitName, account.Email)
			return nil
		},
	}

	cmd.Flags().StringVarP(&flagAccount, "account", "a", "", "specify account alias to clone with")
	cmd.Flags().StringVarP(&flagDir, "dir", "d", "", "directory to clone repository into")
	return cmd
}

func selectCloneAccount(ctx context.Context, cmd *cobra.Command, info remote.Info, preferredAlias string, explicit bool) (string, config.Account, error) {
	file, err := deps.Store.LoadAccounts()
	if err != nil {
		return "", config.Account{}, err
	}

	if explicit {
		account, ok := file.Accounts[preferredAlias]
		if !ok {
			return "", config.Account{}, fmt.Errorf("account %q not found", preferredAlias)
		}
		accountRemote := cloneRemoteForAccount(info, account)
		if !sameGitHubAccount(info.Owner, info.Host, account.Login, account.Hostname) && strings.EqualFold(accountRemote.Protocol, "https") {
			checker, ok := deps.GitHub.(github.CredentialChecker)
			if !ok {
				return "", config.Account{}, errors.New("GitHub credential checking is unavailable")
			}
			has, checkErr := checker.HasCredential(ctx, account.Login, account.Hostname)
			if checkErr != nil {
				return "", config.Account{}, fmt.Errorf("check account credential: %w", checkErr)
			}
			if !has {
				return "", config.Account{}, fmt.Errorf("account %q is not logged in; run gha login %s", preferredAlias, preferredAlias)
			}
		}
		if isHTTPRemote(accountRemote) {
			if err := requireAccountCredential(ctx, account); err != nil {
				return "", config.Account{}, fmt.Errorf("account %q cannot clone this repository: %w", preferredAlias, err)
			}
		}
		return preferredAlias, account, nil
	}

	var candidates []struct {
		alias   string
		account config.Account
	}
	checker, hasChecker := deps.GitHub.(github.CredentialChecker)
	activeLogin, activeHost, _ := currentGitHubIdentity(ctx)
	var activeAlias string
	var activeAccount config.Account
	for accountAlias, account := range file.Accounts {
		if !sameHost(info.Host, account.Hostname) {
			continue
		}
		if isHTTPRemote(cloneRemoteForAccount(info, account)) && hasChecker && !hasCredential(ctx, checker, account) {
			continue
		}
		if strings.EqualFold(info.Owner, account.Login) {
			return accountAlias, account, nil
		}
		candidates = append(candidates, struct {
			alias   string
			account config.Account
		}{accountAlias, account})
		if activeAlias == "" && sameGitHubAccount(activeLogin, activeHost, account.Login, account.Hostname) {
			activeAlias = accountAlias
			activeAccount = account
		}
	}
	if activeAlias != "" {
		return activeAlias, activeAccount, nil
	}
	if len(candidates) == 1 {
		return candidates[0].alias, candidates[0].account, nil
	}
	if len(candidates) > 1 {
		return "", config.Account{}, fmt.Errorf("multiple accounts match host %s; use: gha clone %s use <account>", info.Host, info.Raw)
	}

	loginAlias, loginErr := cloneLogin(cmd, info)
	if loginErr != nil {
		return "", config.Account{}, loginErr
	}
	account, err := deps.Store.GetAccount(loginAlias)
	if err != nil {
		return "", config.Account{}, err
	}
	if isHTTPRemote(cloneRemoteForAccount(info, account)) {
		if err := requireAccountCredential(ctx, account); err != nil {
			return "", config.Account{}, err
		}
	}
	return loginAlias, account, nil
}

// Shorthand repositories use the account's preferred transport. Explicit URLs
// keep their own protocol, including HTTPS URLs used with an SSH profile.
func cloneRemoteForAccount(info remote.Info, account config.Account) remote.Info {
	if info.Raw != "" && !strings.Contains(info.Raw, ":") && account.Protocol != "" {
		info.Protocol = account.Protocol
	}
	return info
}

func runLoginForClone(cmd *cobra.Command, info remote.Info) (string, error) {
	loginCmd := newLoginCmd()
	loginCmd.SetContext(commandContext(cmd))
	loginCmd.SetIn(deps.Stdin)
	loginCmd.SetOut(deps.Stdout)
	loginCmd.SetErr(deps.Stderr)
	_ = loginCmd.Flags().Set("hostname", info.Host)
	if protocol := remote.AccountProtocol(info.Protocol); protocol != "" {
		_ = loginCmd.Flags().Set("protocol", protocol)
	}
	if err := loginCmd.RunE(loginCmd, nil); err != nil {
		return "", fmt.Errorf("automatic GitHub login failed: %w", err)
	}
	login, hostname, err := currentGitHubIdentity(commandContext(cmd))
	if err != nil {
		return "", fmt.Errorf("login succeeded but active account is unavailable: %w", err)
	}
	file, err := deps.Store.LoadAccounts()
	if err != nil {
		return "", err
	}
	for alias, account := range file.Accounts {
		if sameGitHubAccount(login, hostname, account.Login, account.Hostname) {
			return alias, nil
		}
	}
	return "", fmt.Errorf("login succeeded for %s, but no account profile was saved", login)
}

func hasCredential(ctx context.Context, checker github.CredentialChecker, account config.Account) bool {
	has, err := checker.HasCredential(ctx, account.Login, account.Hostname)
	return err == nil && has
}

func requireAccountCredential(ctx context.Context, account config.Account) error {
	checker, ok := deps.GitHub.(github.CredentialChecker)
	if !ok {
		return errors.New("GitHub credential checking is unavailable")
	}
	has, err := checker.HasCredential(ctx, account.Login, account.Hostname)
	if err != nil {
		return err
	}
	if !has {
		return fmt.Errorf("run gha login for account %q first", account.Login)
	}
	return nil
}

func cloneWithAccount(ctx context.Context, repository string, info remote.Info, account config.Account) error {
	var helper string
	if isHTTPRemote(info) {
		helper = credentialHelperCommand(deps.Store, account)
	}
	var cloneStderr bytes.Buffer
	stderr := io.MultiWriter(deps.Stderr, &cloneStderr)
	if err := cloneGit(ctx, repository, helper, deps.Stdout, stderr); err != nil {
		message := strings.TrimSpace(cloneStderr.String())
		if message != "" {
			return fmt.Errorf("git clone failed: %w: %s", err, message)
		}
		return fmt.Errorf("git clone failed: %w", err)
	}
	return nil
}

func isHTTPRemote(info remote.Info) bool {
	return strings.EqualFold(info.Protocol, "https") || strings.EqualFold(info.Protocol, "http")
}

func isCloneAuthFailure(err error) bool {
	message := strings.ToLower(err.Error())
	for _, marker := range []string{
		"authentication failed",
		"could not read username",
		"repository not found",
		"http 401",
		"http 403",
		" 401 ",
		" 403 ",
		"permission to ",
	} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

func runGitClone(ctx context.Context, repository, helper string, stdout, stderr io.Writer) error {
	args := []string{}
	if helper != "" {
		// Clear inherited helpers before installing gha's selected helper.
		args = append(args, "-c", "credential.helper=", "-c", "credential.helper="+helper)
	}
	args = append(args, "clone", repository)
	if cloneCustomDest != "" {
		args = append(args, cloneCustomDest)
	}
	command := exec.CommandContext(ctx, "git", args...)
	command.Stdout = stdout
	command.Stderr = stderr
	return command.Run()
}

func cloneDestination(repository string, info remote.Info) (string, error) {
	destination := info.Repo
	if cloneCustomDest != "" {
		destination = cloneCustomDest
	}
	if destination == "" {
		return "", errors.New("unable to determine clone destination")
	}
	return filepath.Abs(destination)
}

func sameHost(left, right string) bool {
	return strings.EqualFold(strings.TrimSpace(left), strings.TrimSpace(right))
}
