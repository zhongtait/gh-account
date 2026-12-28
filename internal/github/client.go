package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/zhongtait/gh-account/internal/clipboard"
	"github.com/zhongtait/gh-account/internal/config"
	"github.com/zhongtait/gh-account/internal/utils"
)

const (
	defaultHostname = "github.com"
	// workflow is required when GitHub Actions workflow files are pushed.
	// user:email allows retrieving the primary verified email even if hidden on profile.
	// read:org allows reading organization and team memberships (required for PR comments, org repos).
	// gist allows managing GitHub Gists.
	// Existing tokens do not gain new scopes automatically; re-running
	// `gha login <alias>` requests this expanded set and replaces the token.
	defaultScope = "read:user,user:email,repo,workflow,read:org,gist"
)

// Client abstracts GitHub authentication operations.
type Client interface {
	CurrentLogin(ctx context.Context) (string, error)
	SwitchUser(ctx context.Context, login string) error
	Status(ctx context.Context) (string, error)
	Login(ctx context.Context, hostname string, gitProtocol string) error
	Logout(ctx context.Context, login string, hostname string) error
}

// UserProfile contains basic GitHub profile details retrieved from the API.
type UserProfile struct {
	Login string
	Name  string
	Email string
}

// ProfileClient is implemented by clients that can fetch user profile details.
type ProfileClient interface {
	CurrentProfile(ctx context.Context) (UserProfile, error)
}

// TokenLoginClient is implemented by clients that can authenticate directly using a Personal Access Token.
type TokenLoginClient interface {
	LoginWithToken(ctx context.Context, hostname string, token string) (UserProfile, error)
}

// TokenInfo contains metadata about a GitHub token.
type TokenInfo struct {
	Login  string
	Scopes []string
}

// TokenInspector is implemented by clients that can inspect token metadata.
type TokenInspector interface {
	InspectToken(ctx context.Context, hostname, token string) (TokenInfo, error)
}

// HostClient is implemented by clients that can switch an account on a
// specific GitHub host, including GitHub Enterprise Server.
type HostClient interface {
	SwitchUserAtHost(ctx context.Context, login string, hostname string) error
}

// IdentityClient exposes the active login together with its GitHub host.
type IdentityClient interface {
	CurrentIdentity(ctx context.Context) (login string, hostname string, err error)
}

// LocalIdentityClient exposes the active login and host from the local
// credential store only, without validating the token against GitHub. Local
// commands such as list, current, and token use it so they keep working
// offline and stay fast.
type LocalIdentityClient interface {
	LocalIdentity(ctx context.Context) (login string, hostname string, err error)
}

// CredentialChecker reports whether a login has a locally stored OAuth
// credential for a specific GitHub host.
type CredentialChecker interface {
	HasCredential(ctx context.Context, login string, hostname string) (bool, error)
}

// LogoutAllClient removes every stored credential for a GitHub host.
type LogoutAllClient interface {
	LogoutAll(ctx context.Context, hostname string) (int, error)
}

// ClientIDClient allows the command layer to configure the public OAuth App
// client ID interactively without depending on the concrete client type.
type ClientIDClient interface {
	ConfiguredClientID() string
	SetClientID(clientID string)
}

// ScopesClient allows configuring custom OAuth scopes for login.
type ScopesClient interface {
	SetScopes(scopes string)
}

// BrowserOpener is the optional system integration used to open OAuth URLs.
type BrowserOpener func(url string) error

// OAuthClient implements GitHub OAuth Device Flow using only Go's standard
// library. It does not invoke gh, a browser command, or any other binary.
type OAuthClient struct {
	Store       *config.Store
	HTTP        *http.Client
	Output      io.Writer
	ClientID    string
	OpenBrowser BrowserOpener
	Scopes      string
}

var (
	newRequestWithContext = http.NewRequestWithContext
	copyToClipboard       = clipboard.Copy
)

// NewOAuthClient creates a self-contained GitHub OAuth client.
func NewOAuthClient(store *config.Store, output io.Writer, clientID string) *OAuthClient {
	if store == nil {
		store = config.NewStore("")
	}
	if output == nil {
		output = io.Discard
	}
	if strings.TrimSpace(clientID) == "" {
		clientID = ClientIDFromEnv()
	}
	return &OAuthClient{Store: store, HTTP: &http.Client{Timeout: 30 * time.Second}, Output: output, ClientID: strings.TrimSpace(clientID), OpenBrowser: OpenBrowser}
}

// ClientIDFromEnv returns the configured public OAuth App client ID.
func ClientIDFromEnv() string {
	if value := strings.TrimSpace(os.Getenv("GH_GHA_CLIENT_ID")); value != "" {
		return value
	}
	return strings.TrimSpace(os.Getenv("GITHUB_OAUTH_CLIENT_ID"))
}

// ConfiguredClientID returns the currently configured public OAuth client ID.
func (c *OAuthClient) ConfiguredClientID() string {
	return strings.TrimSpace(c.ClientID)
}

// SetClientID updates the public OAuth client ID used for future login calls.
func (c *OAuthClient) SetClientID(clientID string) {
	c.ClientID = strings.TrimSpace(clientID)
}

// SetScopes updates the OAuth scopes requested during device flow authentication.
func (c *OAuthClient) SetScopes(scopes string) {
	c.Scopes = strings.TrimSpace(scopes)
}

// CurrentLogin returns the login for the active locally stored credential.
func (c *OAuthClient) CurrentLogin(ctx context.Context) (string, error) {
	login, _, err := c.CurrentIdentity(ctx)
	return login, err
}

// LocalIdentity returns the active login and host from the local credential
// store without contacting GitHub. It lets offline commands (list, current,
// token, and the interactive picker) resolve the active account instantly.
func (c *OAuthClient) LocalIdentity(ctx context.Context) (string, string, error) {
	auth, err := c.Store.LoadAuth()
	if err != nil {
		return "", "", fmt.Errorf("load auth: %w", err)
	}
	return LocalIdentityFromAuth(auth)
}

// LocalIdentityFromAuth resolves the active identity from an already loaded snapshot.
func LocalIdentityFromAuth(auth config.AuthFile) (string, string, error) {
	if auth.Active == "" {
		return "", "", fmt.Errorf("%w: no active GitHub OAuth account; run gha login", ErrNoCredential)
	}
	credential, ok := auth.Credentials[auth.Active]
	if !ok || strings.TrimSpace(credential.AccessToken) == "" {
		return "", "", fmt.Errorf("%w: active GitHub OAuth credential is missing; run gha login", ErrNoCredential)
	}
	login := strings.TrimSpace(credential.Login)
	if login == "" {
		return "", "", errors.New("active GitHub OAuth credential has no login; run gha login")
	}
	return login, normalizeHostname(credential.Hostname), nil
}

// CurrentIdentity returns the active login and host after validating the
// locally stored OAuth credential against GitHub.
func (c *OAuthClient) CurrentIdentity(ctx context.Context) (string, string, error) {
	auth, err := c.Store.LoadAuth()
	if err != nil {
		return "", "", fmt.Errorf("load auth: %w", err)
	}
	if auth.Active == "" {
		return "", "", fmt.Errorf("%w: no active GitHub OAuth account; run gha login", ErrNoCredential)
	}
	credential, ok := auth.Credentials[auth.Active]
	if !ok || strings.TrimSpace(credential.AccessToken) == "" {
		return "", "", fmt.Errorf("%w: active GitHub OAuth credential is missing; run gha login", ErrNoCredential)
	}
	user, err := c.getUser(ctx, credential)
	if err != nil {
		return "", "", fmt.Errorf("get GitHub user: %w", err)
	}
	return user.Login, normalizeHostname(credential.Hostname), nil
}

// SwitchUser makes a previously authenticated account active.
func (c *OAuthClient) SwitchUser(ctx context.Context, login string) error {
	return c.SwitchUserAtHost(ctx, login, "")
}

// SwitchUserAtHost makes a credential active, disambiguating accounts that
// use the same login on different GitHub hosts.
func (c *OAuthClient) SwitchUserAtHost(ctx context.Context, login string, hostname string) error {
	return c.SwitchAndApply(login, hostname, "", false, func() error { return nil })
}

// ErrNoCredential identifies a profile without a stored login.
var ErrNoCredential = errors.New("no OAuth credential")

// SwitchAndApply restores the active login when applying the Git profile fails.
func (c *OAuthClient) SwitchAndApply(login, hostname, alias string, previous bool, apply func() error) error {
	return c.Store.SwitchActive(alias, func(auth config.AuthFile) (string, error) {
		match, err := SelectionKey(auth, login, hostname)
		if err != nil {
			return "", err
		}
		if previous && (auth.Previous != match || (auth.PreviousAlias != "" && auth.PreviousAlias != alias)) {
			return "", errors.New("previous account changed; retry gha use -")
		}
		return match, nil
	}, apply)
}

// SelectionKey validates the same local credential for previews and switches.
func SelectionKey(auth config.AuthFile, login, hostname string) (string, error) {
	login = strings.TrimSpace(login)
	if login == "" {
		return "", errors.New("login is required")
	}
	hostname = strings.TrimSpace(hostname)
	if hostname != "" {
		hostname = normalizeHostname(hostname)
	}

	var match string
	for key, credential := range auth.Credentials {
		if !strings.EqualFold(credential.Login, login) {
			continue
		}
		// LoadAuth retains undecryptable entries so a later login can
		// repair them, but they must not be selectable as active.
		if strings.TrimSpace(credential.AccessToken) == "" {
			continue
		}
		if hostname != "" && !strings.EqualFold(normalizeHostname(credential.Hostname), hostname) {
			continue
		}
		if match != "" {
			return "", fmt.Errorf("multiple OAuth credentials found for %q; specify its GitHub host", login)
		}
		match = key
	}
	if match == "" {
		return "", fmt.Errorf("%w found for GitHub account %q; run gha login", ErrNoCredential, login)
	}
	return match, nil
}

// HasCredential reports whether the requested account has been authenticated
// locally, without making a network request.
func (c *OAuthClient) HasCredential(ctx context.Context, login string, hostname string) (bool, error) {
	_, found, err := c.Store.GetCredential(hostname, login)
	if err != nil {
		return false, fmt.Errorf("load auth: %w", err)
	}
	return found, nil
}

// Status returns a safe, human-readable authentication status without
// including access tokens.
func (c *OAuthClient) Status(ctx context.Context) (string, error) {
	login, host, err := c.CurrentIdentity(ctx)
	if err != nil {
		return "", fmt.Errorf("get current login: %w", err)
	}
	return fmt.Sprintf("Logged in to %s account %s (gha OAuth)", host, login), nil
}

// Login authenticates with GitHub's OAuth Device Flow and stores the token.
// The verification URL and one-time code are printed for the user to open in
// any browser; no browser executable is required.
func (c *OAuthClient) Login(ctx context.Context, hostname string, gitProtocol string) error {
	if strings.TrimSpace(c.ClientID) == "" {
		return errors.New("GitHub OAuth client ID is required; set GH_GHA_CLIENT_ID or use --client-id")
	}
	hostname = normalizeHostname(hostname)
	device, err := c.requestDeviceCode(ctx, hostname)
	if err != nil {
		return fmt.Errorf("request GitHub device code: %w", err)
	}

	scope := c.Scopes
	if strings.TrimSpace(scope) == "" {
		scope = defaultScope
	}
	fmt.Fprintf(c.Output, "Requesting OAuth scopes: %s\n", scope)

	verificationURI := device.VerificationURIComplete
	if verificationURI == "" {
		verificationURI = device.VerificationURI
	}
	fmt.Fprintf(c.Output, "Open %s\n", verificationURI)
	fmt.Fprintf(c.Output, "Enter code: %s\n", device.UserCode)

	// Try to copy the user code to clipboard
	if err := copyToClipboard(device.UserCode); err == nil {
		fmt.Fprintln(c.Output, "Code copied to clipboard!")
	}

	if c.OpenBrowser != nil {
		if err := c.OpenBrowser(verificationURI); err == nil {
			fmt.Fprintln(c.Output, "Browser opened; complete authorization there.")
		} else {
			fmt.Fprintf(c.Output, "Could not open browser automatically: %v\n", err)
		}
	}

	token, err := c.pollToken(ctx, hostname, device)
	if err != nil {
		return fmt.Errorf("complete GitHub OAuth login: %w", err)
	}
	credential := config.Credential{
		Hostname:    hostname,
		Login:       token.Login,
		AccessToken: token.AccessToken,
		TokenType:   token.TokenType,
		Scope:       token.Scope,
	}
	key := credentialKey(hostname, token.Login)
	if err := c.Store.UpdateAuth(func(auth *config.AuthFile) error {
		auth.Credentials[key] = credential
		auth.Activate(key, "")
		return nil
	}); err != nil {
		return fmt.Errorf("save GitHub OAuth credential: %w", err)
	}
	return nil
}

// Logout removes a stored credential. With no login, only the active
// credential for the requested host is removed; other accounts remain usable.
func (c *OAuthClient) Logout(ctx context.Context, login string, hostname string) error {
	hostname = normalizeHostname(hostname)
	login = strings.TrimSpace(login)
	return c.Store.UpdateAuth(func(auth *config.AuthFile) error {
		for key, credential := range auth.Credentials {
			if !strings.EqualFold(normalizeHostname(credential.Hostname), hostname) {
				continue
			}
			if login == "" && key != auth.Active {
				continue
			}
			if login != "" && !strings.EqualFold(credential.Login, login) {
				continue
			}
			auth.RemoveCredential(key)
			return nil
		}
		if login == "" {
			return fmt.Errorf("no active OAuth credential found for %s", hostname)
		}
		return fmt.Errorf("no stored OAuth credential found for %s", hostname)
	})
}

// LogoutAll removes every stored credential for the requested host and
// returns the number removed.
func (c *OAuthClient) LogoutAll(ctx context.Context, hostname string) (int, error) {
	hostname = normalizeHostname(hostname)
	removed := 0
	err := c.Store.UpdateAuth(func(auth *config.AuthFile) error {
		for key, credential := range auth.Credentials {
			if !strings.EqualFold(normalizeHostname(credential.Hostname), hostname) {
				continue
			}
			auth.RemoveCredential(key)
			removed++
		}
		if removed == 0 {
			return fmt.Errorf("no stored OAuth credential found for %s", hostname)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return removed, nil
}

// getAPI performs an authenticated GET against the GitHub REST API for
// hostname. It returns the body of a 2xx response together with the response
// headers, and an error describing any other status.
func (c *OAuthClient) getAPI(ctx context.Context, hostname, token, path string) ([]byte, http.Header, error) {
	request, err := newRequestWithContext(ctx, http.MethodGet, apiURL(hostname, path), nil)
	if err != nil {
		return nil, nil, fmt.Errorf("create request: %w", err)
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := c.httpClient().Do(request)
	if err != nil {
		return nil, nil, fmt.Errorf("execute request: %w", err)
	}
	defer func() {
		io.Copy(io.Discard, response.Body)
		response.Body.Close()
	}()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, nil, fmt.Errorf("read response body: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("GitHub returned HTTP %d: %s", response.StatusCode, responseMessage(body))
	}
	return body, response.Header, nil
}

func (c *OAuthClient) getUser(ctx context.Context, credential config.Credential) (userResponse, error) {
	body, _, err := c.getAPI(ctx, credential.Hostname, credential.AccessToken, "/user")
	if err != nil {
		return userResponse{}, err
	}
	var user userResponse
	if err := json.Unmarshal(body, &user); err != nil {
		return userResponse{}, fmt.Errorf("parse response: %w", err)
	}
	if strings.TrimSpace(user.Login) == "" {
		return userResponse{}, errors.New("GitHub returned an empty login")
	}
	return user, nil
}

type userEmailResponse struct {
	Email    string `json:"email"`
	Primary  bool   `json:"primary"`
	Verified bool   `json:"verified"`
}

func (c *OAuthClient) getPrimaryEmail(ctx context.Context, credential config.Credential) (string, error) {
	body, _, err := c.getAPI(ctx, credential.Hostname, credential.AccessToken, "/user/emails")
	if err != nil {
		return "", err
	}
	var emails []userEmailResponse
	if err := json.Unmarshal(body, &emails); err != nil {
		return "", fmt.Errorf("parse response: %w", err)
	}
	var fallback string
	for _, e := range emails {
		if e.Primary && e.Verified {
			return e.Email, nil
		}
		if e.Primary && fallback == "" {
			fallback = e.Email
		} else if e.Verified && fallback == "" {
			fallback = e.Email
		}
	}
	if fallback != "" {
		return fallback, nil
	}
	if len(emails) > 0 {
		return emails[0].Email, nil
	}
	return "", nil
}

// CurrentProfile returns the profile of the current active GitHub account.
func (c *OAuthClient) CurrentProfile(ctx context.Context) (UserProfile, error) {
	auth, err := c.Store.LoadAuth()
	if err != nil {
		return UserProfile{}, fmt.Errorf("load auth: %w", err)
	}
	active := auth.Active
	if active == "" {
		return UserProfile{}, errors.New("no active GitHub account")
	}
	credential, ok := auth.Credentials[active]
	if !ok || strings.TrimSpace(credential.AccessToken) == "" {
		return UserProfile{}, fmt.Errorf("no credential found for %s", active)
	}
	user, err := c.getUser(ctx, credential)
	if err != nil {
		return UserProfile{}, err
	}
	email := user.Email
	if email == "" {
		if primaryEmail, err := c.getPrimaryEmail(ctx, credential); err == nil && primaryEmail != "" {
			email = primaryEmail
		}
	}
	return UserProfile{
		Login: user.Login,
		Name:  user.Name,
		Email: email,
	}, nil
}

// LoginWithToken authenticates using a direct Personal Access Token and stores it.
func (c *OAuthClient) LoginWithToken(ctx context.Context, hostname string, token string) (UserProfile, error) {
	hostname = normalizeHostname(hostname)
	token = strings.TrimSpace(token)
	if token == "" {
		return UserProfile{}, errors.New("access token cannot be empty")
	}
	tempCred := config.Credential{
		Hostname:    hostname,
		AccessToken: token,
	}
	user, err := c.getUser(ctx, tempCred)
	if err != nil {
		return UserProfile{}, fmt.Errorf("verify GitHub token: %w", err)
	}
	email := user.Email
	if email == "" {
		if primaryEmail, err := c.getPrimaryEmail(ctx, tempCred); err == nil && primaryEmail != "" {
			email = primaryEmail
		}
	}
	key := credentialKey(hostname, user.Login)
	credential := config.Credential{
		Hostname:    hostname,
		Login:       user.Login,
		AccessToken: token,
		TokenType:   "bearer",
	}
	if err := c.Store.UpdateAuth(func(auth *config.AuthFile) error {
		auth.Credentials[key] = credential
		auth.Activate(key, "")
		return nil
	}); err != nil {
		return UserProfile{}, fmt.Errorf("save GitHub credential: %w", err)
	}
	return UserProfile{
		Login: user.Login,
		Name:  user.Name,
		Email: email,
	}, nil
}

// InspectToken queries token scopes and metadata from GitHub.
func (c *OAuthClient) InspectToken(ctx context.Context, hostname, token string) (TokenInfo, error) {
	body, header, err := c.getAPI(ctx, normalizeHostname(hostname), token, "/user")
	if err != nil {
		return TokenInfo{}, err
	}
	var user userResponse
	if err := json.Unmarshal(body, &user); err != nil {
		return TokenInfo{}, fmt.Errorf("parse response: %w", err)
	}
	if strings.TrimSpace(user.Login) == "" {
		return TokenInfo{}, errors.New("GitHub returned an empty login")
	}

	var scopes []string
	if scopeHeader := header.Get("X-OAuth-Scopes"); scopeHeader != "" {
		for _, s := range strings.Split(scopeHeader, ",") {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				scopes = append(scopes, trimmed)
			}
		}
	}
	return TokenInfo{
		Login:  user.Login,
		Scopes: scopes,
	}, nil
}

func (c *OAuthClient) doForm(ctx context.Context, endpoint string, form url.Values) ([]byte, int, error) {
	request, err := newRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, 0, fmt.Errorf("create request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := c.httpClient().Do(request)
	if err != nil {
		return nil, 0, fmt.Errorf("execute request: %w", err)
	}
	defer func() {
		io.Copy(io.Discard, response.Body)
		response.Body.Close()
	}()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, 0, fmt.Errorf("read response body: %w", err)
	}
	return body, response.StatusCode, nil
}

func (c *OAuthClient) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func normalizeHostname(hostname string) string {
	return utils.NormalizeHostname(hostname)
}

func oauthURL(hostname, path string) string {
	return "https://" + normalizeHostname(hostname) + path
}

func apiURL(hostname, path string) string {
	hostname = normalizeHostname(hostname)
	if hostname == defaultHostname {
		return "https://api.github.com" + path
	}
	return "https://" + hostname + "/api/v3" + path
}

func credentialKey(hostname, login string) string {
	return strings.ToLower(normalizeHostname(hostname)) + "|" + strings.ToLower(strings.TrimSpace(login))
}

func responseMessage(body []byte) string {
	var response struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(body, &response) == nil {
		if response.Message != "" {
			return response.Message
		}
		if response.Error != "" {
			return response.Error
		}
	}
	message := strings.TrimSpace(string(body))
	if len(message) > 300 {
		message = message[:300]
	}
	return message
}

func wait(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
