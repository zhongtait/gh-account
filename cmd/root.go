package cmd

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zhongtait/gh-account/internal/config"
	"github.com/zhongtait/gh-account/internal/git"
	"github.com/zhongtait/gh-account/internal/github"
	"github.com/zhongtait/gh-account/internal/remote"
	"github.com/zhongtait/gh-account/internal/terminal"
	"github.com/zhongtait/gh-account/internal/utils"
)

// Dependencies are shared services for commands.
type Dependencies struct {
	Store  *config.Store
	Git    git.Client
	GitHub github.Client
	Stdout io.Writer
	Stderr io.Writer
	Stdin  io.Reader
}

// Each invocation owns its services, persistent flags and command hooks.
type application struct {
	deps                        Dependencies
	flagConfigDir, flagClientID string
	flagNoBrowser               bool
	cloneCustomDest             string
	cloneSelectAccount          func(context.Context, *cobra.Command, remote.Info, string, bool) (string, config.Account, error)
	cloneRun                    func(context.Context, string, remote.Info, config.Account) error
	cloneDestinationFor         func(string, remote.Info) (string, error)
	cloneLogin                  func(*cobra.Command, remote.Info) (string, error)
	cloneGit                    func(context.Context, string, string, io.Writer, io.Writer) error
	ghEnsure                    func(context.Context) (string, error)
}

func newApplication() *application {
	app := &application{}
	app.cloneSelectAccount = app.selectCloneAccount
	app.cloneRun = app.cloneWithAccount
	app.cloneDestinationFor = app.cloneDestination
	app.cloneLogin = app.runLoginForClone
	app.cloneGit = app.runGitClone
	app.ghEnsure = app.ensureGH
	return app
}

var (
	// version 由构建脚本通过 ldflags 注入，开发环境默认显示 dev。
	version = "dev"

	commandConfigDir  = utils.ConfigDir
	commandExpandHome = utils.ExpandHome
	commandGetwd      = os.Getwd
	commandStat       = os.Stat
)

// Execute runs the root command.
func Execute() error {
	terminal.DisableColorIfNeeded()
	return ExecuteArgs(os.Args[1:])
}

// ExecuteArgs executes the CLI with the given command-line arguments.
func ExecuteArgs(args []string) error {
	return ExecuteContextArgs(context.Background(), args)
}

// ExecuteContextArgs executes the CLI with the given context and command-line arguments.
func ExecuteContextArgs(ctx context.Context, args []string) error {
	return newApplication().execute(ctx, args)
}

func (app *application) execute(ctx context.Context, args []string) error {
	root := app.rootCommand()
	root.SetContext(ctx)

	args = app.extractLeadingRootFlags(args)

	if isKnownRootCommand(root, args) {
		root.SetArgs(args)
		return root.Execute()
	}

	if err := app.setupDeps(root); err != nil {
		return err
	}

	cmdName, _ := findFirstNonFlag(args)
	if isKnownGHCommand(cmdName) {
		ghCmd := app.newGHCmd()
		ghCmd.SetContext(ctx)
		return ghCmd.RunE(ghCmd, args)
	}

	gitCmd := app.newGitCmd()
	gitCmd.SetContext(ctx)
	return gitCmd.RunE(gitCmd, args)
}

// isKnownGHCommand lists gh top-level commands that are routed to gh instead
// of git. It matches the gh release pinned by ghman.defaultGHVersion; update
// both together. Commands missing here still work via "gha gh <command>".
func isKnownGHCommand(name string) bool {
	switch name {
	case "pr", "issue", "issues", "api", "run", "gist", "release", "search", "workflow", "codespace",
		"repo", "browse", "cache", "secret", "variable", "label", "ruleset", "discussion",
		"project", "attestation", "org", "co", "auth", "ssh-key", "gpg-key", "extension", "alias",
		"copilot", "agent-task":
		return true
	default:
		return false
	}
}

func (app *application) extractLeadingRootFlags(args []string) []string {
	_, firstCmdIdx := findFirstNonFlag(args)
	if firstCmdIdx == -1 {
		firstCmdIdx = len(args)
	}

	remaining := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if i < firstCmdIdx {
			if arg == "--config-dir" && i+1 < firstCmdIdx {
				app.flagConfigDir = args[i+1]
				i++
				continue
			} else if strings.HasPrefix(arg, "--config-dir=") {
				app.flagConfigDir = strings.TrimPrefix(arg, "--config-dir=")
				continue
			} else if arg == "--client-id" && i+1 < firstCmdIdx {
				app.flagClientID = args[i+1]
				i++
				continue
			} else if strings.HasPrefix(arg, "--client-id=") {
				app.flagClientID = strings.TrimPrefix(arg, "--client-id=")
				continue
			} else if arg == "--no-browser" {
				app.flagNoBrowser = true
				continue
			}
		}
		remaining = append(remaining, arg)
	}
	return remaining
}

func isKnownRootCommand(root *cobra.Command, args []string) bool {
	firstNonFlag, _ := findFirstNonFlag(args)
	if firstNonFlag == "" {
		return true
	}
	for _, c := range root.Commands() {
		if c.Name() == firstNonFlag || c.HasAlias(firstNonFlag) {
			return true
		}
	}
	return false
}

func findFirstNonFlag(args []string) (string, int) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--config-dir" || arg == "--client-id" || arg == "--account" || arg == "-a" {
			i++
			continue
		}
		if strings.HasPrefix(arg, "--account=") || strings.HasPrefix(arg, "-a=") || strings.HasPrefix(arg, "--config-dir=") || strings.HasPrefix(arg, "--client-id=") {
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return arg, i
	}
	return "", -1
}

// NewRootCommand builds the CLI command tree.
func NewRootCommand() *cobra.Command {
	return newApplication().rootCommand()
}

func (app *application) rootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:              "gha",
		TraverseChildren: true,
		Short:            "Manage multiple GitHub accounts with OAuth and git identity sync",
		SilenceUsage:     true,
		SilenceErrors:    true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			return app.setupDeps(cmd)
		},
	}

	root.PersistentFlags().StringVar(&app.flagConfigDir, "config-dir", "", "config directory (default: ~/.config/gha)")
	root.PersistentFlags().StringVar(&app.flagClientID, "client-id", "", "GitHub OAuth App client ID (or GH_GHA_CLIENT_ID)")
	root.PersistentFlags().BoolVar(&app.flagNoBrowser, "no-browser", false, "do not open the OAuth verification page automatically")

	root.AddCommand(app.newInitCmd())
	root.AddCommand(app.newAddCmd())
	root.AddCommand(app.newListCmd())
	root.AddCommand(app.newUseCmd())
	root.AddCommand(app.newCurrentCmd())
	root.AddCommand(app.newStatusCmd())
	root.AddCommand(app.newDoctorCmd())
	root.AddCommand(app.newSyncCmd())
	root.AddCommand(app.newRemoveCmd())
	root.AddCommand(app.newLoginCmd())
	root.AddCommand(app.newLogoutCmd())
	root.AddCommand(app.newEditCmd())
	root.AddCommand(app.newRemoteCmd())
	root.AddCommand(app.newAutoCmd())
	root.AddCommand(app.newCloneCmd())
	root.AddCommand(app.newGitCmd())
	root.AddCommand(app.newGHCmd())
	root.AddCommand(app.newTokenCmd())
	root.AddCommand(app.newOpenCmd())
	root.AddCommand(app.newCredentialHelperCmd())
	root.AddCommand(newCompletionCmd())
	root.AddCommand(newVersionCmd())

	return root
}

func (app *application) setupDeps(cmd *cobra.Command) error {
	dir := app.flagConfigDir
	var err error
	if dir == "" {
		dir, err = commandConfigDir()
		if err != nil {
			return err
		}
	} else {
		dir, err = commandExpandHome(dir)
		if err != nil {
			return err
		}
	}

	cwd, err := commandGetwd()
	if err != nil {
		return err
	}

	store := config.NewStore(dir)
	store.Warning = cmd.ErrOrStderr()
	clientID := strings.TrimSpace(app.flagClientID)
	if clientID == "" {
		clientID = github.ClientIDFromEnv()
	}
	if clientID == "" {
		if cfg, configErr := store.LoadConfig(); configErr == nil {
			clientID = cfg.OAuthClientID
		}
	}

	oauthClient := github.NewOAuthClient(store, cmd.OutOrStdout(), clientID)
	if app.flagNoBrowser {
		oauthClient.OpenBrowser = nil
	}

	app.deps = Dependencies{
		Store:  store,
		Git:    git.NewNativeClient(cwd),
		GitHub: oauthClient,
		Stdout: cmd.OutOrStdout(),
		Stderr: cmd.ErrOrStderr(),
		Stdin:  cmd.InOrStdin(),
	}
	return nil
}

func (app *application) requireInitialized() error {
	accountsPath := utils.AccountsPath(app.deps.Store.Dir)
	if _, err := commandStat(accountsPath); err != nil {
		return fmt.Errorf("config not initialized; run %s first", terminal.Bold("gha init"))
	}
	return nil
}

func commandContext(cmd *cobra.Command) context.Context {
	if cmd != nil && cmd.Context() != nil {
		return cmd.Context()
	}
	return context.Background()
}

func (app *application) ensureOAuthClientID(reader *bufio.Reader) error {
	client, ok := app.deps.GitHub.(github.ClientIDClient)
	if !ok || strings.TrimSpace(client.ConfiguredClientID()) != "" {
		return nil
	}

	fmt.Fprint(app.deps.Stdout, "GitHub OAuth Client ID: ")
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return err
	}
	clientID := strings.TrimSpace(line)
	if clientID == "" {
		return fmt.Errorf("GitHub OAuth client ID is required")
	}
	client.SetClientID(clientID)

	if err := app.deps.Store.UpdateConfig(func(cfg *config.ConfigFile) error {
		cfg.OAuthClientID = clientID
		return nil
	}); err != nil {
		return fmt.Errorf("save GitHub OAuth client ID: %w", err)
	}
	return nil
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprintf(cmd.OutOrStdout(), "gha %s\n", version)
		},
	}
}
