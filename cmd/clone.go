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

var (
	cloneAccountByAlias = func(store *config.Store, alias string) (config.Account, error) { return store.GetAccount(alias) }
	cloneLocalGit       = func(destination string) accountConfigurator { return git.NewNativeClient(destination) }
)

type accountConfigurator interface {
	SetIdentity(context.Context, git.Scope, git.Identity) error
	SetCredentialHelper(context.Context, git.Scope, string, string) error
}

func (app *application) newCloneCmd() *cobra.Command {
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
				return app.completeAccountAliases(cmd, args, toComplete)
			}
			return nil, cobra.ShellCompDirectiveDefault
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := app.requireInitialized(); err != nil {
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
				app.cloneCustomDest = strings.TrimSpace(flagDir)
				defer func() { app.cloneCustomDest = "" }()
			}

			alias, account, err := app.cloneSelectAccount(ctx, cmd, info, alias, explicit)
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

			cloneErr := app.cloneRun(ctx, repoURL, info, account)
			if cloneErr != nil && !explicit && isHTTPRemote(info) && isCloneAuthFailure(cloneErr) {
				terminal.Warn(app.deps.Stdout, "Account %s cannot access this repository; starting GitHub login", alias)
				loginAlias, loginErr := app.cloneLogin(cmd, info)
				if loginErr != nil {
					return fmt.Errorf("%w; automatic login failed: %v", cloneErr, loginErr)
				}
				account, err = cloneAccountByAlias(app.deps.Store, loginAlias)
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
				cloneErr = app.cloneRun(ctx, repoURL, info, account)
			}
			if cloneErr != nil {
				return cloneErr
			}

			destination, err := app.cloneDestinationFor(args[0], info)
			if err != nil {
				return err
			}
			localGit := cloneLocalGit(destination)
			identity := git.Identity{Name: account.GitName, Email: account.Email}
			if isHTTPRemote(info) {
				err = app.setGitAccount(ctx, localGit, git.ScopeLocal, alias, account, identity)
			} else if native, ok := localGit.(*git.NativeClient); ok {
				err = native.SetProfileIdentity(git.ScopeLocal, identity, alias)
			} else {
				err = localGit.SetIdentity(ctx, git.ScopeLocal, identity)
			}
			if err != nil {
				return fmt.Errorf("configure cloned repository: %w", err)
			}
			terminal.Success(app.deps.Stdout, "Cloned %s with account %s", displayRemote(repoURL), terminal.Bold(alias))
			terminal.Info(app.deps.Stdout, "Local git identity: %s <%s>", account.GitName, account.Email)
			return nil
		},
	}

	cmd.Flags().StringVarP(&flagAccount, "account", "a", "", "specify account alias to clone with")
	cmd.Flags().StringVarP(&flagDir, "dir", "d", "", "directory to clone repository into")
	return cmd
}

func (app *application) selectCloneAccount(ctx context.Context, cmd *cobra.Command, info remote.Info, preferredAlias string, explicit bool) (string, config.Account, error) {
	file, err := app.deps.Store.LoadAccounts()
	if err != nil {
		return "", config.Account{}, err
	}

	if explicit {
		account, ok := file.Accounts[preferredAlias]
		if !ok {
			return "", config.Account{}, fmt.Errorf("account %q not found", preferredAlias)
		}
		if isHTTPRemote(cloneRemoteForAccount(info, account)) {
			if err := app.requireAccountCredential(ctx, account); err != nil {
				return "", config.Account{}, fmt.Errorf("account %q cannot clone this repository: %w", preferredAlias, err)
			}
		}
		return preferredAlias, account, nil
	}

	candidates := make(map[string]config.Account)
	checker, _ := app.deps.GitHub.(github.CredentialChecker)
	var auth config.AuthFile
	var keys map[string]struct{}
	var authErr error
	if client, ok := app.deps.GitHub.(*github.OAuthClient); ok {
		auth, authErr = client.Store.LoadAuth()
		keys = loadedCredentialKeys(auth)
	}
	activeLogin, activeHost := app.activeFromSnapshot(ctx, auth)
	for alias, account := range file.Accounts {
		if !sameHost(info.Host, account.Hostname) {
			continue
		}
		if !isHTTPRemote(cloneRemoteForAccount(info, account)) {
			candidates[alias] = account
			continue
		}
		if authErr != nil {
			continue
		}
		if keys != nil {
			if _, found := keys[credentialIdentityKey(account.Login, account.Hostname)]; !found {
				continue
			}
		} else if checker != nil {
			found, err := checker.HasCredential(ctx, account.Login, account.Hostname)
			if err != nil {
				return "", config.Account{}, fmt.Errorf("check account credential for %q: %w", alias, err)
			}
			if !found {
				continue
			}
		}
		candidates[alias] = account
	}
	matches := matchingAliases(candidates, info.Owner, info.Host)
	// An SSH owner match can be used independently of unrelated HTTPS
	// credentials. Avoid guessing a fallback account when auth is unreadable.
	if authErr != nil && len(matches) == 0 && isHTTPRemote(info) {
		return "", config.Account{}, fmt.Errorf("load auth: %w", authErr)
	}
	if len(candidates) > 0 {
		if len(matches) == 0 {
			matches = matchingAliases(candidates, activeLogin, activeHost)
		}
		if len(matches) == 0 {
			for alias := range candidates {
				matches = append(matches, alias)
			}
		}
		alias, err := app.resolveAlias(matches, "")
		if err != nil {
			return "", config.Account{}, err
		}
		if alias != "" {
			return alias, candidates[alias], nil
		}
		return "", config.Account{}, fmt.Errorf("%w match host %s; specify -a <alias>", ErrAmbiguousAccount, info.Host)
	}

	loginAlias, loginErr := app.cloneLogin(cmd, info)
	if loginErr != nil {
		return "", config.Account{}, loginErr
	}
	account, err := app.deps.Store.GetAccount(loginAlias)
	if err != nil {
		return "", config.Account{}, err
	}
	if isHTTPRemote(cloneRemoteForAccount(info, account)) {
		if err := app.requireAccountCredential(ctx, account); err != nil {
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

func (app *application) runLoginForClone(cmd *cobra.Command, info remote.Info) (string, error) {
	loginCmd := app.newLoginCmd()
	loginCmd.SetContext(commandContext(cmd))
	loginCmd.SetIn(app.deps.Stdin)
	loginCmd.SetOut(app.deps.Stdout)
	loginCmd.SetErr(app.deps.Stderr)
	_ = loginCmd.Flags().Set("hostname", info.Host)
	if protocol := remote.AccountProtocol(info.Protocol); protocol != "" {
		_ = loginCmd.Flags().Set("protocol", protocol)
	}
	if err := loginCmd.RunE(loginCmd, nil); err != nil {
		return "", fmt.Errorf("automatic GitHub login failed: %w", err)
	}
	login, hostname, err := app.currentGitHubIdentity(commandContext(cmd))
	if err != nil {
		return "", fmt.Errorf("login succeeded but active account is unavailable: %w", err)
	}
	return app.savedLoginAlias(login, hostname, suggestAlias(login))
}

func (app *application) requireAccountCredential(ctx context.Context, account config.Account) error {
	checker, ok := app.deps.GitHub.(github.CredentialChecker)
	if !ok {
		return errors.New("GitHub credential checking is unavailable")
	}
	has, err := checker.HasCredential(ctx, account.Login, account.Hostname)
	if err != nil {
		return fmt.Errorf("check account credential: %w", err)
	}
	if !has {
		return fmt.Errorf("%w; run gha login for account %q first", github.ErrNoCredential, account.Login)
	}
	return nil
}

func (app *application) cloneWithAccount(ctx context.Context, repository string, info remote.Info, account config.Account) error {
	var helper string
	if isHTTPRemote(info) {
		helper = credentialHelperCommand(app.deps.Store, account)
	}
	var cloneStderr bytes.Buffer
	stderr := io.MultiWriter(app.deps.Stderr, &cloneStderr)
	if err := app.cloneGit(ctx, repository, helper, app.deps.Stdout, stderr); err != nil {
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

func (app *application) runGitClone(ctx context.Context, repository, helper string, stdout, stderr io.Writer) error {
	args := []string{}
	if helper != "" {
		// Clear inherited helpers before installing gha's selected helper.
		args = append(args, "-c", "credential.helper=", "-c", "credential.helper="+helper)
	}
	args = append(args, "clone", repository)
	if app.cloneCustomDest != "" {
		args = append(args, app.cloneCustomDest)
	}
	command := exec.CommandContext(ctx, "git", args...)
	command.Stdout = stdout
	command.Stderr = stderr
	return command.Run()
}

func (app *application) cloneDestination(repository string, info remote.Info) (string, error) {
	destination := info.Repo
	if app.cloneCustomDest != "" {
		destination = app.cloneCustomDest
	}
	if destination == "" {
		return "", errors.New("unable to determine clone destination")
	}
	return filepath.Abs(destination)
}

func sameHost(left, right string) bool {
	return strings.EqualFold(strings.TrimSpace(left), strings.TrimSpace(right))
}
