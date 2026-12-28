package cmd

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/zhongtait/gh-account/internal/config"
	"github.com/zhongtait/gh-account/internal/git"
	"github.com/zhongtait/gh-account/internal/github"
	"github.com/zhongtait/gh-account/internal/utils"
)

// currentGitHubIdentity resolves the active GitHub account. It prefers the
// local credential store so ordinary commands (list, current, token, use)
// work offline and never block on a network round trip; clients that can only
// validate against GitHub remain supported as fallbacks.
func (app *application) currentGitHubIdentity(ctx context.Context) (login, hostname string, err error) {
	if client, ok := app.deps.GitHub.(github.LocalIdentityClient); ok {
		return client.LocalIdentity(ctx)
	}
	if client, ok := app.deps.GitHub.(github.IdentityClient); ok {
		return client.CurrentIdentity(ctx)
	}
	login, err = app.deps.GitHub.CurrentLogin(ctx)
	return login, "github.com", err
}

func sameGitHubAccount(login, hostname string, accountLogin, accountHostname string) bool {
	return credentialIdentityKey(login, hostname) == credentialIdentityKey(accountLogin, accountHostname)
}

func matchingAliases(accounts map[string]config.Account, login, host string) []string {
	aliases := []string{}
	for alias, account := range accounts {
		if sameGitHubAccount(login, host, account.Login, account.Hostname) {
			aliases = append(aliases, alias)
		}
	}
	sort.Strings(aliases)
	return aliases
}

// Record the alias only after the profile has been saved. Another process
// may have selected a different credential during interactive prompts.
func (app *application) saveLoginProfile(alias string, account config.Account) error {
	alias = strings.TrimSpace(alias)
	if err := app.deps.Store.UpsertAccount(alias, account); err != nil {
		return err
	}
	client, ok := app.deps.GitHub.(*github.OAuthClient)
	if !ok {
		return nil
	}
	return client.Store.UpdateAuth(func(auth *config.AuthFile) error {
		login, host, err := github.LocalIdentityFromAuth(*auth)
		if err != nil || !sameGitHubAccount(login, host, account.Login, account.Hostname) {
			return fmt.Errorf("active login changed while saving %q; check gha current", alias)
		}
		auth.Activate(auth.Active, alias)
		return nil
	})
}

func (app *application) savedLoginAlias(login, host, preferred string) (string, error) {
	file, err := app.deps.Store.LoadAccounts()
	if err != nil {
		return "", err
	}
	aliases := matchingAliases(file.Accounts, login, host)
	if slices.Contains(aliases, preferred) {
		return preferred, nil
	}
	switch len(aliases) {
	case 0:
		return "", fmt.Errorf("login succeeded for %s, but no account profile was saved", login)
	case 1:
		return aliases[0], nil
	default:
		return "", fmt.Errorf("%w match %s/%s (%s); specify an alias", ErrAmbiguousAccount, host, login, strings.Join(aliases, ", "))
	}
}

func (app *application) activeFromSnapshot(ctx context.Context, auth config.AuthFile) (string, string) {
	if _, ok := app.deps.GitHub.(*github.OAuthClient); ok {
		login, host, _ := github.LocalIdentityFromAuth(auth)
		return login, host
	}
	login, host, _ := app.currentGitHubIdentity(ctx)
	return login, host
}

// A shared login makes every alias authenticated, but only the selected
// profile should be marked active. Older stores may lack an active alias.
func (app *application) activeProfile(ctx context.Context, auth config.AuthFile, accounts map[string]config.Account) string {
	login, host := app.activeFromSnapshot(ctx, auth)
	if login == "" {
		return ""
	}
	if account, ok := accounts[auth.ActiveAlias]; ok && sameGitHubAccount(login, host, account.Login, account.Hostname) {
		return auth.ActiveAlias
	}
	matches := matchingAliases(accounts, login, host)
	if len(matches) == 1 {
		return matches[0]
	}
	return ""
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

// Resolve only within the candidates for the requested host and login. A
// stale binding must never select a profile belonging to another identity.
func (app *application) resolveAlias(aliases []string, scope git.Scope) (string, error) {
	if len(aliases) == 1 {
		return aliases[0], nil
	}
	if len(aliases) == 0 {
		return "", nil
	}
	if client, ok := app.deps.Git.(*git.NativeClient); ok && scope != "" {
		alias, err := client.BoundProfile(scope)
		if err != nil {
			return "", err
		}
		if slices.Contains(aliases, alias) {
			return alias, nil
		}
	}
	cwd, err := commandGetwd()
	if err != nil {
		return "", err
	}
	alias, _, found, err := app.deps.Store.MatchDirectory(cwd)
	if err != nil {
		return "", err
	}
	if found && slices.Contains(aliases, alias) {
		return alias, nil
	}
	return "", nil
}
