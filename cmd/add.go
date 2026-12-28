package cmd

import (
	"bufio"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/config"
	"github.com/zhongtait/gh-account/internal/github"
	"github.com/zhongtait/gh-account/internal/terminal"
)

func (app *application) newAddCmd() *cobra.Command {
	var (
		alias    string
		hostname string
		gitName  string
		email    string
		protocol string
		manual   bool
	)

	cmd := &cobra.Command{
		Use:   "add [flags]",
		Short: "Add a GitHub account profile (logs in via browser or manual)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := app.deps.Store.EnsureInitialized(); err != nil {
				return err
			}
			reader := bufio.NewReader(app.deps.Stdin)

			loginName := ""
			ctx := commandContext(cmd)
			if !manual {
				if err := app.ensureOAuthClientID(reader); err != nil {
					return err
				}
				if loginErr := app.deps.GitHub.Login(ctx, hostname, "https"); loginErr != nil {
					return fmt.Errorf("login failed: %w", loginErr)
				}
				var getErr error
				loginName, getErr = app.deps.GitHub.CurrentLogin(ctx)
				if getErr != nil {
					return fmt.Errorf("failed to get login name after auth: %w", getErr)
				}
				// Reuse the profile lookup so `gha add` resolves the verified
				// primary email exactly like `gha login`, instead of asking the
				// user to retype it.
				if profileClient, ok := app.deps.GitHub.(github.ProfileClient); ok {
					if prof, profileErr := profileClient.CurrentProfile(ctx); profileErr == nil {
						if gitName == "" {
							gitName = prof.Name
						}
						if email == "" {
							email = prof.Email
							if email != "" {
								terminal.Info(app.deps.Stdout, "Detected GitHub email: %s", terminal.Bold(email))
							}
						}
					}
				}
			}

			var err error
			alias, err = app.readValue(reader, "Alias", alias)
			if err != nil {
				return err
			}

			if manual {
				loginName, err = app.readValue(reader, "GitHub Login", "")
				if err != nil {
					return err
				}
			}
			gitName, err = app.readValue(reader, "Git Name", gitName)
			if err != nil {
				return err
			}
			email, err = app.readValue(reader, "Email", email)
			if err != nil {
				return err
			}
			protocol, err = app.readValue(reader, "Protocol [https/ssh]", protocol)
			if err != nil {
				return err
			}
			if protocol == "" {
				protocol = "https"
			}

			account := config.Account{
				Login:    loginName,
				Hostname: hostname,
				GitName:  gitName,
				Email:    email,
				Protocol: protocol,
			}
			if manual {
				err = app.deps.Store.UpsertAccount(alias, account)
			} else {
				err = app.saveLoginProfile(alias, account)
			}
			if err != nil {
				return err
			}

			terminal.Success(app.deps.Stdout, "Saved account %s", terminal.Bold(alias))
			terminal.Info(app.deps.Stdout, "login=%s git_name=%s email=%s protocol=%s", loginName, gitName, email, protocol)
			return nil
		},
	}

	cmd.Flags().StringVar(&alias, "alias", "", "account alias")
	cmd.Flags().StringVar(&hostname, "hostname", "github.com", "GitHub hostname")
	cmd.Flags().StringVar(&gitName, "git-name", "", "git user.name")
	cmd.Flags().StringVar(&email, "email", "", "git user.email")
	cmd.Flags().StringVar(&protocol, "protocol", "", "git protocol (https|ssh)")
	cmd.Flags().BoolVar(&manual, "manual", false, "skip browser login and prompt manually")
	return cmd
}

func (app *application) readValue(reader *bufio.Reader, label, current string) (string, error) {
	if strings.TrimSpace(current) != "" {
		return strings.TrimSpace(current), nil
	}
	fmt.Fprintf(app.deps.Stdout, "%s: ", label)
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", err
	}
	return strings.TrimSpace(line), nil
}
